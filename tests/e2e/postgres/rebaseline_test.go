//go:build e2e

package postgres_e2e

import (
	"context"
	"io/fs"
	"strings"
	"sync"
	"testing"

	pg "github.com/visdomtech/orcacommon/postgres"
)

func TestRebaseline_Success(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	seedHistory(t, db, "public", "20251201000000", rebaselineVersion)

	if got := countRevisions(t, db, "public"); got != 2 {
		t.Fatalf("expected 2 seeded revisions, got %d", got)
	}

	key := testKey(t, "success")
	closeKey(t, key)
	if _, err := openKeyedPool(t, dbName, key, pg.NewMigrator(loadRebaselineFS(t)), "public", rebaselineVersion); err != nil {
		t.Fatalf("rebaseline: %v", err)
	}

	backups := listBackupTables(t, db, "public")
	if len(backups) != 1 {
		t.Fatalf("expected 1 backup table, got %d: %v", len(backups), backups)
	}

	var backupCount int
	if err := db.QueryRow("SELECT count(*) FROM " + qualified("public", backups[0])).Scan(&backupCount); err != nil {
		t.Fatalf("count backup rows: %v", err)
	}
	if backupCount != 2 {
		t.Fatalf("expected 2 rows in backup, got %d", backupCount)
	}
	if got := countRevisions(t, db, "public"); got != 1 {
		t.Fatalf("expected 1 active revision, got %d", got)
	}

	var version, description string
	var revType int
	err := db.QueryRow(`SELECT version, description, type FROM public.atlas_schema_revisions LIMIT 1`).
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
	if revType != 1 {
		t.Errorf("expected revision type 1 (baseline), got %d", revType)
	}
	if tableExists(t, db, "public", "migration_sentinel") {
		t.Fatal("expected migration_sentinel to NOT exist (rebaseline must not execute SQL)")
	}
}

func TestRebaseline_NoSchemaExecution(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	seedHistory(t, db, "public", rebaselineVersion)

	key := testKey(t, "noexec")
	closeKey(t, key)
	if _, err := openKeyedPool(t, dbName, key, pg.NewMigrator(loadRebaselineFS(t)), "public", rebaselineVersion); err != nil {
		t.Fatalf("rebaseline: %v", err)
	}
	if tableExists(t, db, "public", "migration_sentinel") {
		t.Fatal("migration SQL was executed during rebaseline — it must not run")
	}
}

func TestRebaseline_FreshHistory(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)

	key := testKey(t, "fresh")
	closeKey(t, key)
	migrator := pg.NewMigrator(loadRebaselineFS(t))
	if _, err := openKeyedPool(t, dbName, key, migrator, "public", rebaselineVersion); err != nil {
		t.Fatalf("fresh boot with rebaseline flag: %v", err)
	}

	if !tableExists(t, db, "public", "migration_sentinel") {
		t.Fatal("expected baseline SQL to run on a fresh database")
	}
	if got := countRevisions(t, db, "public"); got != 1 {
		t.Fatalf("expected 1 revision after fresh migration, got %d", got)
	}
	if got := len(listBackupTables(t, db, "public")); got != 0 {
		t.Fatal("fresh database must not create a backup table")
	}
	if backup, ok := markerBackup(t, db, "public", rebaselineVersion); !ok || backup != "" {
		t.Fatalf("expected fresh marker with empty backup, got %q (exists=%v)", backup, ok)
	}

	if _, err := openKeyedPool(t, dbName, key, migrator, "public", rebaselineVersion); err != nil {
		t.Fatalf("fresh restart with rebaseline flag: %v", err)
	}
	if got := len(listBackupTables(t, db, "public")); got != 0 {
		t.Fatal("fresh restart must not create a backup table")
	}
	if got := countRevisions(t, db, "public"); got != 1 {
		t.Fatalf("expected 1 revision after restart, got %d", got)
	}
}

func TestRebaseline_EmptyHistory(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	createRevisionsTable(t, db, "public")

	key := testKey(t, "empty")
	closeKey(t, key)
	if _, err := openKeyedPool(t, dbName, key, pg.NewMigrator(loadRebaselineFS(t)), "public", rebaselineVersion); err != nil {
		t.Fatalf("empty history with rebaseline flag: %v", err)
	}

	if !tableExists(t, db, "public", "migration_sentinel") {
		t.Fatal("expected baseline SQL to run on an empty history")
	}
	if got := countRevisions(t, db, "public"); got != 1 {
		t.Fatalf("expected 1 revision after empty-history migration, got %d", got)
	}
	if got := len(listBackupTables(t, db, "public")); got != 0 {
		t.Fatal("empty history must not create a backup table")
	}
	if backup, ok := markerBackup(t, db, "public", rebaselineVersion); !ok || backup != "" {
		t.Fatalf("expected fresh marker with empty backup, got %q (exists=%v)", backup, ok)
	}
}

func TestRebaseline_FreshMultipleFiles(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	migrator := pg.NewMigrator(buildMigrationFS(t, map[string]string{
		rebaselineVersion + "_baseline.sql": "CREATE TABLE migration_sentinel (id INT NOT NULL DEFAULT 1);",
		"20260201000000_later.sql":          "CREATE TABLE later_sentinel (id INT NOT NULL DEFAULT 1);",
	}))

	key := testKey(t, "fresh-multi")
	closeKey(t, key)
	if _, err := openKeyedPool(t, dbName, key, migrator, "public", rebaselineVersion); err != nil {
		t.Fatalf("fresh multi-file boot: %v", err)
	}

	if !tableExists(t, db, "public", "migration_sentinel") || !tableExists(t, db, "public", "later_sentinel") {
		t.Fatal("expected both migration files to run on a fresh database")
	}
	if got := countRevisions(t, db, "public"); got != 2 {
		t.Fatalf("expected 2 revisions, got %d", got)
	}
	if got := len(listBackupTables(t, db, "public")); got != 0 {
		t.Fatal("fresh multi-file boot must not create a backup table")
	}
	if backup, ok := markerBackup(t, db, "public", rebaselineVersion); !ok || backup != "" {
		t.Fatalf("expected fresh marker with empty backup, got %q (exists=%v)", backup, ok)
	}
}

func TestRebaseline_FreshMarkerFailureRecovery(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	migrator := pg.NewMigrator(buildMigrationFS(t, map[string]string{
		rebaselineVersion + "_baseline.sql": "CREATE TABLE marker_migration_sentinel (id INT NOT NULL DEFAULT 1);",
		"20260201000000_later.sql":          "CREATE TABLE marker_later_sentinel (id INT NOT NULL DEFAULT 1);",
	}))

	createMarkerTable(t, db, "public")
	if _, err := db.Exec(`
		CREATE OR REPLACE FUNCTION rebaseline_marker_failure() RETURNS trigger AS $$
		BEGIN
			RAISE EXCEPTION 'forced marker failure';
		END;
		$$ LANGUAGE plpgsql`); err != nil {
		t.Fatalf("create failure function: %v", err)
	}
	if _, err := db.Exec(`
		CREATE TRIGGER rebaseline_marker_failure_trigger
		BEFORE INSERT ON public.atlas_schema_revisions_rebaseline
		FOR EACH ROW EXECUTE FUNCTION rebaseline_marker_failure()`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}

	key := testKey(t, "marker-failure")
	closeKey(t, key)
	_, err := openKeyedPool(t, dbName, key, migrator, "public", rebaselineVersion)
	if err == nil {
		t.Fatal("expected marker failure, got nil")
	}
	if !strings.Contains(err.Error(), "marker") {
		t.Errorf("expected marker error, got: %v", err)
	}
	if got := countRevisions(t, db, "public"); got != 2 {
		t.Fatalf("expected both fresh migrations applied, got %d revisions", got)
	}
	if _, ok := markerBackup(t, db, "public", rebaselineVersion); ok {
		t.Fatal("failed marker insert must not leave a marker row")
	}

	if _, err := db.Exec(`DROP TRIGGER rebaseline_marker_failure_trigger ON public.atlas_schema_revisions_rebaseline`); err != nil {
		t.Fatalf("drop failure trigger: %v", err)
	}
	if _, err := db.Exec(`DROP FUNCTION rebaseline_marker_failure()`); err != nil {
		t.Fatalf("drop failure function: %v", err)
	}

	if _, err := openKeyedPool(t, dbName, key, migrator, "public", rebaselineVersion); err != nil {
		t.Fatalf("fresh marker recovery: %v", err)
	}
	if backup, ok := markerBackup(t, db, "public", rebaselineVersion); !ok || backup != "" {
		t.Fatalf("expected recovered fresh marker with empty backup, got %q (exists=%v)", backup, ok)
	}
	if got := len(listBackupTables(t, db, "public")); got != 0 {
		t.Fatalf("fresh recovery must not create a backup, got %d", got)
	}
}

func TestRebaseline_FreshVersionMissing(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	migrator := pg.NewMigrator(buildMigrationFS(t, map[string]string{
		"20250101000000_old.sql": "CREATE TABLE migration_sentinel (id INT NOT NULL DEFAULT 1);",
	}))

	key := testKey(t, "fresh-version-missing")
	closeKey(t, key)
	_, err := openKeyedPool(t, dbName, key, migrator, "public", rebaselineVersion)
	if err == nil {
		t.Fatal("expected error when configured version is absent from the migration set")
	}
	if !strings.Contains(err.Error(), "not present") {
		t.Errorf("expected missing-version error, got: %v", err)
	}
	if tableExists(t, db, "public", "atlas_schema_revisions") {
		t.Fatal("no migration should run when the configured version is absent")
	}
	if tableExists(t, db, "public", "migration_sentinel") {
		t.Fatal("no migration SQL should run when the configured version is absent")
	}
}

func TestRebaseline_VersionMismatch_HistoryLatest(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	seedHistory(t, db, "public", "20251201000000", "20251202000000")

	key := testKey(t, "history-mismatch")
	closeKey(t, key)
	_, err := openKeyedPool(t, dbName, key, pg.NewMigrator(loadRebaselineFS(t)), "public", rebaselineVersion)
	if err == nil {
		t.Fatal("expected error for version mismatch, got nil")
	}
	if !strings.Contains(err.Error(), "rebaseline") || !strings.Contains(err.Error(), "version") {
		t.Errorf("expected rebaseline version mismatch error, got: %v", err)
	}
	if got := countRevisions(t, db, "public"); got != 2 {
		t.Errorf("expected 2 revisions unchanged, got %d", got)
	}
	if got := len(listBackupTables(t, db, "public")); got != 0 {
		t.Error("expected no backup tables after version mismatch")
	}
}

func TestRebaseline_VersionMismatch_FileVersion(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	wrongVersion := "99999999999999"
	seedHistory(t, db, "public", wrongVersion)

	key := testKey(t, "file-mismatch")
	closeKey(t, key)
	_, err := openKeyedPool(t, dbName, key, pg.NewMigrator(loadRebaselineFS(t)), "public", wrongVersion)
	if err == nil {
		t.Fatal("expected error for file version mismatch, got nil")
	}
	if got := len(listBackupTables(t, db, "public")); got != 0 {
		t.Error("expected no backup tables after file version mismatch")
	}
}

func TestRebaseline_SemverOrdering(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	const version = "1.8.9.11"
	seedHistory(t, db, "public", "1.8.9.9", version)
	migrator := pg.NewMigrator(buildMigrationFS(t, map[string]string{
		version + "_baseline.sql": "CREATE TABLE migration_sentinel (id INT NOT NULL DEFAULT 1);",
	}))

	key := testKey(t, "semver")
	closeKey(t, key)
	if _, err := openKeyedPool(t, dbName, key, migrator, "public", version); err != nil {
		t.Fatalf("semver rebaseline: %v", err)
	}
	if got := len(listBackupTables(t, db, "public")); got != 1 {
		t.Fatalf("expected 1 backup table, got %d", got)
	}
	var active string
	if err := db.QueryRow(`SELECT version FROM public.atlas_schema_revisions`).Scan(&active); err != nil {
		t.Fatalf("read active revision: %v", err)
	}
	if active != version {
		t.Fatalf("expected active version %q, got %q", version, active)
	}
}

func TestRebaseline_MultipleFiles(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	seedHistory(t, db, "public", rebaselineVersion)
	migrator := pg.NewMigrator(buildMigrationFS(t, map[string]string{
		rebaselineVersion + "_first.sql": "CREATE TABLE t1(id int);",
		"20260102000000_second.sql":      "CREATE TABLE t2(id int);",
	}))

	key := testKey(t, "multiple")
	closeKey(t, key)
	_, err := openKeyedPool(t, dbName, key, migrator, "public", rebaselineVersion)
	if err == nil {
		t.Fatal("expected error for multiple files, got nil")
	}
	if !strings.Contains(err.Error(), "exactly 1") {
		t.Errorf("expected 'exactly 1' error, got: %v", err)
	}
	if got := len(listBackupTables(t, db, "public")); got != 0 {
		t.Error("expected no backup tables after multiple files rejection")
	}
}

func TestRebaseline_IncompleteHistory_PartialRevision(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	createRevisionsTable(t, db, "public")
	if _, err := db.Exec(`
		INSERT INTO public.atlas_schema_revisions
			(version, description, type, applied, total, executed_at, execution_time,
			 error, error_stmt, hash, partial_hashes, operator_version)
		VALUES ($1, 'partial_migration', 2, 1, 3, now(), 0, '', '', 'hash_partial', '{}', 'test')`,
		rebaselineVersion); err != nil {
		t.Fatalf("seed partial revision: %v", err)
	}

	key := testKey(t, "partial")
	closeKey(t, key)
	_, err := openKeyedPool(t, dbName, key, pg.NewMigrator(loadRebaselineFS(t)), "public", rebaselineVersion)
	if err == nil {
		t.Fatal("expected error for partial revision, got nil")
	}
	if got := len(listBackupTables(t, db, "public")); got != 0 {
		t.Error("expected no backup tables after partial revision rejection")
	}
}

func TestRebaseline_IncompleteHistory_ErrorRevision(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	createRevisionsTable(t, db, "public")
	if _, err := db.Exec(`
		INSERT INTO public.atlas_schema_revisions
			(version, description, type, applied, total, executed_at, execution_time,
			 error, error_stmt, hash, partial_hashes, operator_version)
		VALUES ($1, 'error_migration', 2, 1, 1, now(), 0, 'some error occurred', 'BAD SQL', 'hash_error', '{}', 'test')`,
		rebaselineVersion); err != nil {
		t.Fatalf("seed error revision: %v", err)
	}

	key := testKey(t, "error-revision")
	closeKey(t, key)
	_, err := openKeyedPool(t, dbName, key, pg.NewMigrator(loadRebaselineFS(t)), "public", rebaselineVersion)
	if err == nil {
		t.Fatal("expected error for error revision, got nil")
	}
	if got := len(listBackupTables(t, db, "public")); got != 0 {
		t.Error("expected no backup tables after error revision rejection")
	}
}

func TestRebaseline_ChecksumFailure(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	seedHistory(t, db, "public", rebaselineVersion)
	migrator := pg.NewMigrator(corruptMigrationFS(map[string]string{
		rebaselineVersion + "_test.sql": "CREATE TABLE t(id int);",
	}))

	key := testKey(t, "checksum")
	closeKey(t, key)
	_, err := openKeyedPool(t, dbName, key, migrator, "public", rebaselineVersion)
	if err == nil {
		t.Fatal("expected error for checksum mismatch, got nil")
	}
	if !strings.Contains(err.Error(), "validate migration dir") {
		t.Errorf("expected checksum validation error, got: %v", err)
	}
	if got := len(listBackupTables(t, db, "public")); got != 0 {
		t.Error("expected no backup tables after checksum rejection")
	}
}

func TestRebaseline_DisabledNormalMigration(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)

	key := testKey(t, "normal")
	closeKey(t, key)
	if _, err := openKeyedPool(t, dbName, key, pg.NewMigrator(loadRebaselineFS(t)), "public", ""); err != nil {
		t.Fatalf("normal migration: %v", err)
	}
	if !tableExists(t, db, "public", "migration_sentinel") {
		t.Fatal("expected migration_sentinel table to exist after normal migration")
	}
	if got := countRevisions(t, db, "public"); got != 1 {
		t.Fatalf("expected 1 revision after normal migration, got %d", got)
	}
}

func TestRebaseline_NormalStartupAfterRebaseline(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	seedHistory(t, db, "public", "20251201000000", rebaselineVersion)

	key := testKey(t, "then-normal")
	closeKey(t, key)
	migrator := pg.NewMigrator(loadRebaselineFS(t))
	if _, err := openKeyedPool(t, dbName, key, migrator, "public", rebaselineVersion); err != nil {
		t.Fatalf("rebaseline: %v", err)
	}
	if tableExists(t, db, "public", "migration_sentinel") {
		t.Fatal("rebaseline must not execute baseline SQL")
	}
	if _, err := openKeyedPool(t, dbName, key, migrator, "public", ""); err != nil {
		t.Fatalf("normal startup after rebaseline: %v", err)
	}
	if tableExists(t, db, "public", "migration_sentinel") {
		t.Fatal("normal startup must accept the baseline revision without re-executing SQL")
	}
	if got := countRevisions(t, db, "public"); got != 1 {
		t.Fatalf("expected 1 active revision, got %d", got)
	}
}

func TestRebaseline_MarkerSurvivesNewMigrations(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	seedHistory(t, db, "public", "20251201000000", rebaselineVersion)

	key := testKey(t, "marker-later")
	closeKey(t, key)
	baselineSQLBytes, err := fs.ReadFile(loadRebaselineFS(t), rebaselineVersion+"_rebaseline_test.sql")
	if err != nil {
		t.Fatalf("read embedded baseline SQL: %v", err)
	}
	baselineSQL := string(baselineSQLBytes)
	if _, err := openKeyedPool(t, dbName, key, pg.NewMigrator(loadRebaselineFS(t)), "public", rebaselineVersion); err != nil {
		t.Fatalf("initial rebaseline: %v", err)
	}
	backupBefore, ok := markerBackup(t, db, "public", rebaselineVersion)
	if !ok {
		t.Fatal("expected rebaseline marker")
	}

	multiFS := buildMigrationFS(t, map[string]string{
		rebaselineVersion + "_rebaseline_test.sql": baselineSQL,
		"20260201000000_later.sql":                 "CREATE TABLE later_sentinel (id INT NOT NULL DEFAULT 1);",
	})
	if _, err := openKeyedPool(t, dbName, key, pg.NewMigrator(multiFS), "public", rebaselineVersion); err != nil {
		t.Fatalf("startup with later migration: %v", err)
	}

	if tableExists(t, db, "public", "migration_sentinel") {
		t.Fatal("baseline SQL must not run after rebaseline")
	}
	if !tableExists(t, db, "public", "later_sentinel") {
		t.Fatal("later migration should have been applied")
	}
	if got := countRevisions(t, db, "public"); got != 2 {
		t.Fatalf("expected 2 revisions, got %d", got)
	}
	if got := len(listBackupTables(t, db, "public")); got != 1 {
		t.Fatalf("expected 1 backup table, got %d", got)
	}
	if backupAfter, ok := markerBackup(t, db, "public", rebaselineVersion); !ok || backupAfter != backupBefore {
		t.Fatalf("marker changed after later migration: before=%q after=%q (exists=%v)", backupBefore, backupAfter, ok)
	}
}

func TestRebaseline_MarkerInconsistent(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	seedHistory(t, db, "public", "20251201000000")
	createMarkerTable(t, db, "public")
	if _, err := db.Exec(
		`INSERT INTO public.atlas_schema_revisions_rebaseline (version, backup_table) VALUES ($1, $2)`,
		rebaselineVersion, "atlas_schema_revisions_backup_missing",
	); err != nil {
		t.Fatalf("insert marker: %v", err)
	}

	key := testKey(t, "marker-inconsistent")
	closeKey(t, key)
	_, err := openKeyedPool(t, dbName, key, pg.NewMigrator(loadRebaselineFS(t)), "public", rebaselineVersion)
	if err == nil {
		t.Fatal("expected marker inconsistency error, got nil")
	}
	if !strings.Contains(err.Error(), "marker") {
		t.Errorf("expected marker error, got: %v", err)
	}
	if got := len(listBackupTables(t, db, "public")); got != 0 {
		t.Fatal("marker inconsistency must not create a backup")
	}
}

func TestRebaseline_RepeatedRun(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	seedHistory(t, db, "public", "20251201000000", rebaselineVersion)

	key := testKey(t, "repeat")
	closeKey(t, key)
	migrator := pg.NewMigrator(loadRebaselineFS(t))
	if _, err := openKeyedPool(t, dbName, key, migrator, "public", rebaselineVersion); err != nil {
		t.Fatalf("first rebaseline: %v", err)
	}
	if _, err := openKeyedPool(t, dbName, key, migrator, "public", rebaselineVersion); err != nil {
		t.Fatalf("second rebaseline: %v", err)
	}

	backups := listBackupTables(t, db, "public")
	if len(backups) != 1 {
		t.Fatalf("expected 1 backup table, got %d: %v", len(backups), backups)
	}
	if backup, ok := markerBackup(t, db, "public", rebaselineVersion); !ok || backup != backups[0] {
		t.Fatalf("expected marker backup %q, got %q (exists=%v)", backups[0], backup, ok)
	}
	if got := countRevisions(t, db, "public"); got != 1 {
		t.Fatalf("expected 1 active revision, got %d", got)
	}
}

func TestRebaseline_ConcurrentCalls(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	seedHistory(t, db, "public", rebaselineVersion)

	dsn := databaseDSN(t, dbName)
	migrator := pg.NewMigrator(loadRebaselineFS(t))
	keys := []string{testKey(t, "concurrent-0"), testKey(t, "concurrent-1")}
	for _, key := range keys {
		closeKey(t, key)
	}

	var wg sync.WaitGroup
	errs := make([]error, len(keys))
	for i, key := range keys {
		wg.Add(1)
		go func(idx int, key string) {
			defer wg.Done()
			cfg := pg.DBConfig{
				DatabaseURLTemplate:     dsn,
				RebaselineLastMigration: rebaselineVersion,
				MigrationSchema:         "public",
			}
			_, errs[idx] = pg.OpenPoolWithKey(context.Background(), cfg, migrator, key)
		}(i, key)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent caller %d failed: %v", i, err)
		}
	}
	if got := len(listBackupTables(t, db, "public")); got != 1 {
		t.Fatalf("expected exactly 1 backup table, got %d", got)
	}
}

func TestRebaseline_NonPublicSchema(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	const schema = "rebaseline_schema"
	if _, err := db.Exec(`CREATE SCHEMA IF NOT EXISTS rebaseline_schema`); err != nil {
		t.Fatalf("create schema: %v", err)
	}

	seedHistory(t, db, schema, "20251201000000", rebaselineVersion)

	migrator := pg.NewMigrator(buildMigrationFS(t, map[string]string{
		rebaselineVersion + "_baseline.sql": "CREATE TABLE rebaseline_sentinel (id INT NOT NULL DEFAULT 1);",
	}))
	key := testKey(t, "schema")
	closeKey(t, key)
	if _, err := openKeyedPool(t, dbName, key, migrator, schema, rebaselineVersion); err != nil {
		t.Fatalf("schema rebaseline: %v", err)
	}

	rows, err := db.Query(`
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
	if backup, ok := markerBackup(t, db, schema, rebaselineVersion); !ok || backup != backups[0] {
		t.Fatalf("schema marker backup = %q, want %q (exists=%v)", backup, backups[0], ok)
	}
	if got := countRevisions(t, db, schema); got != 1 {
		t.Fatalf("expected one schema baseline revision, got %d", got)
	}
	if tableExists(t, db, schema, "rebaseline_sentinel") {
		t.Fatal("rebaseline must not execute migration SQL")
	}
}

func TestRebaseline_FailureInventory(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	seedHistory(t, db, "public", rebaselineVersion)

	revCountBefore := countRevisions(t, db, "public")
	backupsBefore := listBackupTables(t, db, "public")

	key := testKey(t, "inventory")
	closeKey(t, key)
	_, err := openKeyedPool(t, dbName, key, pg.NewMigrator(loadRebaselineFS(t)), "public", "wrong_version")
	if err == nil {
		t.Fatal("expected rejection error, got nil")
	}
	if got := countRevisions(t, db, "public"); got != revCountBefore {
		t.Errorf("revision count changed: before=%d after=%d", revCountBefore, got)
	}
	if got := len(listBackupTables(t, db, "public")); got != len(backupsBefore) {
		t.Errorf("backup count changed: before=%d after=%d", len(backupsBefore), got)
	}
}
