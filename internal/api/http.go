package api

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/EsDeathHere/neraca/internal/apperr"
	"github.com/EsDeathHere/neraca/internal/id"
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// writeErr shows *apperr.Error to the client and hides everything else.
func writeErr(w http.ResponseWriter, log *slog.Logger, err error) {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		writeJSON(w, ae.Status, map[string]any{"error": ae})
		return
	}
	log.Error("internal error", "err", err)
	writeJSON(w, 500, map[string]any{"error": apperr.New(500, "internal_error", "something went wrong on our side")})
}

// readBody reads at most limit bytes; decode then parses them strictly.
func readBody(r *http.Request, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return nil, apperr.Invalid("could not read request body")
	}
	if int64(len(b)) > limit {
		return nil, apperr.New(413, "body_too_large", "request body is limited to %d bytes", limit)
	}
	return b, nil
}

func decode(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return apperr.New(400, "bad_json", "invalid JSON body: %v", err)
	}
	return nil
}

// page reads ?limit (1-200, default 50) and ?before.
func page(r *http.Request) (string, int) {
	limit, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || limit < 1 || limit > 200 {
		limit = 50
	}
	return r.URL.Query().Get("before"), limit
}

func (s *Server) requireKey(next http.Handler) http.Handler {
	want := []byte("Bearer " + s.apiKey)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			writeErr(w, s.log, apperr.New(401, "unauthorized", "send Authorization: Bearer <API key>"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		reqID := id.New("req")
		w.Header().Set("Request-Id", reqID)
		rec := &statusRecorder{ResponseWriter: w, status: 200}
		next.ServeHTTP(rec, r)
		if strings.HasPrefix(r.URL.Path, "/v1/") || rec.status >= 500 {
			s.log.Info("http", "id", reqID, "method", r.Method, "path", r.URL.Path, "status", rec.status, "ms", time.Since(start).Milliseconds())
		}
	})
}
