package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"ariga.io/atlas/sql/migrate"
	atlaspostgres "ariga.io/atlas/sql/postgres"
)

const (
	repeatablePrefix = "R__"
	repeatableSuffix = ".sql"

	// repeatableTrackingTable is intentionally unqualified. The migration
	// runner sets search_path to the configured migration schema before this
	// table is created or queried.
	repeatableTrackingTable = "orcacommon_repeatable_migrations"

	createRepeatableTrackingTable = `
CREATE TABLE IF NOT EXISTS orcacommon_repeatable_migrations (
	name       TEXT        NOT NULL PRIMARY KEY,
	checksum   TEXT        NOT NULL,
	applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
)`
)

// repeatableMigration is a root-level R__description.sql file and its
// content checksum. The checksum covers only this file's bytes, so an
// unrelated versioned migration change cannot cause a rerun.
type repeatableMigration struct {
	file        migrate.File
	description string
	checksum    string
}

// splitMigrationDir validates the source directory and builds the Atlas-only
// view of it. Atlas sees versioned files; repeatable files are returned for
// the runner that executes after Atlas completes.
//
// When no repeatable files exist, the original directory is returned
// untouched. That preserves the existing startup path, including its current
// checksum behavior.
func splitMigrationDir(dir migrate.Dir) (migrate.Dir, []repeatableMigration, error) {
	files, err := dir.Files()
	if err != nil {
		return nil, nil, fmt.Errorf("migrate: list migration files: %w", err)
	}

	var (
		versioned  []migrate.File
		repeatable []repeatableMigration
	)
	for _, file := range files {
		description, ok, err := repeatableDescription(file.Name())
		if err != nil {
			return nil, nil, fmt.Errorf("migrate: repeatable migration name %q: %w", file.Name(), err)
		}
		if !ok {
			versioned = append(versioned, file)
			continue
		}
		repeatable = append(repeatable, repeatableMigration{
			file:        file,
			description: description,
			checksum:    repeatableChecksum(file.Bytes()),
		})
	}

	if len(repeatable) == 0 {
		return dir, nil, nil
	}

	// Validate the original directory before filtering. The consumer's
	// atlas.sum must cover both versioned and repeatable files, otherwise a
	// stale checksum could be hidden by the reduced Atlas view.
	if err := migrate.Validate(dir); err != nil {
		return nil, nil, fmt.Errorf("migrate: validate source migration dir: %w", err)
	}

	var filtered migrate.MemDir
	if err := filtered.CopyFiles(versioned); err != nil {
		return nil, nil, fmt.Errorf("migrate: build versioned migration dir: %w", err)
	}
	return &filtered, repeatable, nil
}

// repeatableDescription recognizes only a root-level R__description.sql file.
// The comparison is case-sensitive and requires the exact .sql suffix.
func repeatableDescription(name string) (description string, ok bool, err error) {
	if !strings.HasPrefix(name, repeatablePrefix) || !strings.HasSuffix(name, repeatableSuffix) {
		return "", false, nil
	}
	description = strings.TrimSuffix(strings.TrimPrefix(name, repeatablePrefix), repeatableSuffix)
	if strings.TrimSpace(description) == "" {
		return "", true, fmt.Errorf("repeatable migration description is empty")
	}
	return description, true, nil
}

// repeatableChecksum returns the lowercase hexadecimal SHA-256 of content.
func repeatableChecksum(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// applyRepeatableMigrations creates the tracking table, reads stored
// checksums, executes new or changed files in description order, and records
// each checksum in the same transaction as its SQL.
//
// The caller must already hold the migration advisory lock and must have set
// search_path to the configured migration schema.
func applyRepeatableMigrations(ctx context.Context, conn *sql.Conn, migrations []repeatableMigration) error {
	if len(migrations) == 0 {
		return nil
	}

	if _, err := conn.ExecContext(ctx, createRepeatableTrackingTable); err != nil {
		return fmt.Errorf("migrate: create repeatable tracking table: %w", err)
	}

	stored := make(map[string]string, len(migrations))
	rows, err := conn.QueryContext(ctx, `SELECT name, checksum FROM `+quoteIdent(repeatableTrackingTable))
	if err != nil {
		return fmt.Errorf("migrate: read repeatable checksums: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			name     string
			checksum string
		)
		if err := rows.Scan(&name, &checksum); err != nil {
			return fmt.Errorf("migrate: scan repeatable checksum: %w", err)
		}
		stored[name] = checksum
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("migrate: iterate repeatable checksums: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("migrate: close repeatable checksums: %w", err)
	}

	var pending []repeatableMigration
	for _, migration := range migrations {
		if stored[migration.file.Name()] == migration.checksum {
			slog.DebugContext(ctx, "migrate: repeatable unchanged",
				"name", migration.file.Name(),
				"description", migration.description,
			)
			continue
		}
		pending = append(pending, migration)
	}
	if len(pending) == 0 {
		slog.DebugContext(ctx, "migrate: no repeatable changes", "count", len(migrations))
		return nil
	}

	// Deterministic order: description first, then full filename for
	// duplicate descriptions.
	sort.Slice(pending, func(i, j int) bool {
		if pending[i].description == pending[j].description {
			return pending[i].file.Name() < pending[j].file.Name()
		}
		return pending[i].description < pending[j].description
	})

	driver, err := atlaspostgres.Open(conn)
	if err != nil {
		return fmt.Errorf("migrate: open atlas driver for repeatable migrations: %w", err)
	}

	for _, migration := range pending {
		if err := applyRepeatableMigration(ctx, conn, driver, migration); err != nil {
			slog.ErrorContext(ctx, "migrate: repeatable failed",
				"name", migration.file.Name(),
				"description", migration.description,
				"error", err,
			)
			return err
		}
	}
	return nil
}

// applyRepeatableMigration runs one file and records its checksum in the
// same transaction. A failure rolls back both the SQL and the checksum.
func applyRepeatableMigration(ctx context.Context, conn *sql.Conn, driver migrate.Driver, migration repeatableMigration) error {
	stmts, err := migrate.FileStmts(driver, migration.file)
	if err != nil {
		return fmt.Errorf("migrate: repeatable %s: parse statements: %w", migration.file.Name(), err)
	}

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("migrate: repeatable %s: begin transaction: %w", migration.file.Name(), err)
	}
	defer tx.Rollback()

	for i, stmt := range stmts {
		if strings.TrimSpace(stmt) == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate: repeatable %s: statement %d: %w", migration.file.Name(), i+1, err)
		}
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO `+quoteIdent(repeatableTrackingTable)+`
			(name, checksum, applied_at)
		VALUES ($1, $2, now())
		ON CONFLICT (name) DO UPDATE SET
			checksum = EXCLUDED.checksum,
			applied_at = EXCLUDED.applied_at`,
		migration.file.Name(), migration.checksum,
	); err != nil {
		return fmt.Errorf("migrate: repeatable %s: record checksum: %w", migration.file.Name(), err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migrate: repeatable %s: commit: %w", migration.file.Name(), err)
	}

	slog.InfoContext(ctx, "migrate: repeatable applied",
		"name", migration.file.Name(),
		"description", migration.description,
		"checksum", migration.checksum,
	)
	return nil
}
