// Package api is the HTTP interface to the ledger.
package api

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/EsDeathHere/neraca/internal/apperr"
	"github.com/EsDeathHere/neraca/internal/ledger"
	"github.com/EsDeathHere/neraca/internal/payments"
	"github.com/EsDeathHere/neraca/internal/recon"
	"github.com/EsDeathHere/neraca/internal/webhook"
)

type Config struct {
	APIKey string
	// ProviderSecret verifies webhooks from the payment provider.
	ProviderSecret string
	// EnableSimulator exposes /v1/sim/*, the stand-in payment provider.
	EnableSimulator bool
	// WebDir, when set, is a built dashboard served at /.
	WebDir string
}

type Server struct {
	pool           *pgxpool.Pool
	log            *slog.Logger
	apiKey         string
	providerSecret string
}

const jsonLimit = 1 << 20

func New(pool *pgxpool.Pool, log *slog.Logger, cfg Config) http.Handler {
	s := &Server{pool: pool, log: log, apiKey: cfg.APIKey, providerSecret: cfg.ProviderSecret}

	v1 := http.NewServeMux()
	v1.HandleFunc("GET /v1/accounts", s.listAccounts)
	v1.HandleFunc("POST /v1/accounts", s.createAccount)
	v1.HandleFunc("GET /v1/accounts/{id}", s.getAccount)
	v1.HandleFunc("GET /v1/accounts/{id}/entries", s.listAccountEntries)
	v1.HandleFunc("GET /v1/transactions", s.listTransactions)
	v1.HandleFunc("POST /v1/transactions", s.postTransaction)
	v1.HandleFunc("GET /v1/transactions/{id}", s.getTransaction)
	v1.HandleFunc("POST /v1/transactions/{id}/reverse", s.reverseTransaction)
	v1.HandleFunc("POST /v1/transfers", s.transfer)
	v1.HandleFunc("GET /v1/payments", s.listPayments)
	v1.HandleFunc("POST /v1/payments", s.createPayment)
	v1.HandleFunc("GET /v1/payments/{id}", s.getPayment)
	v1.HandleFunc("GET /v1/reconciliations", s.listRuns)
	v1.HandleFunc("POST /v1/reconciliations", s.reconcile)
	v1.HandleFunc("GET /v1/reconciliations/{id}", s.getRun)
	v1.HandleFunc("POST /v1/reconciliation-items/{id}/resolve", s.resolveItem)
	v1.HandleFunc("GET /v1/webhook-endpoints", s.listEndpoints)
	v1.HandleFunc("POST /v1/webhook-endpoints", s.createEndpoint)
	v1.HandleFunc("GET /v1/webhook-deliveries", s.listDeliveries)
	v1.HandleFunc("POST /v1/webhook-deliveries/{id}/retry", s.retryDelivery)
	v1.HandleFunc("GET /v1/integrity", s.integrity)
	if cfg.EnableSimulator {
		v1.HandleFunc("POST /v1/sim/payments/{id}/settle", s.simSettle)
		v1.HandleFunc("GET /v1/sim/settlement-report", s.simReport)
	}

	mux := http.NewServeMux()
	mux.Handle("/v1/", s.requireKey(v1))
	// Signed by the provider instead of our API key.
	mux.HandleFunc("POST /provider/webhooks", s.providerWebhook)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := pool.Ping(ctx); err != nil {
			writeJSON(w, 503, map[string]string{"status": "database unreachable"})
			return
		}
		writeJSON(w, 200, map[string]string{"status": "ok"})
	})
	if cfg.WebDir != "" {
		mux.Handle("/", spa(cfg.WebDir))
	}
	return s.logRequests(mux)
}

// spa serves built files and falls back to index.html for client-side routes.
func spa(dir string) http.Handler {
	files := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := os.Stat(filepath.Join(dir, filepath.Clean("/"+r.URL.Path))); err != nil {
			http.ServeFile(w, r, filepath.Join(dir, "index.html"))
			return
		}
		files.ServeHTTP(w, r)
	})
}

// --- accounts

func (s *Server) listAccounts(w http.ResponseWriter, r *http.Request) {
	list, err := ledger.ListAccounts(r.Context(), s.pool)
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	writeJSON(w, 200, map[string]any{"data": nonNil(list)})
}

func (s *Server) createAccount(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r, jsonLimit)
	var in ledger.NewAccount
	if err == nil {
		err = decode(body, &in)
	}
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	s.mutate(w, r, body, 201, func(ctx context.Context, tx pgx.Tx) (any, error) {
		return ledger.CreateAccount(ctx, tx, in)
	})
}

func (s *Server) getAccount(w http.ResponseWriter, r *http.Request) {
	a, err := ledger.GetAccount(r.Context(), s.pool, r.PathValue("id"))
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	writeJSON(w, 200, a)
}

func (s *Server) listAccountEntries(w http.ResponseWriter, r *http.Request) {
	before, limit := page(r)
	cursor, _ := strconv.ParseInt(before, 10, 64)
	list, err := ledger.ListAccountEntries(r.Context(), s.pool, r.PathValue("id"), cursor, limit)
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	next := ""
	if len(list) == limit {
		next = strconv.FormatInt(list[len(list)-1].ID, 10)
	}
	writeJSON(w, 200, map[string]any{"data": nonNil(list), "next_before": next})
}

// --- transactions

func (s *Server) listTransactions(w http.ResponseWriter, r *http.Request) {
	before, limit := page(r)
	list, err := ledger.ListTransactions(r.Context(), s.pool, before, limit)
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	next := ""
	if len(list) == limit {
		next = list[len(list)-1].ID
	}
	writeJSON(w, 200, map[string]any{"data": nonNil(list), "next_before": next})
}

func (s *Server) postTransaction(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r, jsonLimit)
	var in ledger.PostInput
	if err == nil {
		err = decode(body, &in)
	}
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	s.mutate(w, r, body, 201, func(ctx context.Context, tx pgx.Tx) (any, error) {
		return ledger.Post(ctx, tx, in)
	})
}

func (s *Server) getTransaction(w http.ResponseWriter, r *http.Request) {
	t, err := ledger.GetTransaction(r.Context(), s.pool, r.PathValue("id"))
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	writeJSON(w, 200, t)
}

func (s *Server) reverseTransaction(w http.ResponseWriter, r *http.Request) {
	s.mutate(w, r, nil, 201, func(ctx context.Context, tx pgx.Tx) (any, error) {
		return ledger.Reverse(ctx, tx, r.PathValue("id"))
	})
}

func (s *Server) transfer(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r, jsonLimit)
	var in struct {
		From        string `json:"from"`
		To          string `json:"to"`
		Amount      int64  `json:"amount"`
		Description string `json:"description"`
		Reference   string `json:"reference"`
	}
	if err == nil {
		err = decode(body, &in)
	}
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	s.mutate(w, r, body, 201, func(ctx context.Context, tx pgx.Tx) (any, error) {
		return ledger.Transfer(ctx, tx, in.From, in.To, in.Amount, in.Description, in.Reference)
	})
}

func (s *Server) integrity(w http.ResponseWriter, r *http.Request) {
	res, err := ledger.CheckIntegrity(r.Context(), s.pool)
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	writeJSON(w, 200, res)
}

// --- payments

func (s *Server) listPayments(w http.ResponseWriter, r *http.Request) {
	before, limit := page(r)
	list, err := payments.List(r.Context(), s.pool, before, limit)
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	next := ""
	if len(list) == limit {
		next = list[len(list)-1].ID
	}
	writeJSON(w, 200, map[string]any{"data": nonNil(list), "next_before": next})
}

func (s *Server) createPayment(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r, jsonLimit)
	var in struct {
		AccountID string `json:"account_id"`
		Amount    int64  `json:"amount"`
	}
	if err == nil {
		err = decode(body, &in)
	}
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	s.mutate(w, r, body, 201, func(ctx context.Context, tx pgx.Tx) (any, error) {
		return payments.Create(ctx, tx, in.AccountID, in.Amount)
	})
}

func (s *Server) getPayment(w http.ResponseWriter, r *http.Request) {
	p, err := payments.Get(r.Context(), s.pool, r.PathValue("id"))
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	writeJSON(w, 200, p)
}

// providerWebhook receives payment status events signed with the provider
// secret. Replays of an already-applied status are answered 200 so the
// provider stops retrying.
func (s *Server) providerWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r, jsonLimit)
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	if s.providerSecret == "" || webhook.Verify(s.providerSecret, r.Header.Get(webhook.SignatureHeader), body, 5*time.Minute, time.Now()) != nil {
		writeErr(w, s.log, apperr.New(401, "bad_signature", "invalid or expired %s header", webhook.SignatureHeader))
		return
	}
	var ev payments.ProviderEvent
	if err := decode(body, &ev); err != nil {
		writeErr(w, s.log, err)
		return
	}
	s.mutate(w, r, body, 200, func(ctx context.Context, tx pgx.Tx) (any, error) {
		return payments.ApplyProviderEvent(ctx, tx, ev)
	})
}

func (s *Server) simSettle(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r, jsonLimit)
	var in payments.SimSettle
	if err == nil {
		err = decode(body, &in)
	}
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	s.mutate(w, r, body, 200, func(ctx context.Context, tx pgx.Tx) (any, error) {
		return payments.SimulateSettlement(ctx, tx, r.PathValue("id"), in)
	})
}

func (s *Server) simReport(w http.ResponseWriter, r *http.Request) {
	var buf bytes.Buffer
	if err := payments.WriteSimReport(r.Context(), s.pool, &buf); err != nil {
		writeErr(w, s.log, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv")
	w.Header().Set("Content-Disposition", `attachment; filename="settlement-report.csv"`)
	w.Write(buf.Bytes())
}

// --- reconciliation

func (s *Server) reconcile(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r, 10<<20)
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	rows, err := recon.ParseCSV(bytes.NewReader(body))
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	s.mutate(w, r, body, 201, func(ctx context.Context, tx pgx.Tx) (any, error) {
		return recon.Reconcile(ctx, tx, rows)
	})
}

func (s *Server) listRuns(w http.ResponseWriter, r *http.Request) {
	_, limit := page(r)
	list, err := recon.ListRuns(r.Context(), s.pool, limit)
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	writeJSON(w, 200, map[string]any{"data": nonNil(list)})
}

func (s *Server) getRun(w http.ResponseWriter, r *http.Request) {
	run, err := recon.GetRun(r.Context(), s.pool, r.PathValue("id"))
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	writeJSON(w, 200, run)
}

func (s *Server) resolveItem(w http.ResponseWriter, r *http.Request) {
	itemID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, s.log, apperr.NotFound("reconciliation item", r.PathValue("id")))
		return
	}
	s.mutate(w, r, nil, 200, func(ctx context.Context, tx pgx.Tx) (any, error) {
		return recon.Resolve(ctx, tx, itemID)
	})
}

// --- webhooks

func (s *Server) listEndpoints(w http.ResponseWriter, r *http.Request) {
	list, err := webhook.ListEndpoints(r.Context(), s.pool)
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	writeJSON(w, 200, map[string]any{"data": nonNil(list)})
}

func (s *Server) createEndpoint(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r, jsonLimit)
	var in struct {
		URL string `json:"url"`
	}
	if err == nil {
		err = decode(body, &in)
	}
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	s.mutate(w, r, body, 201, func(ctx context.Context, tx pgx.Tx) (any, error) {
		return webhook.CreateEndpoint(ctx, tx, in.URL)
	})
}

func (s *Server) listDeliveries(w http.ResponseWriter, r *http.Request) {
	before, limit := page(r)
	cursor, _ := strconv.ParseInt(before, 10, 64)
	status := r.URL.Query().Get("status")
	if status != "" && status != "pending" && status != "succeeded" && status != "dead" {
		writeErr(w, s.log, apperr.Invalid("status must be pending, succeeded or dead"))
		return
	}
	list, err := webhook.ListDeliveries(r.Context(), s.pool, status, cursor, limit)
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	next := ""
	if len(list) == limit {
		next = strconv.FormatInt(list[len(list)-1].ID, 10)
	}
	writeJSON(w, 200, map[string]any{"data": nonNil(list), "next_before": next})
}

func (s *Server) retryDelivery(w http.ResponseWriter, r *http.Request) {
	deliveryID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, s.log, apperr.NotFound("delivery", r.PathValue("id")))
		return
	}
	if err := webhook.Retry(r.Context(), s.pool, deliveryID); err != nil {
		writeErr(w, s.log, err)
		return
	}
	writeJSON(w, 202, map[string]any{"id": deliveryID, "status": "pending"})
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
