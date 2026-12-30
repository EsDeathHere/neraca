// Package testdb gives each test its own freshly migrated PostgreSQL database.
// It uses TEST_DATABASE_URL when set (CI), otherwise it starts an embedded
// PostgreSQL for the test binary.
package testdb

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/EsDeathHere/neraca/internal/store"
)

var (
	adminURL string
	counter  atomic.Int64
)

// Main wraps TestMain: call os.Exit(testdb.Main(m)).
func Main(m *testing.M) int {
	adminURL = os.Getenv("TEST_DATABASE_URL")
	if adminURL == "" {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			panic(err)
		}
		port := uint32(l.Addr().(*net.TCPAddr).Port)
		l.Close()
		tmp, err := os.MkdirTemp("", "neraca-pg-")
		if err != nil {
			panic(err)
		}
		defer os.RemoveAll(tmp)
		pg := embeddedpostgres.NewDatabase(embeddedpostgres.DefaultConfig().
			Version(embeddedpostgres.V16).Port(port).
			RuntimePath(filepath.Join(tmp, "run")).Logger(nil))
		if err := pg.Start(); err != nil {
			fmt.Fprintln(os.Stderr, "start embedded postgres:", err)
			return 1
		}
		defer pg.Stop()
		adminURL = fmt.Sprintf("postgres://postgres:postgres@127.0.0.1:%d/postgres?sslmode=disable", port)
	}
	return m.Run()
}

// New creates an empty migrated database for t and drops it afterwards.
func New(t testing.TB) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	admin, err := store.Open(ctx, adminURL)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("t_%d_%d_%s", os.Getpid(), counter.Add(1), strings.ToLower(strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())))
	if len(name) > 60 {
		name = name[:60]
	}
	if _, err := admin.Exec(ctx, `CREATE DATABASE "`+name+`"`); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(adminURL)
	u.Path = "/" + name
	pool, err := store.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		admin.Exec(ctx, `DROP DATABASE IF EXISTS "`+name+`" WITH (FORCE)`)
		admin.Close()
	})
	if err := store.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	return pool
}
