//go:build integration

package postgres

import (
	"context"
	"database/sql"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func runRepeatableSource(
	t *testing.T,
	ctx context.Context,
	pool *pgxpool.Pool,
	files map[string]string,
	key, schema, rebaseline string,
) error {
	t.Helper()
	return runMigrations(ctx, pool, NewMigrator(buildMigrationFS(t, files)), key, schema, rebaseline)
}

func repeatableTrackingCount(t *testing.T, db *sql.DB, schema string) int {
	t.Helper()
	var count int
	query := `SELECT count(*) FROM ` + quoteIdent(schema) + `.` + quoteIdent(repeatableTrackingTable)
	if err := db.QueryRow(query).Scan(&count); err != nil {
		t.Fatalf("count repeatable tracking rows: %v", err)
	}
	return count
}

func repeatableTrackingChecksum(t *testing.T, db *sql.DB, schema, name string) string {
	t.Helper()
	var checksum string
	query := `SELECT checksum FROM ` + quoteIdent(schema) + `.` + quoteIdent(repeatableTrackingTable) + ` WHERE name = $1`
	if err := db.QueryRow(query, name).Scan(&checksum); err != nil {
		t.Fatalf("read repeatable checksum for %s: %v", name, err)
	}
	return checksum
}

func relationExists(t *testing.T, db *sql.DB, name string) bool {
	t.Helper()
	var exists bool
	if err := db.QueryRow(`SELECT to_regclass($1) IS NOT NULL`, name).Scan(&exists); err != nil {
		t.Fatalf("check relation %s: %v", name, err)
	}
	return exists
}

func TestRepeatableMigrations_LifecycleAndFailure(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()
	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}

	files := map[string]string{
		"20260101000000_create_demo.sql": "CREATE TABLE repeatable_demo (id int);",
		"R__a_once.sql":                  "CREATE TABLE repeatable_once (id int);",
		"R__b_view.sql":                  "CREATE VIEW repeatable_view AS SELECT id FROM repeatable_demo;",
	}
	if err := runRepeatableSource(t, ctx, pool, files, "repeatable-lifecycle", "public", ""); err != nil {
		t.Fatalf("first repeatable run: %v", err)
	}
	if count := repeatableTrackingCount(t, db, "public"); count != 2 {
		t.Fatalf("tracking rows = %d, want 2", count)
	}
	if !relationExists(t, db, "public.repeatable_once") {
		t.Fatal("repeatable_once was not created")
	}
	if !relationExists(t, db, "public.repeatable_view") {
		t.Fatal("repeatable_view was not created")
	}

	// The non-idempotent table must not run again when its checksum is unchanged.
	if err := runRepeatableSource(t, ctx, pool, files, "repeatable-lifecycle", "public", ""); err != nil {
		t.Fatalf("unchanged repeatable run: %v", err)
	}
	if count := repeatableTrackingCount(t, db, "public"); count != 2 {
		t.Fatalf("unchanged run tracking rows = %d, want 2", count)
	}

	before := repeatableTrackingChecksum(t, db, "public", "R__b_view.sql")
	files["R__b_view.sql"] = "CREATE VIEW repeatable_view AS SELECT id FROM missing_table;"
	files["R__c_pending.sql"] = "CREATE TABLE repeatable_pending (id int);"
	if err := runRepeatableSource(t, ctx, pool, files, "repeatable-lifecycle", "public", ""); err == nil {
		t.Fatal("invalid repeatable run unexpectedly succeeded")
	}
	if after := repeatableTrackingChecksum(t, db, "public", "R__b_view.sql"); after != before {
		t.Fatal("failed repeatable checksum advanced")
	}
	if relationExists(t, db, "public.repeatable_pending") {
		t.Fatal("later repeatable ran after an earlier failure")
	}
	if !relationExists(t, db, "public.repeatable_view") {
		t.Fatal("failed repeatable dropped the existing view")
	}

	files["R__b_view.sql"] = "CREATE OR REPLACE VIEW repeatable_view AS SELECT id FROM repeatable_demo WHERE id > -1;"
	if err := runRepeatableSource(t, ctx, pool, files, "repeatable-lifecycle", "public", ""); err != nil {
		t.Fatalf("retry repeatable run: %v", err)
	}
	if count := repeatableTrackingCount(t, db, "public"); count != 3 {
		t.Fatalf("retry tracking rows = %d, want 3", count)
	}
	if !relationExists(t, db, "public.repeatable_pending") {
		t.Fatal("pending repeatable did not run on retry")
	}
	var revisionCount int
	if err := db.QueryRow(`SELECT count(*) FROM public.atlas_schema_revisions WHERE version LIKE 'R__%'`).Scan(&revisionCount); err != nil {
		t.Fatalf("count repeatable history rows: %v", err)
	}
	if revisionCount != 0 {
		t.Fatalf("repeatables entered atlas_schema_revisions: %d", revisionCount)
	}
}

func TestRepeatableMigrations_RebaselineFreshAndExisting(t *testing.T) {
	t.Run("fresh", func(t *testing.T) {
		env := startRebaselinePostgres(t)
		defer env.cleanup()
		ctx := context.Background()
		db := env.openSQLDB(t)
		defer db.Close()
		pool, err := openTestPool(t, env.dsn)
		if err != nil {
			t.Fatalf("open pool: %v", err)
		}

		files := map[string]string{
			"20260101000000_baseline.sql": "CREATE TABLE rebaseline_fresh (id int);",
			"R__a_view.sql":               "CREATE VIEW rebaseline_fresh_view AS SELECT id FROM rebaseline_fresh;",
		}
		if err := runRepeatableSource(t, ctx, pool, files, "repeatable-rebaseline-fresh", "public", "20260101000000"); err != nil {
			t.Fatalf("fresh rebaseline: %v", err)
		}
		if count := countRevisions(t, db); count != 1 {
			t.Fatalf("fresh rebaseline history rows = %d, want 1", count)
		}
		if count := repeatableTrackingCount(t, db, "public"); count != 1 {
			t.Fatalf("fresh rebaseline tracking rows = %d, want 1", count)
		}
		if !relationExists(t, db, "public.rebaseline_fresh_view") {
			t.Fatal("fresh rebaseline repeatable did not run")
		}
	})

	t.Run("existing history", func(t *testing.T) {
		env := startRebaselinePostgres(t)
		defer env.cleanup()
		ctx := context.Background()
		db := env.openSQLDB(t)
		defer db.Close()
		if _, err := db.ExecContext(ctx, `CREATE TABLE rebaseline_existing (id int, value text)`); err != nil {
			t.Fatalf("create existing table: %v", err)
		}
		seedHistory(t, db, "20251201000000", "20260102000000")
		pool, err := openTestPool(t, env.dsn)
		if err != nil {
			t.Fatalf("open pool: %v", err)
		}

		files := map[string]string{
			"20260102000000_baseline.sql": "CREATE TABLE rebaseline_existing (id int, value text);",
			"R__a_view.sql":               "CREATE VIEW rebaseline_existing_view AS SELECT id, value FROM rebaseline_existing;",
		}
		if err := runRepeatableSource(t, ctx, pool, files, "repeatable-rebaseline-existing", "public", "20260102000000"); err != nil {
			t.Fatalf("existing-history rebaseline: %v", err)
		}
		if count := countRevisions(t, db); count != 1 {
			t.Fatalf("existing rebaseline history rows = %d, want 1", count)
		}
		if backups := listBackupTables(t, db); len(backups) != 1 {
			t.Fatalf("existing rebaseline backups = %v, want 1", backups)
		}
		if count := repeatableTrackingCount(t, db, "public"); count != 1 {
			t.Fatalf("existing rebaseline tracking rows = %d, want 1", count)
		}
		if !relationExists(t, db, "public.rebaseline_existing_view") {
			t.Fatal("existing rebaseline repeatable did not run")
		}
	})
}

func TestRepeatableMigrations_OpenPool(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()

	files := map[string]string{
		"20260101000000_create_demo.sql": "CREATE TABLE openpool_demo (id int);",
		"R__a_view.sql":                  "CREATE VIEW openpool_view AS SELECT id FROM openpool_demo;",
	}
	key := "repeatable-openpool"
	cfg := DBConfig{
		MigrationSchema:     "public",
		DatabaseURLTemplate: env.dsn,
	}
	if _, err := OpenPoolWithKey(ctx, cfg, NewMigrator(buildMigrationFS(t, files)), key); err != nil {
		t.Fatalf("OpenPoolWithKey with repeatables: %v", err)
	}
	t.Cleanup(func() {
		_ = ClosePoolWithKey(context.Background(), key)
	})
	if count := repeatableTrackingCount(t, db, "public"); count != 1 {
		t.Fatalf("openpool tracking rows = %d, want 1", count)
	}
	if !relationExists(t, db, "public.openpool_view") {
		t.Fatal("OpenPoolWithKey did not apply the repeatable")
	}
}

func TestRepeatableMigrations_SearchPath(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()
	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}

	files := map[string]string{
		"20260101000000_create_demo.sql": `
CREATE SCHEMA IF NOT EXISTS repeatable_schema;
CREATE TABLE repeatable_schema.repeatable_demo (id int);
`,
		"R__a_view.sql": `
SET search_path TO repeatable_schema;
CREATE VIEW repeatable_view AS SELECT id FROM repeatable_demo;
`,
		"R__b_public_view.sql": "CREATE VIEW repeatable_public_view AS SELECT id FROM repeatable_schema.repeatable_demo;",
	}
	if err := runRepeatableSource(t, ctx, pool, files, "repeatable-search-path", "public", ""); err != nil {
		t.Fatalf("repeatable with changed search_path: %v", err)
	}
	if !relationExists(t, db, "public.orcacommon_repeatable_migrations") {
		t.Fatal("tracking table is missing from the configured schema")
	}
	if relationExists(t, db, "repeatable_schema.orcacommon_repeatable_migrations") {
		t.Fatal("tracking table leaked into the repeatable SQL schema")
	}
	if count := repeatableTrackingCount(t, db, "public"); count != 2 {
		t.Fatalf("search_path tracking rows = %d, want 2", count)
	}
	if !relationExists(t, db, "repeatable_schema.repeatable_view") {
		t.Fatal("repeatable view was not created")
	}
	if !relationExists(t, db, "public.repeatable_public_view") {
		t.Fatal("search_path was not restored before the next repeatable")
	}
	if relationExists(t, db, "repeatable_schema.repeatable_public_view") {
		t.Fatal("next repeatable ran in the previous file's search_path")
	}
}

func TestRepeatableMigrations_FreshRebaselineWithSearchPath(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()
	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}

	files := map[string]string{
		"20260101000000_create_demo.sql": `
CREATE SCHEMA IF NOT EXISTS repeatable_rebaseline_schema;
CREATE TABLE repeatable_rebaseline_schema.repeatable_demo (id int);
`,
		"R__a_view.sql": `
SET search_path TO repeatable_rebaseline_schema;
CREATE VIEW repeatable_rebaseline_view AS SELECT id FROM repeatable_demo;
`,
	}
	if err := runRepeatableSource(t, ctx, pool, files, "repeatable-rebaseline-search-path", "public", "20260101000000"); err != nil {
		t.Fatalf("fresh rebaseline with a search_path-changing repeatable: %v", err)
	}
	if count := countRevisions(t, db); count != 1 {
		t.Fatalf("fresh rebaseline history rows = %d, want 1", count)
	}
	if count := repeatableTrackingCount(t, db, "public"); count != 1 {
		t.Fatalf("fresh rebaseline tracking rows = %d, want 1", count)
	}
	if !relationExists(t, db, "repeatable_rebaseline_schema.repeatable_rebaseline_view") {
		t.Fatal("fresh rebaseline repeatable did not run in its configured search_path")
	}
	if backup, ok := markerBackup(t, db, "20260101000000"); !ok || backup != "" {
		t.Fatalf("fresh rebaseline marker = (%q, %v), want empty backup and present", backup, ok)
	}
}
