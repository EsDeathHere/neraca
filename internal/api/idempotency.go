package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/EsDeathHere/neraca/internal/apperr"
)

const idempotencyHeader = "Idempotency-Key"

// mutate runs fn in one database transaction and writes its result with the
// given status. With an Idempotency-Key header the key, the business change
// and the stored response commit together, so a retried request can never be
// applied twice:
//
//   - first request: key row inserted, fn runs, response saved, commit
//   - concurrent duplicate: its INSERT waits on the first one's row lock, then
//     sees the committed key and replays the saved response
//   - duplicate after a failure: the failed attempt rolled back its key, so the
//     retry runs fn again (only successful responses are stored)
//   - same key, different request: 422, the key cannot be reused
func (s *Server) mutate(w http.ResponseWriter, r *http.Request, body []byte, status int, fn func(ctx context.Context, tx pgx.Tx) (any, error)) {
	ctx := r.Context()
	key := r.Header.Get(idempotencyHeader)
	if len(key) > 255 {
		writeErr(w, s.log, apperr.Invalid("Idempotency-Key is limited to 255 characters"))
		return
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	defer tx.Rollback(context.Background())

	if key != "" {
		h := sha256.New()
		h.Write([]byte(r.Method + " " + r.URL.Path + "\n"))
		h.Write(body)
		hash := hex.EncodeToString(h.Sum(nil))

		tag, err := tx.Exec(ctx, `INSERT INTO idempotency_keys (key, request_hash) VALUES ($1, $2) ON CONFLICT (key) DO NOTHING`, key, hash)
		if err != nil {
			writeErr(w, s.log, err)
			return
		}
		if tag.RowsAffected() == 0 {
			var storedHash string
			var code int
			var resp []byte
			if err := tx.QueryRow(ctx, `SELECT request_hash, status_code, response_body FROM idempotency_keys WHERE key = $1`, key).
				Scan(&storedHash, &code, &resp); err != nil {
				writeErr(w, s.log, err)
				return
			}
			if storedHash != hash {
				writeErr(w, s.log, apperr.New(422, "idempotency_key_reused", "this Idempotency-Key was used for a different request"))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Idempotent-Replayed", "true")
			w.WriteHeader(code)
			w.Write(resp)
			return
		}
	}

	result, err := fn(ctx, tx)
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	resp, err := json.Marshal(result)
	if err != nil {
		writeErr(w, s.log, err)
		return
	}
	if key != "" {
		if _, err := tx.Exec(ctx, `UPDATE idempotency_keys SET status_code = $2, response_body = $3 WHERE key = $1`, key, status, resp); err != nil {
			writeErr(w, s.log, err)
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, s.log, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(resp)
}
