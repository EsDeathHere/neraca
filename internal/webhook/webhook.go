// Package webhook implements outgoing webhooks with a transactional outbox:
// events are written in the same database transaction as the change they
// describe, then a dispatcher delivers them with signed requests and retries.
package webhook

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/EsDeathHere/neraca/internal/apperr"
	"github.com/EsDeathHere/neraca/internal/id"
	"github.com/EsDeathHere/neraca/internal/store"
)

const SignatureHeader = "Neraca-Signature"

type Endpoint struct {
	ID        string    `json:"id"`
	URL       string    `json:"url"`
	Secret    string    `json:"secret,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type Event struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Data      json.RawMessage `json:"data"`
	CreatedAt time.Time       `json:"created_at"`
}

type Delivery struct {
	ID             int64     `json:"id"`
	EventID        string    `json:"event_id"`
	EventType      string    `json:"event_type"`
	EndpointID     string    `json:"endpoint_id"`
	EndpointURL    string    `json:"endpoint_url"`
	Status         string    `json:"status"`
	Attempts       int       `json:"attempts"`
	NextAttemptAt  time.Time `json:"next_attempt_at"`
	LastStatusCode *int      `json:"last_status_code"`
	LastError      *string   `json:"last_error"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// Emit records an event and one pending delivery per registered endpoint.
// Call it inside the transaction that makes the change: if that transaction
// rolls back, no webhook is ever sent.
func Emit(ctx context.Context, tx pgx.Tx, eventType string, data any) error {
	payload, err := json.Marshal(data)
	if err != nil {
		return err
	}
	eventID := id.New("evt")
	if _, err := tx.Exec(ctx, `INSERT INTO events (id, type, payload) VALUES ($1, $2, $3)`, eventID, eventType, payload); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO deliveries (event_id, endpoint_id) SELECT $1, id FROM webhook_endpoints`, eventID)
	return err
}

func CreateEndpoint(ctx context.Context, db store.DB, rawURL string) (*Endpoint, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(rawURL) > 2000 {
		return nil, apperr.Invalid("url must be an absolute http or https URL")
	}
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	e := Endpoint{ID: id.New("we"), URL: rawURL, Secret: "whsec_" + hex.EncodeToString(b[:])}
	err = db.QueryRow(ctx, `INSERT INTO webhook_endpoints (id, url, secret) VALUES ($1, $2, $3) RETURNING created_at`,
		e.ID, e.URL, e.Secret).Scan(&e.CreatedAt)
	return &e, err
}

// ListEndpoints never returns secrets; a secret is shown once, at creation.
func ListEndpoints(ctx context.Context, db store.DB) ([]Endpoint, error) {
	rows, err := db.Query(ctx, `SELECT id, url, created_at FROM webhook_endpoints ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Endpoint, error) {
		var e Endpoint
		err := r.Scan(&e.ID, &e.URL, &e.CreatedAt)
		return e, err
	})
}

const deliveryCols = `d.id, d.event_id, ev.type, d.endpoint_id, we.url, d.status, d.attempts, d.next_attempt_at,
	d.last_status_code, d.last_error, d.updated_at
	FROM deliveries d JOIN events ev ON ev.id = d.event_id JOIN webhook_endpoints we ON we.id = d.endpoint_id`

// ListDeliveries returns newest first, optionally filtered by status.
func ListDeliveries(ctx context.Context, db store.DB, status string, before int64, limit int) ([]Delivery, error) {
	rows, err := db.Query(ctx, `SELECT `+deliveryCols+`
		WHERE ($1 = '' OR d.status = $1) AND ($2 = 0 OR d.id < $2) ORDER BY d.id DESC LIMIT $3`, status, before, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Delivery])
}

// Retry puts a delivery back in the queue now, whatever its status.
func Retry(ctx context.Context, db store.DB, deliveryID int64) error {
	tag, err := db.Exec(ctx, `UPDATE deliveries SET status = 'pending', next_attempt_at = now(), updated_at = now()
		WHERE id = $1 AND status <> 'succeeded'`, deliveryID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return apperr.New(409, "not_retryable", "delivery %d does not exist or already succeeded", deliveryID)
	}
	return nil
}

// Sign returns the Neraca-Signature header value: t=<unix seconds>,v1=<hex
// HMAC-SHA256 of "<t>.<body>">. Signing the timestamp lets receivers reject replays.
func Sign(secret string, t time.Time, body []byte) string {
	ts := strconv.FormatInt(t.Unix(), 10)
	return "t=" + ts + ",v1=" + mac(secret, ts, body)
}

func mac(secret, ts string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(ts))
	m.Write([]byte("."))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

var ErrBadSignature = errors.New("webhook signature invalid or expired")

// Verify checks a signature header produced by Sign. Receivers should call it
// on the raw request body before parsing it.
func Verify(secret, header string, body []byte, tolerance time.Duration, now time.Time) error {
	var ts, sig string
	for _, part := range strings.Split(header, ",") {
		k, v, _ := strings.Cut(part, "=")
		switch k {
		case "t":
			ts = v
		case "v1":
			sig = v
		}
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || sig == "" {
		return ErrBadSignature
	}
	if d := now.Sub(time.Unix(sec, 0)); d > tolerance || d < -tolerance {
		return fmt.Errorf("%w: timestamp outside tolerance", ErrBadSignature)
	}
	if !hmac.Equal([]byte(sig), []byte(mac(secret, ts, body))) {
		return ErrBadSignature
	}
	return nil
}
