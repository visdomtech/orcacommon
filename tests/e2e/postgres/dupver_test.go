//go:build e2e

package postgres_e2e

import (
	"strings"
	"testing"

	pg "github.com/visdomtech/orcacommon/postgres"
)

// TestDuplicateVersionGuard verifies the production boundary rejects two
// files sharing a version before the Atlas executor can panic on them.
func TestDuplicateVersionGuard(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	key := testKey(t, "dupver")
	closeKey(t, key)

	migrator := pg.NewMigrator(buildMigrationFS(t, map[string]string{
		"20260712100000_first.sql":  "CREATE TABLE IF NOT EXISTS repro_a (id int);",
		"20260712100000_second.sql": "CREATE TABLE IF NOT EXISTS repro_b (id int);",
	}))
	_, err := openKeyedPool(t, dbName, key, migrator, "public", "")
	if err == nil {
		t.Fatal("expected duplicate-version guard error, got nil")
	}
	for _, want := range []string{"duplicate migration version", "20260712100000"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
	if relationExists(t, db, "public.repro_a") || relationExists(t, db, "public.repro_b") {
		t.Fatal("duplicate-version guard ran a migration before rejecting the set")
	}
}

func TestUniqueVersionOK(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	key := testKey(t, "uniqver")
	closeKey(t, key)

	migrator := pg.NewMigrator(buildMigrationFS(t, map[string]string{
		"20260712100000_first.sql":  "CREATE TABLE IF NOT EXISTS repro_a (id int);",
		"20260712110000_second.sql": "CREATE TABLE IF NOT EXISTS repro_b (id int);",
	}))
	if _, err := openKeyedPool(t, dbName, key, migrator, "public", ""); err != nil {
		t.Fatalf("unique versions should apply cleanly: %v", err)
	}
	if !relationExists(t, db, "public.repro_a") || !relationExists(t, db, "public.repro_b") {
		t.Fatal("expected both unique-version migrations to apply")
	}
}
