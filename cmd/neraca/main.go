// Command neraca runs the ledger API and the webhook dispatcher.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/EsDeathHere/neraca/internal/api"
	"github.com/EsDeathHere/neraca/internal/store"
	"github.com/EsDeathHere/neraca/internal/webhook"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func run(log *slog.Logger) error {
	dbURL := os.Getenv("DATABASE_URL")
	apiKey := os.Getenv("NERACA_API_KEY")
	if dbURL == "" || len(apiKey) < 16 {
		return errors.New("DATABASE_URL and NERACA_API_KEY (at least 16 characters) are required")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := store.Open(ctx, dbURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := store.Migrate(ctx, pool); err != nil {
		return err
	}

	if env("NERACA_DISPATCHER", "on") == "on" {
		d := &webhook.Dispatcher{
			Pool: pool, Log: log, Batch: 20,
			Interval: time.Second, Lease: time.Minute, Backoff: webhook.DefaultBackoff,
			Client: webhook.SafeClient(os.Getenv("NERACA_WEBHOOK_ALLOW_PRIVATE") == "true"),
		}
		go d.Run(ctx)
	}
	go expireIdempotencyKeys(ctx, pool, log)

	srv := &http.Server{
		Addr: ":" + env("PORT", "8080"),
		Handler: api.New(pool, log, api.Config{
			APIKey:          apiKey,
			ProviderSecret:  os.Getenv("NERACA_PROVIDER_SECRET"),
			EnableSimulator: os.Getenv("NERACA_SIMULATOR") == "on",
			WebDir:          os.Getenv("NERACA_WEB_DIR"),
		}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("listening", "addr", srv.Addr)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// Keys are kept 24 hours, long enough for any sane client retry policy.
func expireIdempotencyKeys(ctx context.Context, db store.DB, log *slog.Logger) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if _, err := db.Exec(ctx, `DELETE FROM idempotency_keys WHERE created_at < now() - interval '24 hours'`); err != nil && ctx.Err() == nil {
			log.Error("expire idempotency keys", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
