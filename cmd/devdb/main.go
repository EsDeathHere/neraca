// Command devdb runs a throwaway PostgreSQL for local development when
// Docker is not available. Data lives in .devdb/ and survives restarts.
package main

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
)

func main() {
	dir, _ := filepath.Abs(".devdb")
	pg := embeddedpostgres.NewDatabase(embeddedpostgres.DefaultConfig().
		Version(embeddedpostgres.V16).Port(5433).Database("neraca").
		DataPath(filepath.Join(dir, "data")).RuntimePath(filepath.Join(dir, "run")))
	if err := pg.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "start postgres:", err)
		os.Exit(1)
	}
	fmt.Println("PostgreSQL ready: DATABASE_URL=postgres://postgres:postgres@localhost:5433/neraca?sslmode=disable")
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	if err := pg.Stop(); err != nil {
		fmt.Fprintln(os.Stderr, "stop postgres:", err)
		os.Exit(1)
	}
}
