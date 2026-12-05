//go:build e2e

package postgres_e2e

import (
	"testing"

	pg "github.com/visdomtech/orcacommon/postgres"
)

func TestRepeatableMigrations_LifecycleAndFailure(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	key := testKey(t, "repeatable-lifecycle")
	closeKey(t, key)

	files := map[string]string{
		"20260101000000_create_demo.sql": "CREATE TABLE repeatable_demo (id int);",
		"R__a_once.sql":                  "CREATE TABLE repeatable_once (id int);",
		"R__b_view.sql":                  "CREATE VIEW repeatable_view AS SELECT id FROM repeatable_demo;",
	}
	migrator := pg.NewMigrator(buildMigrationFS(t, files))
	if _, err := openKeyedPool(t, dbName, key, migrator, "public", ""); err != nil {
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

	if _, err := openKeyedPool(t, dbName, key, migrator, "public", ""); err != nil {
		t.Fatalf("unchanged repeatable run: %v", err)
	}
	if count := repeatableTrackingCount(t, db, "public"); count != 2 {
		t.Fatalf("unchanged run tracking rows = %d, want 2", count)
	}

	before := repeatableTrackingChecksum(t, db, "public", "R__b_view.sql")
	files["R__b_view.sql"] = "CREATE VIEW repeatable_view AS SELECT id FROM missing_table;"
	files["R__c_pending.sql"] = "CREATE TABLE repeatable_pending (id int);"
	if _, err := openKeyedPool(t, dbName, key, pg.NewMigrator(buildMigrationFS(t, files)), "public", ""); err == nil {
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
	if _, err := openKeyedPool(t, dbName, key, pg.NewMigrator(buildMigrationFS(t, files)), "public", ""); err != nil {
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
		dbName := freshDatabase(t)
		db := openSQLDB(t, dbName)
		key := testKey(t, "rebaseline-fresh")
		closeKey(t, key)

		files := map[string]string{
			"20260101000000_baseline.sql": "CREATE TABLE rebaseline_fresh (id int);",
			"R__a_view.sql":               "CREATE VIEW rebaseline_fresh_view AS SELECT id FROM rebaseline_fresh;",
		}
		if _, err := openKeyedPool(t, dbName, key, pg.NewMigrator(buildMigrationFS(t, files)), "public", "20260101000000"); err != nil {
			t.Fatalf("fresh rebaseline: %v", err)
		}
		if count := countRevisions(t, db, "public"); count != 1 {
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
		dbName := freshDatabase(t)
		db := openSQLDB(t, dbName)
		if _, err := db.Exec(`CREATE TABLE rebaseline_existing (id int, value text)`); err != nil {
			t.Fatalf("create existing table: %v", err)
		}
		seedHistory(t, db, "public", "20251201000000", "20260102000000")

		key := testKey(t, "rebaseline-existing")
		closeKey(t, key)
		files := map[string]string{
			"20260102000000_baseline.sql": "CREATE TABLE rebaseline_existing (id int, value text);",
			"R__a_view.sql":               "CREATE VIEW rebaseline_existing_view AS SELECT id, value FROM rebaseline_existing;",
		}
		if _, err := openKeyedPool(t, dbName, key, pg.NewMigrator(buildMigrationFS(t, files)), "public", "20260102000000"); err != nil {
			t.Fatalf("existing-history rebaseline: %v", err)
		}
		if count := countRevisions(t, db, "public"); count != 1 {
			t.Fatalf("existing rebaseline history rows = %d, want 1", count)
		}
		if backups := listBackupTables(t, db, "public"); len(backups) != 1 {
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
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	key := testKey(t, "repeatable-openpool")
	closeKey(t, key)

	files := map[string]string{
		"20260101000000_create_demo.sql": "CREATE TABLE openpool_demo (id int);",
		"R__a_view.sql":                  "CREATE VIEW openpool_view AS SELECT id FROM openpool_demo;",
	}
	if _, err := openKeyedPool(t, dbName, key, pg.NewMigrator(buildMigrationFS(t, files)), "public", ""); err != nil {
		t.Fatalf("OpenPoolWithKey with repeatables: %v", err)
	}
	if count := repeatableTrackingCount(t, db, "public"); count != 1 {
		t.Fatalf("openpool tracking rows = %d, want 1", count)
	}
	if !relationExists(t, db, "public.openpool_view") {
		t.Fatal("OpenPoolWithKey did not apply the repeatable")
	}
}

func TestRepeatableMigrations_SearchPath(t *testing.T) {
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	key := testKey(t, "repeatable-search-path")
	closeKey(t, key)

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
	if _, err := openKeyedPool(t, dbName, key, pg.NewMigrator(buildMigrationFS(t, files)), "public", ""); err != nil {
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
	dbName := freshDatabase(t)
	db := openSQLDB(t, dbName)
	key := testKey(t, "repeatable-rebaseline-search-path")
	closeKey(t, key)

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
	if _, err := openKeyedPool(t, dbName, key, pg.NewMigrator(buildMigrationFS(t, files)), "public", "20260101000000"); err != nil {
		t.Fatalf("fresh rebaseline with a search_path-changing repeatable: %v", err)
	}
	if count := countRevisions(t, db, "public"); count != 1 {
		t.Fatalf("fresh rebaseline history rows = %d, want 1", count)
	}
	if count := repeatableTrackingCount(t, db, "public"); count != 1 {
		t.Fatalf("fresh rebaseline tracking rows = %d, want 1", count)
	}
	if !relationExists(t, db, "repeatable_rebaseline_schema.repeatable_rebaseline_view") {
		t.Fatal("fresh rebaseline repeatable did not run in its configured search_path")
	}
	if backup, ok := markerBackup(t, db, "public", "20260101000000"); !ok || backup != "" {
		t.Fatalf("fresh rebaseline marker = (%q, %v), want empty backup and present", backup, ok)
	}
}
