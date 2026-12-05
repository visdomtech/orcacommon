//go:build e2e

package postgres_e2e

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	pg "github.com/visdomtech/orcacommon/postgres"
)

// sharedPool is the single pool created for the whole e2e suite. It is backed
// by the one TestContainer provisioned from "postgres:tc:".
var sharedPool *pgxpool.Pool

func TestMain(m *testing.M) {
	// Cleanup is explicit through ClosePoolWithKey, so Ryuk is not needed and
	// avoids a Docker Hub dependency in air-gapped environments.
	os.Setenv("TESTCONTAINERS_RYUK_DISABLED", "true")

	ctx := context.Background()
	pool, err := pg.OpenPool(ctx, pg.DBConfig{DatabaseURLTemplate: "postgres:tc:"}, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "postgres e2e: start shared pool: %v\n", err)
		os.Exit(1)
	}
	sharedPool = pool

	// A test timeout or Ctrl-C must not leave the container behind: Ryuk is
	// disabled, so handle the process signals that testing and shells send.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = pg.ClosePoolWithKey(ctx, "__shared__")
		os.Exit(1)
	}()

	code := m.Run()

	// ClosePoolWithKey releases the TestContainer attached to the shared
	// registry entry, so a passing or failing suite leaves no container behind.
	if err := pg.ClosePoolWithKey(context.Background(), "__shared__"); err != nil {
		fmt.Fprintf(os.Stderr, "postgres e2e: close shared pool: %v\n", err)
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}
