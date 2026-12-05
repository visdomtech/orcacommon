//go:build integration

package postgres

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"ariga.io/atlas/sql/migrate"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

//go:embed testdata/rebaseline
var rebaselineFS embed.FS

const rebaselineVersion = "20260101000000"

// rebaselineTestEnv holds the shared test infrastructure for rebaseline tests.
type rebaselineTestEnv struct {
	dsn     string
	cleanup func()
}

// startRebaselinePostgres provisions a PostgreSQL TestContainer for rebaseline tests.
func startRebaselinePostgres(t *testing.T) rebaselineTestEnv {
	t.Helper()
	ctx := context.Background()
	req := testcontainers.ContainerRequest{
		Image:        "postgres:17.5",
		ExposedPorts: []string{"5432/tcp"},
		Env: map[string]string{
			"POSTGRES_USER":     "rebaseline_user",
			"POSTGRES_PASSWORD": "rebaseline_pass",
			"POSTGRES_DB":       "rebaseline_db",
		},
		WaitingFor: wait.ForLog("database system is ready to accept connections").
			WithOccurrence(2),
	}
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
	})
	if err != nil {
		t.Fatalf("start testcontainer: %v", err)
	}
	host, err := c.Host(ctx)
	if err != nil {
		_ = c.Terminate(ctx)
		t.Fatalf("container host: %v", err)
	}
	port, err := c.MappedPort(ctx, "5432")
	if err != nil {
		_ = c.Terminate(ctx)
		t.Fatalf("container port: %v", err)
	}
	dsn := fmt.Sprintf("postgres://rebaseline_user:rebaseline_pass@%s:%s/rebaseline_db?sslmode=disable", host, port.Port())
	return rebaselineTestEnv{
		dsn:     dsn,
		cleanup: func() { _ = c.Terminate(ctx) },
	}
}

// openSQLDB opens a *sql.DB connection to the test container.
func (e rebaselineTestEnv) openSQLDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", e.dsn)
	if err != nil {
		t.Fatalf("open sql db: %v", err)
	}
	return db
}

// loadRebaselineDir loads the rebaseline migration files from the embedded FS.
func loadRebaselineDir(t *testing.T) fs.FS {
	t.Helper()
	sub, err := fs.Sub(rebaselineFS, "testdata/rebaseline")
	if err != nil {
		t.Fatalf("sub rebaseline fs: %v", err)
	}
	return sub
}

// seedHistory inserts n revision rows into atlas_schema_revisions.
// All rows are marked as fully applied with the given version.
func seedHistory(t *testing.T, db *sql.DB, versions ...string) {
	t.Helper()
	ctx := context.Background()
	// Ensure the revisions table exists.
	if _, err := db.ExecContext(ctx, createRevTable); err != nil {
		t.Fatalf("create revisions table: %v", err)
	}
	for i, v := range versions {
		desc := fmt.Sprintf("migration_%s", v)
		_, err := db.ExecContext(ctx, `
			INSERT INTO atlas_schema_revisions
				(version, description, type, applied, total, executed_at, execution_time,
				 error, error_stmt, hash, partial_hashes, operator_version)
			VALUES ($1, $2, 2, $3, $3, now(), 0, '', '', 'hash_' || $1, '{}', 'test')
			ON CONFLICT (version) DO UPDATE SET
				description=EXCLUDED.description, applied=EXCLUDED.applied, total=EXCLUDED.total`,
			v, desc, i+1)
		if err != nil {
			t.Fatalf("seed revision %s: %v", v, err)
		}
	}
}

// countRevisions returns the number of rows in atlas_schema_revisions.
func countRevisions(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	err := db.QueryRow("SELECT count(*) FROM atlas_schema_revisions").Scan(&n)
	if err != nil {
		t.Fatalf("count revisions: %v", err)
	}
	return n
}

// tableExists reports whether a table with the given name exists in the current schema.
func tableExists(t *testing.T, db *sql.DB, name string) bool {
	t.Helper()
	var exists bool
	err := db.QueryRow(`
		SELECT EXISTS (
			SELECT 1 FROM information_schema.tables
			WHERE table_schema = 'public' AND table_name = $1
		)`, name).Scan(&exists)
	if err != nil {
		t.Fatalf("table exists %q: %v", name, err)
	}
	return exists
}

// listBackupTables returns all tables matching the rebaseline backup prefix.
func listBackupTables(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`
		SELECT table_name FROM information_schema.tables
		WHERE table_schema = 'public' AND table_name LIKE 'atlas_schema_revisions_backup_%'
		ORDER BY table_name`)
	if err != nil {
		t.Fatalf("list backup tables: %v", err)
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan backup table: %v", err)
		}
		tables = append(tables, name)
	}
	return tables
}

// markerBackup returns the backup table recorded for version, and whether a
// marker row exists.
func markerBackup(t *testing.T, db *sql.DB, version string) (string, bool) {
	t.Helper()
	if !tableExists(t, db, rebaselineMarkerTable) {
		return "", false
	}
	var backup string
	err := db.QueryRow(`SELECT backup_table FROM `+quoteIdent(rebaselineMarkerTable)+` WHERE version = $1`, version).Scan(&backup)
	if err == sql.ErrNoRows {
		return "", false
	}
	if err != nil {
		t.Fatalf("read rebaseline marker: %v", err)
	}
	return backup, true
}

// buildMigrationFS builds an in-memory migration source with a valid atlas.sum.
func buildMigrationFS(t *testing.T, files map[string]string) fs.FS {
	t.Helper()
	mem := migrate.OpenMemDir("rebaseline_fixture_" + t.Name())
	defer func() { _ = mem.Close() }()
	for name, body := range files {
		if err := mem.WriteFile(name, []byte(body)); err != nil {
			t.Fatalf("write fixture %q: %v", name, err)
		}
	}
	entries, err := mem.Files()
	if err != nil {
		t.Fatalf("list fixture files: %v", err)
	}
	hf, err := migrate.NewHashFile(entries)
	if err != nil {
		t.Fatalf("hash fixture: %v", err)
	}
	sum, err := hf.MarshalText()
	if err != nil {
		t.Fatalf("marshal fixture hash: %v", err)
	}
	result := fstest.MapFS{}
	for name, body := range files {
		result[name] = &fstest.MapFile{Data: []byte(body)}
	}
	result["atlas.sum"] = &fstest.MapFile{Data: sum}
	return result
}

// openTestPool opens a pgxpool.Pool from a DSN for testing.
func openTestPool(t *testing.T, dsn string) (*pgxpool.Pool, error) {
	t.Helper()
	ctx := context.Background()
	pool, err := Connect(ctx, dsn, "rebaseline-"+t.Name())
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	t.Cleanup(func() { pool.Close() })
	return pool, nil
}

// --- Tests ---

// TestRebaseline_Success verifies the full rebaseline flow: seed history, run
// rebaseline, assert backup table with all old rows, fresh table with one
// baseline row, and no migration SQL execution.
func TestRebaseline_Success(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()
	dirFS := loadRebaselineDir(t)

	// Seed two historical revisions — the latest must match the migration file version.
	seedHistory(t, db, "20251201000000", rebaselineVersion)
	beforeCount := countRevisions(t, db)
	if beforeCount != 2 {
		t.Fatalf("expected 2 seeded revisions, got %d", beforeCount)
	}

	// Run rebaseline.
	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	migrator := NewMigrator(dirFS)
	if err := runMigrations(ctx, pool, migrator, "rebaseline-success", "public", rebaselineVersion); err != nil {
		t.Fatalf("rebaseline: %v", err)
	}

	// Assert: exactly one backup table was created.
	backups := listBackupTables(t, db)
	if len(backups) != 1 {
		t.Fatalf("expected 1 backup table, got %d: %v", len(backups), backups)
	}

	// Assert: backup table has all original rows.
	var backupCount int
	err = db.QueryRow(fmt.Sprintf("SELECT count(*) FROM %s", quoteIdent(backups[0]))).Scan(&backupCount)
	if err != nil {
		t.Fatalf("count backup rows: %v", err)
	}
	if backupCount != 2 {
		t.Fatalf("expected 2 rows in backup, got %d", backupCount)
	}

	// Assert: active table has exactly one row (the baseline).
	activeCount := countRevisions(t, db)
	if activeCount != 1 {
		t.Fatalf("expected 1 active revision, got %d", activeCount)
	}

	// Assert: the active row is a baseline with the correct version.
	var version, description string
	var revType int
	err = db.QueryRow(`SELECT version, description, type FROM atlas_schema_revisions LIMIT 1`).
		Scan(&version, &description, &revType)
	if err != nil {
		t.Fatalf("query active revision: %v", err)
	}
	if version != rebaselineVersion {
		t.Errorf("expected version %q, got %q", rebaselineVersion, version)
	}
	if description == "" {
		t.Error("expected non-empty description")
	}
	if revType != 1 { // RevisionTypeBaseline = 1
		t.Errorf("expected revision type 1 (baseline), got %d", revType)
	}

	// Assert: migration SQL was NOT executed (sentinel table does not exist).
	if tableExists(t, db, "migration_sentinel") {
		t.Fatal("expected migration_sentinel table to NOT exist (rebaseline must not execute SQL)")
	}
}

// TestRebaseline_NoSchemaExecution is covered by TestRebaseline_Success's
// sentinel table assertion. This test adds explicit verification that the
// migration file's DDL did not run.
func TestRebaseline_NoSchemaExecution(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()
	dirFS := loadRebaselineDir(t)

	seedHistory(t, db, rebaselineVersion)

	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	migrator := NewMigrator(dirFS)
	if err := runMigrations(ctx, pool, migrator, "rebaseline-noexec", "public", rebaselineVersion); err != nil {
		t.Fatalf("rebaseline: %v", err)
	}

	if tableExists(t, db, "migration_sentinel") {
		t.Fatal("migration SQL was executed during rebaseline — it must not run")
	}
}

// TestRebaseline_FreshHistory verifies that a fresh database with the flag set
// falls through to normal migration, applies the baseline SQL, and records a
// marker so a restart does not attempt a rebaseline.
func TestRebaseline_FreshHistory(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()
	dirFS := loadRebaselineDir(t)

	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	migrator := NewMigrator(dirFS)
	if err := runMigrations(ctx, pool, migrator, "rebaseline-fresh", "public", rebaselineVersion); err != nil {
		t.Fatalf("fresh boot with rebaseline flag: %v", err)
	}

	if !tableExists(t, db, "migration_sentinel") {
		t.Fatal("expected baseline SQL to run on a fresh database")
	}
	if countRevisions(t, db) != 1 {
		t.Fatalf("expected 1 revision after fresh migration, got %d", countRevisions(t, db))
	}
	if len(listBackupTables(t, db)) != 0 {
		t.Fatal("fresh database must not create a backup table")
	}
	if backup, ok := markerBackup(t, db, rebaselineVersion); !ok || backup != "" {
		t.Fatalf("expected fresh marker with empty backup, got %q (exists=%v)", backup, ok)
	}

	// A restart with the flag still set must not rebaseline or re-execute SQL.
	if err := runMigrations(ctx, pool, migrator, "rebaseline-fresh-restart", "public", rebaselineVersion); err != nil {
		t.Fatalf("fresh restart with rebaseline flag: %v", err)
	}
	if len(listBackupTables(t, db)) != 0 {
		t.Fatal("fresh restart must not create a backup table")
	}
	if countRevisions(t, db) != 1 {
		t.Fatalf("expected 1 revision after restart, got %d", countRevisions(t, db))
	}
}

// TestRebaseline_EmptyHistory verifies that an existing but empty history
// table is treated as fresh.
func TestRebaseline_EmptyHistory(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()
	dirFS := loadRebaselineDir(t)

	if _, err := db.ExecContext(ctx, createRevTable); err != nil {
		t.Fatalf("create revisions table: %v", err)
	}

	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	migrator := NewMigrator(dirFS)
	if err := runMigrations(ctx, pool, migrator, "rebaseline-empty", "public", rebaselineVersion); err != nil {
		t.Fatalf("empty history with rebaseline flag: %v", err)
	}

	if !tableExists(t, db, "migration_sentinel") {
		t.Fatal("expected baseline SQL to run on an empty history")
	}
	if countRevisions(t, db) != 1 {
		t.Fatalf("expected 1 revision after empty-history migration, got %d", countRevisions(t, db))
	}
	if len(listBackupTables(t, db)) != 0 {
		t.Fatal("empty history must not create a backup table")
	}
	if backup, ok := markerBackup(t, db, rebaselineVersion); !ok || backup != "" {
		t.Fatalf("expected fresh marker with empty backup, got %q (exists=%v)", backup, ok)
	}
}

// TestRebaseline_FreshMultipleFiles verifies that a fresh database applies all
// bundled migrations even when the rebaseline flag is set.
func TestRebaseline_FreshMultipleFiles(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()

	dirFS := buildMigrationFS(t, map[string]string{
		rebaselineVersion + "_baseline.sql": "CREATE TABLE migration_sentinel (id INT NOT NULL DEFAULT 1);",
		"20260201000000_later.sql":          "CREATE TABLE later_sentinel (id INT NOT NULL DEFAULT 1);",
	})

	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	migrator := NewMigrator(dirFS)
	if err := runMigrations(ctx, pool, migrator, "rebaseline-fresh-multi", "public", rebaselineVersion); err != nil {
		t.Fatalf("fresh multi-file boot: %v", err)
	}

	if !tableExists(t, db, "migration_sentinel") || !tableExists(t, db, "later_sentinel") {
		t.Fatal("expected both migration files to run on a fresh database")
	}
	if countRevisions(t, db) != 2 {
		t.Fatalf("expected 2 revisions, got %d", countRevisions(t, db))
	}
	if len(listBackupTables(t, db)) != 0 {
		t.Fatal("fresh multi-file boot must not create a backup table")
	}
	if backup, ok := markerBackup(t, db, rebaselineVersion); !ok || backup != "" {
		t.Fatalf("expected fresh marker with empty backup, got %q (exists=%v)", backup, ok)
	}
}

// TestRebaseline_FreshMarkerFailureRecovery verifies that a fresh multi-file
// migration which fails to write its marker recovers on the next run. The
// completed history must not be mistaken for a non-empty history that needs a
// one-file rebaseline.
func TestRebaseline_FreshMarkerFailureRecovery(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()

	dirFS := buildMigrationFS(t, map[string]string{
		rebaselineVersion + "_baseline.sql": "CREATE TABLE marker_migration_sentinel (id INT NOT NULL DEFAULT 1);",
		"20260201000000_later.sql":          "CREATE TABLE marker_later_sentinel (id INT NOT NULL DEFAULT 1);",
	})

	if _, err := db.ExecContext(ctx, createRebaselineMarkerTable); err != nil {
		t.Fatalf("create marker table: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		CREATE OR REPLACE FUNCTION rebaseline_marker_failure() RETURNS trigger AS $$
		BEGIN
			RAISE EXCEPTION 'forced marker failure';
		END;
		$$ LANGUAGE plpgsql`); err != nil {
		t.Fatalf("create failure function: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		CREATE TRIGGER rebaseline_marker_failure_trigger
		BEFORE INSERT ON atlas_schema_revisions_rebaseline
		FOR EACH ROW EXECUTE FUNCTION rebaseline_marker_failure()`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}

	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	migrator := NewMigrator(dirFS)
	err = runMigrations(ctx, pool, migrator, "rebaseline-marker-failure", "public", rebaselineVersion)
	if err == nil {
		t.Fatal("expected marker failure, got nil")
	}
	if !strings.Contains(err.Error(), "marker") {
		t.Errorf("expected marker error, got: %v", err)
	}
	if got := countRevisions(t, db); got != 2 {
		t.Fatalf("expected both fresh migrations applied, got %d revisions", got)
	}
	if _, ok := markerBackup(t, db, rebaselineVersion); ok {
		t.Fatal("failed marker insert must not leave a marker row")
	}

	if _, err := db.ExecContext(ctx, `DROP TRIGGER rebaseline_marker_failure_trigger ON atlas_schema_revisions_rebaseline`); err != nil {
		t.Fatalf("drop failure trigger: %v", err)
	}
	if _, err := db.ExecContext(ctx, `DROP FUNCTION rebaseline_marker_failure()`); err != nil {
		t.Fatalf("drop failure function: %v", err)
	}

	if err := runMigrations(ctx, pool, NewMigrator(dirFS), "rebaseline-marker-recovery", "public", rebaselineVersion); err != nil {
		t.Fatalf("fresh marker recovery: %v", err)
	}
	if backup, ok := markerBackup(t, db, rebaselineVersion); !ok || backup != "" {
		t.Fatalf("expected recovered fresh marker with empty backup, got %q (exists=%v)", backup, ok)
	}
	if got := len(listBackupTables(t, db)); got != 0 {
		t.Fatalf("fresh recovery must not create a backup, got %d", got)
	}
}

// TestRebaseline_FreshVersionMissing rejects a fresh boot when the configured
// version is not present in the migration set, before any SQL runs.
func TestRebaseline_FreshVersionMissing(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()

	dirFS := buildMigrationFS(t, map[string]string{
		"20250101000000_old.sql": "CREATE TABLE migration_sentinel (id INT NOT NULL DEFAULT 1);",
	})

	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	err = runMigrations(ctx, pool, NewMigrator(dirFS), "rebaseline-fresh-version-missing", "public", rebaselineVersion)
	if err == nil {
		t.Fatal("expected error when configured version is absent from the migration set")
	}
	if !strings.Contains(err.Error(), "not present") {
		t.Errorf("expected missing-version error, got: %v", err)
	}
	if tableExists(t, db, "atlas_schema_revisions") {
		t.Fatal("no migration should run when the configured version is absent")
	}
	if tableExists(t, db, "migration_sentinel") {
		t.Fatal("no migration SQL should run when the configured version is absent")
	}
}

// TestRebaseline_VersionMismatch_HistoryLatest rejects when the latest history
// revision version does not match the configured version.
func TestRebaseline_VersionMismatch_HistoryLatest(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()
	dirFS := loadRebaselineDir(t)

	// Seed history with a different latest version.
	seedHistory(t, db, "20251201000000", "20251202000000")

	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	migrator := NewMigrator(dirFS)
	err = runMigrations(ctx, pool, migrator, "rebaseline-vermismatch", "public", rebaselineVersion)
	if err == nil {
		t.Fatal("expected error for version mismatch, got nil")
	}
	if !strings.Contains(err.Error(), "rebaseline") || !strings.Contains(err.Error(), "version") {
		t.Errorf("expected rebaseline version mismatch error, got: %v", err)
	}

	// Assert: no history changes.
	if countRevisions(t, db) != 2 {
		t.Errorf("expected 2 revisions unchanged, got %d", countRevisions(t, db))
	}
	if len(listBackupTables(t, db)) != 0 {
		t.Error("expected no backup tables after version mismatch")
	}
}

// TestRebaseline_VersionMismatch_FileVersion rejects when the configured
// version does not match the migration file version.
func TestRebaseline_VersionMismatch_FileVersion(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()
	dirFS := loadRebaselineDir(t)

	// Seed history matching a wrong version.
	wrongVersion := "99999999999999"
	seedHistory(t, db, wrongVersion)

	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	migrator := NewMigrator(dirFS)
	// Configure a version that matches history but not the file.
	err = runMigrations(ctx, pool, migrator, "rebaseline-filemismatch", "public", wrongVersion)
	if err == nil {
		t.Fatal("expected error for file version mismatch, got nil")
	}

	// Assert: no history changes.
	if len(listBackupTables(t, db)) != 0 {
		t.Error("expected no backup tables after file version mismatch")
	}
}

// TestRebaseline_SemverOrdering proves that latest-revision selection compares
// numeric components rather than relying on PostgreSQL text ordering.
func TestRebaseline_SemverOrdering(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()

	const version = "1.8.9.11"
	seedHistory(t, db, "1.8.9.9", version)

	dirFS := buildMigrationFS(t, map[string]string{
		version + "_baseline.sql": "CREATE TABLE migration_sentinel (id INT NOT NULL DEFAULT 1);",
	})
	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	if err := runMigrations(ctx, pool, NewMigrator(dirFS), "rebaseline-semver", "public", version); err != nil {
		t.Fatalf("semver rebaseline: %v", err)
	}

	if len(listBackupTables(t, db)) != 1 {
		t.Fatalf("expected 1 backup table, got %d", len(listBackupTables(t, db)))
	}
	var active string
	if err := db.QueryRow(`SELECT version FROM atlas_schema_revisions`).Scan(&active); err != nil {
		t.Fatalf("read active revision: %v", err)
	}
	if active != version {
		t.Fatalf("expected active version %q, got %q", version, active)
	}
}

// TestRebaseline_MultipleFiles rejects when the migration directory contains
// more than one .sql file.
func TestRebaseline_MultipleFiles(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()

	// Seed valid history.
	seedHistory(t, db, rebaselineVersion)

	// Build a MemDir with two migration files and a valid atlas.sum.
	mem := migrate.OpenMemDir("rebaseline_multi_test")
	defer func() { _ = mem.Close() }()
	_ = mem.WriteFile(rebaselineVersion+"_first.sql", []byte("CREATE TABLE t1(id int);"))
	_ = mem.WriteFile("20260102000000_second.sql", []byte("CREATE TABLE t2(id int);"))
	files, _ := mem.Files()
	hf, err := migrate.NewHashFile(files)
	if err != nil {
		t.Fatalf("compute hash: %v", err)
	}
	sumBytes, err := hf.MarshalText()
	if err != nil {
		t.Fatalf("marshal hash: %v", err)
	}
	_ = mem.WriteFile("atlas.sum", sumBytes)

	// Get a pinned connection for doRebaseline.
	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	defer conn.Close()
	_, _ = conn.ExecContext(ctx, `SET search_path TO "public"`)

	// Call doRebaseline directly — must reject with "exactly 1".
	err = doRebaseline(ctx, conn, mem, rebaselineVersion, "public")
	if err == nil {
		t.Fatal("expected error for multiple files, got nil")
	}
	if !strings.Contains(err.Error(), "exactly 1") {
		t.Errorf("expected 'exactly 1' error, got: %v", err)
	}

	// Assert: no history changes.
	if len(listBackupTables(t, db)) != 0 {
		t.Error("expected no backup tables after multiple files rejection")
	}
}

// TestRebaseline_IncompleteHistory_PartialRevision rejects when the latest
// revision has partial application (applied < total).
func TestRebaseline_IncompleteHistory_PartialRevision(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()
	dirFS := loadRebaselineDir(t)

	// Seed a partially applied revision (applied=1, total=3).
	if _, err := db.ExecContext(ctx, createRevTable); err != nil {
		t.Fatalf("create revisions table: %v", err)
	}
	_, err := db.ExecContext(ctx, `
		INSERT INTO atlas_schema_revisions
			(version, description, type, applied, total, executed_at, execution_time,
			 error, error_stmt, hash, partial_hashes, operator_version)
		VALUES ($1, 'partial_migration', 2, 1, 3, now(), 0, '', '', 'hash_partial', '{}', 'test')`,
		rebaselineVersion)
	if err != nil {
		t.Fatalf("seed partial revision: %v", err)
	}

	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	migrator := NewMigrator(dirFS)
	err = runMigrations(ctx, pool, migrator, "rebaseline-partial", "public", rebaselineVersion)
	if err == nil {
		t.Fatal("expected error for partial revision, got nil")
	}

	// Assert: no history changes.
	if len(listBackupTables(t, db)) != 0 {
		t.Error("expected no backup tables after partial revision rejection")
	}
}

// TestRebaseline_IncompleteHistory_ErrorRevision rejects when the latest
// revision has a non-empty error field.
func TestRebaseline_IncompleteHistory_ErrorRevision(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()
	dirFS := loadRebaselineDir(t)

	// Seed a revision with an error.
	if _, err := db.ExecContext(ctx, createRevTable); err != nil {
		t.Fatalf("create revisions table: %v", err)
	}
	_, err := db.ExecContext(ctx, `
		INSERT INTO atlas_schema_revisions
			(version, description, type, applied, total, executed_at, execution_time,
			 error, error_stmt, hash, partial_hashes, operator_version)
		VALUES ($1, 'error_migration', 2, 1, 1, now(), 0, 'some error occurred', 'BAD SQL', 'hash_error', '{}', 'test')`,
		rebaselineVersion)
	if err != nil {
		t.Fatalf("seed error revision: %v", err)
	}

	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	migrator := NewMigrator(dirFS)
	err = runMigrations(ctx, pool, migrator, "rebaseline-errorrev", "public", rebaselineVersion)
	if err == nil {
		t.Fatal("expected error for error revision, got nil")
	}

	if len(listBackupTables(t, db)) != 0 {
		t.Error("expected no backup tables after error revision rejection")
	}
}

// TestRebaseline_ChecksumFailure rejects when the migration directory checksum
// does not match atlas.sum.
func TestRebaseline_ChecksumFailure(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()

	// Seed valid history.
	seedHistory(t, db, rebaselineVersion)

	// Build a MemDir with one SQL file but a CORRUPTED atlas.sum.
	mem := migrate.OpenMemDir("rebaseline_cksum_test")
	defer func() { _ = mem.Close() }()
	_ = mem.WriteFile(rebaselineVersion+"_test.sql", []byte("CREATE TABLE t(id int);"))
	// Write an atlas.sum with intentionally wrong hash values.
	_ = mem.WriteFile("atlas.sum", []byte("h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n"+
		rebaselineVersion+"_test.sql h1:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=\n"))

	// Get a pinned connection for doRebaseline.
	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	defer conn.Close()
	_, _ = conn.ExecContext(ctx, `SET search_path TO "public"`)

	// Call doRebaseline directly — must reject with checksum error.
	err = doRebaseline(ctx, conn, mem, rebaselineVersion, "public")
	if err == nil {
		t.Fatal("expected error for checksum mismatch, got nil")
	}
	if !strings.Contains(err.Error(), "validate migration dir") {
		t.Errorf("expected checksum validation error, got: %v", err)
	}

	// Assert: no history changes.
	if len(listBackupTables(t, db)) != 0 {
		t.Error("expected no backup tables after checksum rejection")
	}
}

// TestRebaseline_DisabledNormalMigration proves that migration SQL executes
// when the rebaseline setting is empty (normal migration path).
func TestRebaseline_DisabledNormalMigration(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()
	dirFS := loadRebaselineDir(t)

	// Run normal migration (empty rebaseline).
	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	migrator := NewMigrator(dirFS)
	if err := runMigrations(ctx, pool, migrator, "rebaseline-normal", "public", ""); err != nil {
		t.Fatalf("normal migration: %v", err)
	}

	// Assert: migration SQL was executed (sentinel table exists).
	if !tableExists(t, db, "migration_sentinel") {
		t.Fatal("expected migration_sentinel table to exist after normal migration")
	}

	// Assert: revision table has one row (the applied migration).
	if countRevisions(t, db) != 1 {
		t.Fatalf("expected 1 revision after normal migration, got %d", countRevisions(t, db))
	}
}

// TestRebaseline_NormalStartupAfterRebaseline verifies that a normal startup
// with the flag removed accepts the baseline revision and does not re-execute
// the baseline SQL.
func TestRebaseline_NormalStartupAfterRebaseline(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()
	dirFS := loadRebaselineDir(t)

	seedHistory(t, db, "20251201000000", rebaselineVersion)

	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	migrator := NewMigrator(dirFS)
	if err := runMigrations(ctx, pool, migrator, "rebaseline-then-normal-1", "public", rebaselineVersion); err != nil {
		t.Fatalf("rebaseline: %v", err)
	}
	if tableExists(t, db, "migration_sentinel") {
		t.Fatal("rebaseline must not execute baseline SQL")
	}

	if err := runMigrations(ctx, pool, migrator, "rebaseline-then-normal-2", "public", ""); err != nil {
		t.Fatalf("normal startup after rebaseline: %v", err)
	}
	if tableExists(t, db, "migration_sentinel") {
		t.Fatal("normal startup must accept the baseline revision without re-executing SQL")
	}
	if countRevisions(t, db) != 1 {
		t.Fatalf("expected 1 active revision, got %d", countRevisions(t, db))
	}
}

// TestRebaseline_MarkerSurvivesNewMigrations verifies that a permanently
// enabled flag skips the rebaseline branch and applies later migrations.
func TestRebaseline_MarkerSurvivesNewMigrations(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()

	seedHistory(t, db, "20251201000000", rebaselineVersion)

	// Initial rebaseline with the single baseline file.
	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	oneFile := loadRebaselineDir(t)
	baselineSQL := `-- Test migration for rebaseline tests. Creates a sentinel table
-- to verify whether migration SQL was executed.
CREATE TABLE migration_sentinel (id INT NOT NULL DEFAULT 1);
`
	if err := runMigrations(ctx, pool, NewMigrator(oneFile), "rebaseline-before-later", "public", rebaselineVersion); err != nil {
		t.Fatalf("initial rebaseline: %v", err)
	}
	backupBefore, ok := markerBackup(t, db, rebaselineVersion)
	if !ok {
		t.Fatal("expected rebaseline marker")
	}

	// Add a later migration while keeping the flag enabled.
	multiFS := buildMigrationFS(t, map[string]string{
		rebaselineVersion + "_baseline.sql": baselineSQL,
		"20260201000000_later.sql":          "CREATE TABLE later_sentinel (id INT NOT NULL DEFAULT 1);",
	})
	if err := runMigrations(ctx, pool, NewMigrator(multiFS), "rebaseline-with-later", "public", rebaselineVersion); err != nil {
		t.Fatalf("startup with later migration: %v", err)
	}

	if tableExists(t, db, "migration_sentinel") {
		t.Fatal("baseline SQL must not run after rebaseline")
	}
	if !tableExists(t, db, "later_sentinel") {
		t.Fatal("later migration should have been applied")
	}
	if countRevisions(t, db) != 2 {
		t.Fatalf("expected 2 revisions, got %d", countRevisions(t, db))
	}
	if len(listBackupTables(t, db)) != 1 {
		t.Fatalf("expected 1 backup table, got %d", len(listBackupTables(t, db)))
	}
	if backupAfter, ok := markerBackup(t, db, rebaselineVersion); !ok || backupAfter != backupBefore {
		t.Fatalf("marker changed after later migration: before=%q after=%q (exists=%v)", backupBefore, backupAfter, ok)
	}
}

// TestRebaseline_MarkerInconsistent rejects a marker that has no matching
// active revision.
func TestRebaseline_MarkerInconsistent(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()
	dirFS := loadRebaselineDir(t)

	seedHistory(t, db, "20251201000000")

	if _, err := db.ExecContext(ctx, createRebaselineMarkerTable); err != nil {
		t.Fatalf("create marker table: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO `+quoteIdent(rebaselineMarkerTable)+` (version, backup_table) VALUES ($1, $2)`,
		rebaselineVersion, "atlas_schema_revisions_backup_missing",
	); err != nil {
		t.Fatalf("insert marker: %v", err)
	}

	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	err = runMigrations(ctx, pool, NewMigrator(dirFS), "rebaseline-marker-inconsistent", "public", rebaselineVersion)
	if err == nil {
		t.Fatal("expected marker inconsistency error, got nil")
	}
	if !strings.Contains(err.Error(), "marker") {
		t.Errorf("expected marker error, got: %v", err)
	}
	if len(listBackupTables(t, db)) != 0 {
		t.Fatal("marker inconsistency must not create a backup")
	}
}

// TestRebaseline_RepeatedRun verifies that a second enabled call is a no-op:
// one backup table, one active baseline row, and one marker row.
func TestRebaseline_RepeatedRun(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()
	dirFS := loadRebaselineDir(t)

	seedHistory(t, db, "20251201000000", rebaselineVersion)

	// First rebaseline.
	pool1, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool 1: %v", err)
	}
	migrator := NewMigrator(dirFS)
	if err := runMigrations(ctx, pool1, migrator, "rebaseline-repeat1", "public", rebaselineVersion); err != nil {
		t.Fatalf("first rebaseline: %v", err)
	}

	// Second enabled run must see the marker and skip the swap.
	pool2, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool 2: %v", err)
	}
	migrator2 := NewMigrator(dirFS)
	if err := runMigrations(ctx, pool2, migrator2, "rebaseline-repeat2", "public", rebaselineVersion); err != nil {
		t.Fatalf("second rebaseline: %v", err)
	}

	// Assert: exactly one backup table.
	backups := listBackupTables(t, db)
	if len(backups) != 1 {
		t.Fatalf("expected 1 backup table, got %d: %v", len(backups), backups)
	}

	// Assert: the marker points at that backup.
	if backup, ok := markerBackup(t, db, rebaselineVersion); !ok || backup != backups[0] {
		t.Fatalf("expected marker backup %q, got %q (exists=%v)", backups[0], backup, ok)
	}

	// Assert: active table has exactly one baseline row.
	if countRevisions(t, db) != 1 {
		t.Fatalf("expected 1 active revision, got %d", countRevisions(t, db))
	}
}

// TestRebaseline_ConcurrentCalls verifies that two concurrent rebaseline
// callers serialize through the advisory lock, both succeed, and only one
// backup table is created.
func TestRebaseline_ConcurrentCalls(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()
	dirFS := loadRebaselineDir(t)

	seedHistory(t, db, rebaselineVersion)

	var wg sync.WaitGroup
	errs := make([]error, 2)

	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			pool, err := openTestPool(t, env.dsn)
			if err != nil {
				errs[idx] = err
				return
			}
			migrator := NewMigrator(dirFS)
			errs[idx] = runMigrations(ctx, pool, migrator, fmt.Sprintf("rebaseline-concurrent-%d", idx), "public", rebaselineVersion)
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent caller %d failed: %v", i, err)
		}
	}

	// Assert: the second caller saw the marker and did not create a backup.
	backups := listBackupTables(t, db)
	if len(backups) != 1 {
		t.Fatalf("expected exactly 1 backup table, got %d: %v", len(backups), backups)
	}

	// Assert: no deadlock occurred (test completing proves this).
}

// TestRebaseline_NonPublicSchema verifies that rebaseline uses the configured
// schema for the history table, the backup table, and the marker table.
func TestRebaseline_NonPublicSchema(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()

	const schema = "rebaseline_schema"
	if _, err := db.ExecContext(ctx, `CREATE SCHEMA `+quoteIdent(schema)); err != nil {
		t.Fatalf("create schema: %v", err)
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open seed connection: %v", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `SET search_path TO `+quoteIdent(schema)); err != nil {
		t.Fatalf("set seed search_path: %v", err)
	}
	if _, err := conn.ExecContext(ctx, createRevTable); err != nil {
		t.Fatalf("create schema revisions table: %v", err)
	}
	for _, version := range []string{"20251201000000", rebaselineVersion} {
		if _, err := conn.ExecContext(ctx, `
			INSERT INTO atlas_schema_revisions
				(version, description, type, applied, total, executed_at, execution_time,
				 error, error_stmt, hash, partial_hashes, operator_version)
			VALUES ($1, 'migration_' || $1, 2, 1, 1, now(), 0, '', '', 'hash_' || $1, '{}', 'test')`,
			version,
		); err != nil {
			t.Fatalf("seed schema revision %s: %v", version, err)
		}
	}

	dirFS := buildMigrationFS(t, map[string]string{
		rebaselineVersion + "_baseline.sql": "CREATE TABLE rebaseline_sentinel (id INT NOT NULL DEFAULT 1);",
	})
	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	if err := runMigrations(ctx, pool, NewMigrator(dirFS), "rebaseline-schema", schema, rebaselineVersion); err != nil {
		t.Fatalf("schema rebaseline: %v", err)
	}

	rows, err := db.QueryContext(ctx, `
		SELECT table_name FROM information_schema.tables
		WHERE table_schema = $1 AND table_name LIKE 'atlas_schema_revisions_backup_%'
		ORDER BY table_name`, schema)
	if err != nil {
		t.Fatalf("list schema backup tables: %v", err)
	}
	var backups []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			t.Fatalf("scan schema backup table: %v", err)
		}
		backups = append(backups, name)
	}
	rows.Close()
	if len(backups) != 1 {
		t.Fatalf("expected one schema backup table, got %d: %v", len(backups), backups)
	}

	var backup string
	err = db.QueryRowContext(ctx,
		`SELECT backup_table FROM `+quoteIdent(schema)+`.`+quoteIdent(rebaselineMarkerTable)+` WHERE version = $1`,
		rebaselineVersion,
	).Scan(&backup)
	if err != nil {
		t.Fatalf("read schema marker: %v", err)
	}
	if backup != backups[0] {
		t.Fatalf("schema marker backup = %q, want %q", backup, backups[0])
	}

	var active int
	err = db.QueryRowContext(ctx,
		`SELECT count(*) FROM `+quoteIdent(schema)+`.atlas_schema_revisions`,
	).Scan(&active)
	if err != nil {
		t.Fatalf("count schema revisions: %v", err)
	}
	if active != 1 {
		t.Fatalf("expected one schema baseline revision, got %d", active)
	}

	var sentinel bool
	err = db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.tables
			WHERE table_schema = $1 AND table_name = 'rebaseline_sentinel'
		)`, schema).Scan(&sentinel)
	if err != nil {
		t.Fatalf("check schema sentinel: %v", err)
	}
	if sentinel {
		t.Fatal("rebaseline must not execute migration SQL")
	}
}

// TestRebaseline_FailureInventory verifies that after a rejection, the
// active table and backup inventory are unchanged.
func TestRebaseline_FailureInventory(t *testing.T) {
	env := startRebaselinePostgres(t)
	defer env.cleanup()
	ctx := context.Background()
	db := env.openSQLDB(t)
	defer db.Close()
	dirFS := loadRebaselineDir(t)

	// Seed valid history.
	seedHistory(t, db, rebaselineVersion)

	// Record state before.
	revCountBefore := countRevisions(t, db)
	backupsBefore := listBackupTables(t, db)

	// Attempt rebaseline with a mismatched version to trigger rejection.
	pool, err := openTestPool(t, env.dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	migrator := NewMigrator(dirFS)
	err = runMigrations(ctx, pool, migrator, "rebaseline-inventory", "public", "wrong_version")
	if err == nil {
		t.Fatal("expected rejection error, got nil")
	}

	// Assert: state unchanged.
	revCountAfter := countRevisions(t, db)
	if revCountBefore != revCountAfter {
		t.Errorf("revision count changed: before=%d after=%d", revCountBefore, revCountAfter)
	}
	backupsAfter := listBackupTables(t, db)
	if len(backupsBefore) != len(backupsAfter) {
		t.Errorf("backup count changed: before=%d after=%d", len(backupsBefore), len(backupsAfter))
	}
}
