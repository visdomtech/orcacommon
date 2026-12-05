//go:build e2e

package postgres_e2e

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"ariga.io/atlas/sql/migrate"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	pg "github.com/visdomtech/orcacommon/postgres"
)

//go:embed testdata/migrations
var migrationsFS embed.FS

//go:embed testdata/rebaseline
var rebaselineFS embed.FS

const (
	rebaselineVersion = "20260101000000"

	createRevTableSQL = `
CREATE TABLE IF NOT EXISTS %s (
	version          TEXT        NOT NULL PRIMARY KEY,
	description      TEXT        NOT NULL DEFAULT '',
	type             INT         NOT NULL DEFAULT 2,
	applied          INT         NOT NULL DEFAULT 0,
	total            INT         NOT NULL DEFAULT 0,
	executed_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
	execution_time   BIGINT      NOT NULL DEFAULT 0,
	error            TEXT        NOT NULL DEFAULT '',
	error_stmt       TEXT        NOT NULL DEFAULT '',
	hash             TEXT        NOT NULL DEFAULT '',
	partial_hashes   TEXT[]      NOT NULL DEFAULT '{}',
	operator_version TEXT        NOT NULL DEFAULT ''
)`

	createMarkerTableSQL = `
CREATE TABLE IF NOT EXISTS %s (
	version      TEXT        NOT NULL PRIMARY KEY,
	backup_table TEXT        NOT NULL DEFAULT '',
	applied_at   TIMESTAMPTZ NOT NULL DEFAULT now()
)`
)

var databaseCounter atomic.Uint64

func databaseDSN(t *testing.T, name string) string {
	t.Helper()
	c := sharedPool.Config().ConnConfig
	u := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(c.User, c.Password),
		Host:   net.JoinHostPort(c.Host, strconv.Itoa(int(c.Port))),
		Path:   name,
	}
	q := u.Query()
	q.Set("sslmode", "disable")
	u.RawQuery = q.Encode()
	return u.String()
}

func adminConn(t *testing.T) *pgx.Conn {
	t.Helper()
	cfg, err := pgx.ParseConfig(databaseDSN(t, "postgres"))
	if err != nil {
		t.Fatalf("parse admin config: %v", err)
	}
	conn, err := pgx.ConnectConfig(context.Background(), cfg)
	if err != nil {
		t.Fatalf("connect admin: %v", err)
	}
	return conn
}

func freshDatabase(t *testing.T) string {
	t.Helper()
	name := fmt.Sprintf("e2e_%d_%d", os.Getpid(), databaseCounter.Add(1))
	conn := adminConn(t)
	if _, err := conn.Exec(context.Background(), "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		conn.Close(context.Background())
		t.Fatalf("create database %q: %v", name, err)
	}
	if err := conn.Close(context.Background()); err != nil {
		t.Fatalf("close admin connection: %v", err)
	}

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		conn, err := pgx.ConnectConfig(ctx, mustAdminConfig(t))
		if err != nil {
			t.Logf("drop database %q: connect admin: %v", name, err)
			return
		}
		defer conn.Close(ctx)
		if _, err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
			t.Logf("drop database %q: %v", name, err)
		}
	})
	return name
}

func mustAdminConfig(t *testing.T) *pgx.ConnConfig {
	t.Helper()
	cfg, err := pgx.ParseConfig(databaseDSN(t, "postgres"))
	if err != nil {
		t.Fatalf("parse admin config: %v", err)
	}
	return cfg
}

func openSQLDB(t *testing.T, dbName string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", databaseDSN(t, dbName))
	if err != nil {
		t.Fatalf("open sql db %q: %v", dbName, err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func testKey(t *testing.T, suffix string) string {
	t.Helper()
	name := strings.NewReplacer("/", "-", " ", "-").Replace(t.Name())
	return "e2e-" + name + "-" + suffix
}

func openKeyedPool(
	t *testing.T,
	dbName, key string,
	migrator *pg.Migrator,
	schema, rebaseline string,
) (*pgxpool.Pool, error) {
	t.Helper()
	cfg := pg.DBConfig{
		MigrationSchema:         schema,
		RebaselineLastMigration: rebaseline,
		DatabaseURLTemplate:     databaseDSN(t, dbName),
	}
	return pg.OpenPoolWithKey(context.Background(), cfg, migrator, key)
}

func openKeyedPoolOK(
	t *testing.T,
	dbName, key string,
	migrator *pg.Migrator,
	schema, rebaseline string,
) *pgxpool.Pool {
	t.Helper()
	pool, err := openKeyedPool(t, dbName, key, migrator, schema, rebaseline)
	if err != nil {
		t.Fatalf("open keyed pool %q: %v", key, err)
	}
	return pool
}

func closeKey(t *testing.T, key string) {
	t.Helper()
	t.Cleanup(func() {
		_ = pg.ClosePoolWithKey(context.Background(), key)
	})
}

func loadMigrationsFS(t *testing.T) fs.FS {
	t.Helper()
	sub, err := fs.Sub(migrationsFS, "testdata/migrations")
	if err != nil {
		t.Fatalf("sub migrations fs: %v", err)
	}
	return sub
}

func loadRebaselineFS(t *testing.T) fs.FS {
	t.Helper()
	sub, err := fs.Sub(rebaselineFS, "testdata/rebaseline")
	if err != nil {
		t.Fatalf("sub rebaseline fs: %v", err)
	}
	return sub
}

func buildMigrationFS(t *testing.T, files map[string]string) fs.FS {
	t.Helper()
	mem := migrate.OpenMemDir("e2e_fixture_" + t.Name())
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

func corruptMigrationFS(files map[string]string) fs.FS {
	result := fstest.MapFS{}
	for name, body := range files {
		result[name] = &fstest.MapFile{Data: []byte(body)}
	}
	result["atlas.sum"] = &fstest.MapFile{Data: []byte("h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n")}
	return result
}

func qualified(schema, table string) string {
	return pgx.Identifier{schema}.Sanitize() + "." + pgx.Identifier{table}.Sanitize()
}

func createRevisionsTable(t *testing.T, db *sql.DB, schema string) {
	t.Helper()
	if _, err := db.Exec(fmt.Sprintf(createRevTableSQL, qualified(schema, "atlas_schema_revisions"))); err != nil {
		t.Fatalf("create revisions table in %q: %v", schema, err)
	}
}

func createMarkerTable(t *testing.T, db *sql.DB, schema string) {
	t.Helper()
	if _, err := db.Exec(fmt.Sprintf(createMarkerTableSQL, qualified(schema, "atlas_schema_revisions_rebaseline"))); err != nil {
		t.Fatalf("create marker table in %q: %v", schema, err)
	}
}

func seedHistory(t *testing.T, db *sql.DB, schema string, versions ...string) {
	t.Helper()
	createRevisionsTable(t, db, schema)
	table := qualified(schema, "atlas_schema_revisions")
	for i, v := range versions {
		desc := fmt.Sprintf("migration_%s", v)
		_, err := db.Exec(`
			INSERT INTO `+table+`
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

func countRevisions(t *testing.T, db *sql.DB, schema string) int {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT count(*) FROM " + qualified(schema, "atlas_schema_revisions")).Scan(&n); err != nil {
		t.Fatalf("count revisions in %q: %v", schema, err)
	}
	return n
}

func tableExists(t *testing.T, db *sql.DB, schema, name string) bool {
	t.Helper()
	var exists bool
	err := db.QueryRow(`
		SELECT EXISTS (
			SELECT 1 FROM information_schema.tables
			WHERE table_schema = $1 AND table_name = $2
		)`, schema, name).Scan(&exists)
	if err != nil {
		t.Fatalf("table exists %q.%q: %v", schema, name, err)
	}
	return exists
}

func listBackupTables(t *testing.T, db *sql.DB, schema string) []string {
	t.Helper()
	rows, err := db.Query(`
		SELECT table_name FROM information_schema.tables
		WHERE table_schema = $1 AND table_name LIKE 'atlas_schema_revisions_backup_%'
		ORDER BY table_name`, schema)
	if err != nil {
		t.Fatalf("list backup tables in %q: %v", schema, err)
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

func markerBackup(t *testing.T, db *sql.DB, schema, version string) (string, bool) {
	t.Helper()
	if !tableExists(t, db, schema, "atlas_schema_revisions_rebaseline") {
		return "", false
	}
	var backup string
	err := db.QueryRow(
		"SELECT backup_table FROM "+qualified(schema, "atlas_schema_revisions_rebaseline")+" WHERE version = $1",
		version,
	).Scan(&backup)
	if err == sql.ErrNoRows {
		return "", false
	}
	if err != nil {
		t.Fatalf("read rebaseline marker: %v", err)
	}
	return backup, true
}

func relationExists(t *testing.T, db *sql.DB, name string) bool {
	t.Helper()
	var exists bool
	if err := db.QueryRow("SELECT to_regclass($1) IS NOT NULL", name).Scan(&exists); err != nil {
		t.Fatalf("relation exists %q: %v", name, err)
	}
	return exists
}

func repeatableTrackingCount(t *testing.T, db *sql.DB, schema string) int {
	t.Helper()
	var count int
	if err := db.QueryRow("SELECT count(*) FROM " + qualified(schema, "orcacommon_repeatable_migrations")).Scan(&count); err != nil {
		t.Fatalf("count repeatable tracking rows: %v", err)
	}
	return count
}

func repeatableTrackingChecksum(t *testing.T, db *sql.DB, schema, name string) string {
	t.Helper()
	var checksum string
	if err := db.QueryRow(
		"SELECT checksum FROM "+qualified(schema, "orcacommon_repeatable_migrations")+" WHERE name = $1",
		name,
	).Scan(&checksum); err != nil {
		t.Fatalf("read repeatable checksum for %q: %v", name, err)
	}
	return checksum
}
