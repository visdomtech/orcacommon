//go:build e2e

package postgres_e2e

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"testing"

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

	// A shell interrupt must not leave the container behind because Ryuk is
	// disabled. ClosePools releases the shared pool and its TestContainer
	// before the test process exits.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		if err := pg.ClosePools(context.Background()); err != nil {
			fmt.Fprintf(os.Stderr, "postgres e2e: close pools after signal: %v\n", err)
		}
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
