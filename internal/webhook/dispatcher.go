package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MaxAttempts is how many times a delivery is tried before it is marked dead.
const MaxAttempts = 8

// Dispatcher delivers pending webhooks. Several dispatchers (in several
// processes) can run against one database: each claims rows with
// FOR UPDATE SKIP LOCKED and a lease, so a delivery is sent by one worker at a
// time, and a worker that crashes mid-send only delays it until the lease ends.
type Dispatcher struct {
	Pool     *pgxpool.Pool
	Client   *http.Client
	Interval time.Duration
	Lease    time.Duration
	Batch    int
	// Backoff returns the wait before attempt n+1 after n failed attempts.
	Backoff func(attempts int) time.Duration
	Log     *slog.Logger
}

// DefaultBackoff is exponential from 10s, capped at 6h, with +-20% jitter so
// failing endpoints are not hit by every retry in lockstep.
func DefaultBackoff(attempts int) time.Duration {
	d := 10 * time.Second << min(attempts-1, 12)
	d = min(d, 6*time.Hour)
	return time.Duration(float64(d) * (0.8 + 0.4*rand.Float64()))
}

// SafeClient returns an HTTP client that refuses to connect to loopback,
// private and link-local addresses unless allowPrivate is set. Webhook URLs
// come from API users, so without this a URL like http://169.254.169.254/
// would let them probe the internal network (SSRF). The check runs on the
// resolved IP at dial time, so DNS tricks do not get around it.
func SafeClient(allowPrivate bool) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	if !allowPrivate {
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip := net.ParseIP(host)
			if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
				ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
				return fmt.Errorf("refusing to connect to non-public address %s", host)
			}
			return nil
		}
	}
	return &http.Client{
		Timeout:       10 * time.Second,
		Transport:     &http.Transport{DialContext: dialer.DialContext, MaxIdleConnsPerHost: 4},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (d *Dispatcher) Run(ctx context.Context) {
	t := time.NewTicker(d.Interval)
	defer t.Stop()
	for {
		if _, err := d.RunOnce(ctx); err != nil && ctx.Err() == nil {
			d.Log.Error("webhook dispatch", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

type claimed struct {
	id       int64
	attempts int
	url      string
	secret   string
	event    Event
}

// RunOnce claims and sends one batch of due deliveries. It returns how many
// it attempted.
func (d *Dispatcher) RunOnce(ctx context.Context) (int, error) {
	var batch []claimed
	err := pgx.BeginFunc(ctx, d.Pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			WITH due AS (
				SELECT id FROM deliveries
				WHERE status = 'pending' AND next_attempt_at <= now()
				ORDER BY next_attempt_at LIMIT $1 FOR UPDATE SKIP LOCKED)
			UPDATE deliveries d SET next_attempt_at = now() + $2::interval, attempts = d.attempts + 1, updated_at = now()
			FROM due, events ev, webhook_endpoints we
			WHERE d.id = due.id AND ev.id = d.event_id AND we.id = d.endpoint_id
			RETURNING d.id, d.attempts, we.url, we.secret, ev.id, ev.type, ev.payload, ev.created_at`,
			d.Batch, d.Lease.String())
		if err != nil {
			return err
		}
		batch, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (claimed, error) {
			var c claimed
			err := r.Scan(&c.id, &c.attempts, &c.url, &c.secret, &c.event.ID, &c.event.Type, &c.event.Data, &c.event.CreatedAt)
			return c, err
		})
		return err
	})
	if err != nil {
		return 0, err
	}
	for _, c := range batch {
		code, sendErr := d.send(ctx, c)
		if err := d.record(ctx, c, code, sendErr); err != nil {
			return 0, err
		}
	}
	return len(batch), nil
}

func (d *Dispatcher) send(ctx context.Context, c claimed) (int, error) {
	body, err := json.Marshal(c.event)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "neraca-webhooks/1")
	req.Header.Set(SignatureHeader, Sign(c.secret, time.Now(), body))
	resp, err := d.Client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return resp.StatusCode, fmt.Errorf("endpoint answered %d", resp.StatusCode)
	}
	return resp.StatusCode, nil
}

func (d *Dispatcher) record(ctx context.Context, c claimed, code int, sendErr error) error {
	var codePtr *int
	if code != 0 {
		codePtr = &code
	}
	if sendErr == nil {
		_, err := d.Pool.Exec(ctx, `UPDATE deliveries SET status = 'succeeded', last_status_code = $2, last_error = NULL, updated_at = now()
			WHERE id = $1`, c.id, codePtr)
		return err
	}
	if errors.Is(sendErr, context.Canceled) {
		return nil // shutting down; the lease expires and another worker retries
	}
	status, next := "pending", time.Now().Add(d.Backoff(c.attempts))
	if c.attempts >= MaxAttempts {
		status = "dead"
	}
	msg := sendErr.Error()
	if len(msg) > 500 {
		msg = msg[:500]
	}
	d.Log.Warn("webhook delivery failed", "delivery", c.id, "attempt", c.attempts, "status", status, "err", msg)
	_, err := d.Pool.Exec(ctx, `UPDATE deliveries SET status = $2, next_attempt_at = $3, last_status_code = $4, last_error = $5, updated_at = now()
		WHERE id = $1`, c.id, status, next, codePtr, msg)
	return err
}
