package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
	"time"

	"ariga.io/atlas/sql/migrate"
	"ariga.io/atlas/sql/postgres"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
)

// advisoryLockKey is a stable application-wide lock key for serialising migrations across replicas.
const advisoryLockKey = int64(773492011)

const (
	// rebaselineMarkerTable records completed rebaseline/fresh-bootstrap
	// operations so retries and restarts do not repeat the history swap.
	rebaselineMarkerTable = "atlas_schema_revisions_rebaseline"
	// An empty backup_table records a fresh bootstrap with no history to back up.
	createRebaselineMarkerTable = `
CREATE TABLE IF NOT EXISTS atlas_schema_revisions_rebaseline (
	version       TEXT        NOT NULL PRIMARY KEY,
	backup_table  TEXT        NOT NULL DEFAULT '',
	applied_at    TIMESTAMPTZ NOT NULL DEFAULT now()
)`
)

// Migrator bundles the migration file source. It is passed to OpenPool
// (and internally to runMigrations) to locate the embedded migration files.
type Migrator struct {
	migrationFiles fs.FS
}

// NewMigrator creates a Migrator with the supplied migration file source.
func NewMigrator(migrationFiles fs.FS) *Migrator {
	return &Migrator{
		migrationFiles: migrationFiles,
	}
}

// runMigrations applies all pending versioned migrations from the Migrator's
// file source. It acquires a PostgreSQL advisory lock to prevent concurrent
// replicas from racing. Returns a non-nil error if any migration fails;
// callers must not start the server in that case.
//
// When rebaseline is non-empty, the function first checks whether the target
// baseline was already recorded. If not, a non-empty history is rebaselined
// atomically, while absent or empty history falls through to normal migration.
// See doRebaseline for the full precondition list and atomic sequence.
func runMigrations(ctx context.Context, pool *pgxpool.Pool, migrator *Migrator, key string, schema string, rebaseline string) error {
	if migrator == nil {
		return nil
	}

	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()

	dir, err := embedDir(migrator.migrationFiles, key)
	if err != nil {
		return fmt.Errorf("migrate: open migration dir: %w", err)
	}
	dir, repeatables, err := splitMigrationDir(dir)
	if err != nil {
		return err
	}

	// Pin a dedicated connection for advisory lock ownership and (when
	// enabled) the rebaseline transaction. This prevents the lock from
	// drifting between pooled sessions.
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("migrate: acquire connection: %w", err)
	}
	defer conn.Close()

	// Set search_path on the pinned connection so that atlas and
	// rebaseline operations target the specified schema.
	if err := setSearchPath(ctx, conn, schema); err != nil {
		return err
	}
	// Reset search_path before returning the connection to the pool so
	// that subsequent borrowers do not inherit the modified session state.
	defer func() {
		if _, err := conn.ExecContext(context.Background(), "RESET search_path"); err != nil {
			slog.WarnContext(ctx, "migrate: failed to reset search_path", "error", err)
		}
	}()

	if err := acquireAdvisoryLock(ctx, conn); err != nil {
		return err
	}
	defer releaseAdvisoryLock(ctx, conn)

	freshBootstrap := false
	if rebaseline != "" {
		freshBootstrap, err = resolveRebaseline(ctx, conn, dir, schema, rebaseline)
		if err != nil {
			return err
		}
		if freshBootstrap {
			if err := ensureRebaselineMarkerTable(ctx, conn); err != nil {
				return fmt.Errorf("migrate: rebaseline: prepare marker table: %w", err)
			}
		}
	}

	if err := applyMigrations(ctx, conn, dir); err != nil {
		return err
	}
	if err := applyRepeatableMigrations(ctx, conn, schema, repeatables); err != nil {
		return err
	}

	// Record the fresh bootstrap only after migration succeeds. This keeps a
	// retry from treating a partially applied fresh database as baselined.
	if freshBootstrap {
		// Repeatable or versioned SQL may leave search_path changed; the
		// history lookup below must target the configured migration schema.
		if err := setSearchPath(ctx, conn, schema); err != nil {
			return err
		}
		if err := recordFreshRebaseline(ctx, conn, rebaseline); err != nil {
			return err
		}
	}
	return nil
}

// resolveRebaseline validates an existing marker, performs the rebaseline for a
// non-empty history, or reports that the normal migration path should run on a
// fresh history and record a fresh marker.
func resolveRebaseline(ctx context.Context, conn *sql.Conn, dir migrate.Dir, schema string, version string) (bool, error) {
	applied, err := rebaselineAlreadyApplied(ctx, conn, schema, version)
	if err != nil {
		return false, err
	}
	if applied {
		slog.InfoContext(ctx, "atlas migration: rebaseline already applied; continuing normal migration",
			"version", version)
		return false, nil
	}

	state, err := readRevisionHistoryState(ctx, conn, schema)
	if err != nil {
		return false, err
	}
	ok, err := migrationDirHasVersion(dir, version)
	if err != nil {
		return false, fmt.Errorf("migrate: rebaseline: inspect migration files: %w", err)
	}
	if !ok {
		return false, fmt.Errorf("migrate: rebaseline: configured version %q is not present in migration files", version)
	}
	switch state {
	case revisionHistoryAbsent:
		slog.InfoContext(ctx, "atlas migration: history absent; treating as fresh",
			"version", version)
	case revisionHistoryEmpty:
		slog.WarnContext(ctx, "atlas migration: history table is empty; treating as fresh",
			"version", version)
	default:
		recovered, err := recoverFreshBootstrap(ctx, conn, schema, version)
		if err != nil {
			return false, err
		}
		if recovered {
			return false, nil
		}
		return false, doRebaseline(ctx, conn, dir, version, schema)
	}

	return true, nil
}

// applyMigrations opens the Atlas driver on the pinned connection and executes
// all pending migrations.
func applyMigrations(ctx context.Context, conn *sql.Conn, dir migrate.Dir) error {
	driver, err := postgres.Open(conn)
	if err != nil {
		return fmt.Errorf("migrate: open atlas driver: %w", err)
	}

	rrw := newPGRevisions(conn)
	if err := rrw.init(ctx); err != nil {
		return fmt.Errorf("migrate: init revisions table: %w", err)
	}

	allOpts := []migrate.ExecutorOption{
		migrate.WithExecOrder(migrate.ExecOrderNonLinear),
		migrate.WithAllowDirty(true),
	}

	executor, err := migrate.NewExecutor(driver, dir, rrw, allOpts...)
	if err != nil {
		return fmt.Errorf("migrate: new executor: %w", err)
	}

	pending, err := executor.Pending(ctx)
	if errors.Is(err, migrate.ErrNoPendingFiles) {
		slog.InfoContext(ctx, "atlas migration: no pending migrations")
		return nil
	}
	if err != nil {
		return fmt.Errorf("migrate: list pending: %w", err)
	}

	slog.InfoContext(ctx, "atlas migration: applying migrations", "count", len(pending))
	for _, f := range pending {
		start := time.Now()
		applyErr := executor.Execute(ctx, f)
		durMs := time.Since(start).Milliseconds()
		if applyErr != nil {
			slog.ErrorContext(ctx, "atlas migration: failed",
				"version", f.Version(),
				"description", f.Desc(),
				"direction", "up",
				"duration_ms", durMs,
				"error", applyErr.Error(),
			)
			return fmt.Errorf("migrate: apply %s: %w", f.Version(), applyErr)
		}
		slog.InfoContext(ctx, "atlas migration: applied",
			"version", f.Version(),
			"description", f.Desc(),
			"direction", "up",
			"duration_ms", durMs,
		)
	}
	return nil
}

// revisionHistoryState classifies the migration history without creating it.
type revisionHistoryState int

const (
	revisionHistoryAbsent revisionHistoryState = iota
	revisionHistoryEmpty
	revisionHistoryPresent
)

// readRevisionHistoryState reports whether atlas_schema_revisions is absent,
// empty, or contains at least one revision.
func readRevisionHistoryState(ctx context.Context, conn *sql.Conn, schema string) (revisionHistoryState, error) {
	var exists bool
	if err := conn.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = $1 AND table_name = 'atlas_schema_revisions')`,
		schema,
	).Scan(&exists); err != nil {
		return 0, fmt.Errorf("migrate: rebaseline: check history table: %w", err)
	}
	if !exists {
		return revisionHistoryAbsent, nil
	}

	var count int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM atlas_schema_revisions`).Scan(&count); err != nil {
		return 0, fmt.Errorf("migrate: rebaseline: count history revisions: %w", err)
	}
	if count == 0 {
		return revisionHistoryEmpty, nil
	}
	return revisionHistoryPresent, nil
}

// rebaselineMarkerTableExists reports whether the marker table exists in schema.
func rebaselineMarkerTableExists(ctx context.Context, conn *sql.Conn, schema string) (bool, error) {
	var exists bool
	err := conn.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = $1 AND table_name = $2)`,
		schema, rebaselineMarkerTable,
	).Scan(&exists)
	return exists, err
}

// rebaselineAlreadyApplied reports whether a completed rebaseline marker exists
// for version. When a marker exists, the active history must still contain that
// revision; a missing or incomplete revision is an inconsistent state and fails
// closed.
func rebaselineAlreadyApplied(ctx context.Context, conn *sql.Conn, schema string, version string) (bool, error) {
	markerExists, err := rebaselineMarkerTableExists(ctx, conn, schema)
	if err != nil {
		return false, fmt.Errorf("migrate: rebaseline: check marker table: %w", err)
	}
	if !markerExists {
		return false, nil
	}

	var backupTable string
	err = conn.QueryRowContext(ctx,
		`SELECT backup_table FROM `+quoteIdent(rebaselineMarkerTable)+` WHERE version = $1`,
		version,
	).Scan(&backupTable)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("migrate: rebaseline: read marker: %w", err)
	}

	var historyExists bool
	if err := conn.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = $1 AND table_name = 'atlas_schema_revisions')`,
		schema,
	).Scan(&historyExists); err != nil {
		return false, fmt.Errorf("migrate: rebaseline: check history for marker: %w", err)
	}
	if !historyExists {
		return false, fmt.Errorf("migrate: rebaseline: marker exists for version %q but atlas_schema_revisions is missing", version)
	}

	rev, err := newPGRevisions(conn).ReadRevision(ctx, version)
	if errors.Is(err, migrate.ErrRevisionNotExist) {
		return false, fmt.Errorf("migrate: rebaseline: marker exists for version %q but active history has no matching revision", version)
	}
	if err != nil {
		return false, fmt.Errorf("migrate: rebaseline: read revision for marker: %w", err)
	}
	if rev.Applied != rev.Total {
		return false, fmt.Errorf("migrate: rebaseline: marker version %q is partially applied (applied=%d, total=%d)", version, rev.Applied, rev.Total)
	}
	if rev.Error != "" {
		return false, fmt.Errorf("migrate: rebaseline: marker version %q has error: %s", version, rev.Error)
	}

	slog.InfoContext(ctx, "atlas migration: rebaseline marker validated",
		"version", version, "backup_table", backupTable)
	return true, nil
}

// recoverFreshBootstrap records a marker when the marker table already exists
// and the history contains only revisions at or after version. This covers a
// fresh migration that succeeded but failed to write its marker. A missing
// marker table means this is an existing history, so doRebaseline must handle
// it. Any older revision also forces the rebaseline path.
func recoverFreshBootstrap(ctx context.Context, conn *sql.Conn, schema, version string) (bool, error) {
	markerExists, err := rebaselineMarkerTableExists(ctx, conn, schema)
	if err != nil {
		return false, fmt.Errorf("migrate: rebaseline: check marker table for fresh recovery: %w", err)
	}
	if !markerExists {
		return false, nil
	}

	revs, err := newPGRevisions(conn).ReadRevisions(ctx)
	if err != nil {
		return false, fmt.Errorf("migrate: rebaseline: read history for fresh recovery: %w", err)
	}

	found := false
	for _, rev := range revs {
		if compareVersions(rev.Version, version) < 0 {
			return false, nil
		}
		if rev.Applied != rev.Total || rev.Error != "" {
			return false, nil
		}
		if rev.Version == version {
			found = true
		}
	}
	if !found {
		return false, nil
	}

	if err := writeRebaselineMarker(ctx, conn, version, ""); err != nil {
		return false, fmt.Errorf("migrate: rebaseline: recover fresh marker: %w", err)
	}
	slog.InfoContext(ctx, "atlas migration: fresh baseline marker recovered", "version", version)
	return true, nil
}

// recordFreshRebaseline records a successful fresh bootstrap. The configured
// version must have been applied by the normal migration path.
func recordFreshRebaseline(ctx context.Context, conn *sql.Conn, version string) error {
	var applied bool
	if err := conn.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM atlas_schema_revisions WHERE version = $1)`,
		version,
	).Scan(&applied); err != nil {
		return fmt.Errorf("migrate: rebaseline: check fresh baseline revision: %w", err)
	}
	if !applied {
		return fmt.Errorf("migrate: rebaseline: configured version %q was not applied during fresh migration", version)
	}
	if err := writeRebaselineMarker(ctx, conn, version, ""); err != nil {
		return fmt.Errorf("migrate: rebaseline: record fresh marker: %w", err)
	}
	slog.InfoContext(ctx, "atlas migration: fresh baseline recorded", "version", version)
	return nil
}

// writeRebaselineMarker creates the marker table if needed and inserts a row for
// version. It must run in the same transaction as the history swap when one is
// performed.
func writeRebaselineMarker(ctx context.Context, db execQuerier, version string, backupTable string) error {
	if err := ensureRebaselineMarkerTable(ctx, db); err != nil {
		return fmt.Errorf("create marker table: %w", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO `+quoteIdent(rebaselineMarkerTable)+` (version, backup_table) VALUES ($1, $2)`,
		version, backupTable,
	); err != nil {
		return fmt.Errorf("insert marker: %w", err)
	}
	return nil
}

func ensureRebaselineMarkerTable(ctx context.Context, db execQuerier) error {
	_, err := db.ExecContext(ctx, createRebaselineMarkerTable)
	return err
}

// migrationDirHasVersion reports whether dir contains a migration file with the
// given version.
func migrationDirHasVersion(dir migrate.Dir, version string) (bool, error) {
	files, err := dir.Files()
	if err != nil {
		return false, fmt.Errorf("list migration files: %w", err)
	}
	for _, f := range files {
		if f.Version() == version {
			return true, nil
		}
	}
	return false, nil
}

// embedDir loads the embedded FS into a MemDir so Atlas can read it.
func embedDir(fsys fs.FS, key string) (migrate.Dir, error) {
	mem := migrate.OpenMemDir(fmt.Sprintf("migrations_%s", key))
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	seen := make(map[string]string) // version prefix -> first file seen
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		// Repeatable files have no Atlas version; leave them out of the
		// duplicate-version guard so multiple R__ files are valid.
		if strings.HasSuffix(name, ".sql") {
			_, repeatable, err := repeatableDescription(name)
			if err != nil {
				return nil, fmt.Errorf("migrate: repeatable migration name %q: %w", name, err)
			}
			if !repeatable {
				if ver := versionPrefix(name); ver != "" {
					if prev, ok := seen[ver]; ok {
						return nil, fmt.Errorf(
							"migrate: duplicate migration version %q: files %q and %q share the same version prefix "+
								"(Atlas versions must be unique; rename one file to a different timestamp)",
							ver, prev, name,
						)
					}
					seen[ver] = name
				}
			}
		}
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, err
		}
		slog.Info("write mem sql file", "name", name, "size", len(data))
		if err := mem.WriteFile(name, data); err != nil {
			return nil, err
		}
	}
	return mem, nil
}

// versionPrefix extracts the Atlas migration version (the part before the
// first underscore) from a migration filename, e.g.
// "20260712100000_desc.sql" -> "20260712100000". Returns "" for filenames
// that don't follow the {version}_{description}.sql convention.
func versionPrefix(name string) string {
	idx := strings.Index(name, "_")
	if idx <= 0 {
		return ""
	}
	return name[:idx]
}

func acquireAdvisoryLock(ctx context.Context, conn *sql.Conn) error {
	const maxWait = 30 * time.Second
	const poll = 500 * time.Millisecond
	deadline := time.Now().Add(maxWait)
	for {
		var locked bool
		if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", advisoryLockKey).Scan(&locked); err != nil {
			return fmt.Errorf("migrate: advisory lock query: %w", err)
		}
		if locked {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("migrate: could not acquire advisory lock within %s", maxWait)
		}
		slog.InfoContext(ctx, "atlas migration: waiting for advisory lock")
		time.Sleep(poll)
	}
}

func releaseAdvisoryLock(ctx context.Context, conn *sql.Conn) {
	if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", advisoryLockKey); err != nil {
		slog.WarnContext(ctx, "atlas migration: failed to release advisory lock", "error", err)
	}
}

// execQuerier abstracts *sql.DB, *sql.Conn, and *sql.Tx for query execution.
// All three types implement this interface.
type execQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// pgRevisions is a PostgreSQL-backed RevisionReadWriter that persists migration state.
type pgRevisions struct {
	db      execQuerier
	typeMap *pgtype.Map
}

func newPGRevisions(db execQuerier) *pgRevisions {
	m := pgtype.NewMap()
	m.RegisterDefaultPgType([]string{}, "text[]")
	return &pgRevisions{db: db, typeMap: m}
}

const createRevTable = `
CREATE TABLE IF NOT EXISTS atlas_schema_revisions (
	version         TEXT        NOT NULL PRIMARY KEY,
	description     TEXT        NOT NULL DEFAULT '',
	type            INT         NOT NULL DEFAULT 2,
	applied         INT         NOT NULL DEFAULT 0,
	total           INT         NOT NULL DEFAULT 0,
	executed_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
	execution_time  BIGINT      NOT NULL DEFAULT 0,
	error           TEXT        NOT NULL DEFAULT '',
	error_stmt      TEXT        NOT NULL DEFAULT '',
	hash            TEXT        NOT NULL DEFAULT '',
	partial_hashes  TEXT[]      NOT NULL DEFAULT '{}',
	operator_version TEXT       NOT NULL DEFAULT ''
)`

func (r *pgRevisions) init(ctx context.Context) error {
	_, err := r.db.ExecContext(ctx, createRevTable)
	return err
}

// isEmpty reports whether the revisions table has zero rows.
func (r *pgRevisions) isEmpty(ctx context.Context) (bool, error) {
	var n int
	err := r.db.QueryRowContext(ctx, "SELECT count(*) FROM atlas_schema_revisions").Scan(&n)
	if err != nil {
		return false, err
	}
	return n == 0, nil
}

func (r *pgRevisions) Ident() *migrate.TableIdent {
	return &migrate.TableIdent{Name: "atlas_schema_revisions"}
}

func (r *pgRevisions) ReadRevisions(ctx context.Context) ([]*migrate.Revision, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT version, description, type, applied, total,
		       executed_at, execution_time, error, error_stmt,
		       hash, partial_hashes, operator_version
		FROM atlas_schema_revisions ORDER BY version`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var revs []*migrate.Revision
	for rows.Next() {
		rev, err := r.scanRevision(rows)
		if err != nil {
			return nil, err
		}
		revs = append(revs, rev)
	}
	return revs, rows.Err()
}

func (r *pgRevisions) ReadRevision(ctx context.Context, version string) (*migrate.Revision, error) {
	row := r.db.QueryRowContext(ctx, `
		SELECT version, description, type, applied, total,
		       executed_at, execution_time, error, error_stmt,
		       hash, partial_hashes, operator_version
		FROM atlas_schema_revisions WHERE version = $1`, version)
	rev, err := r.scanRevision(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, migrate.ErrRevisionNotExist
	}
	return rev, err
}

func (r *pgRevisions) WriteRevision(ctx context.Context, rev *migrate.Revision) error {
	partial := rev.PartialHashes
	if partial == nil {
		partial = []string{}
	}
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO atlas_schema_revisions
		  (version, description, type, applied, total, executed_at, execution_time,
		   error, error_stmt, hash, partial_hashes, operator_version)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		ON CONFLICT (version) DO UPDATE SET
		  description=EXCLUDED.description, type=EXCLUDED.type,
		  applied=EXCLUDED.applied, total=EXCLUDED.total,
		  executed_at=EXCLUDED.executed_at, execution_time=EXCLUDED.execution_time,
		  error=EXCLUDED.error, error_stmt=EXCLUDED.error_stmt,
		  hash=EXCLUDED.hash, partial_hashes=EXCLUDED.partial_hashes,
		  operator_version=EXCLUDED.operator_version`,
		rev.Version, rev.Description, int(rev.Type), rev.Applied, rev.Total,
		rev.ExecutedAt, rev.ExecutionTime.Nanoseconds(),
		rev.Error, rev.ErrorStmt, rev.Hash, partial, rev.OperatorVersion,
	)
	return err
}

func (r *pgRevisions) DeleteRevision(ctx context.Context, version string) error {
	_, err := r.db.ExecContext(ctx, "DELETE FROM atlas_schema_revisions WHERE version = $1", version)
	return err
}

type scanner interface {
	Scan(dest ...any) error
}

func (r *pgRevisions) scanRevision(s scanner) (*migrate.Revision, error) {
	var (
		rev           migrate.Revision
		execTimeNanos int64
		partialHashes []string
		revType       int
	)
	err := s.Scan(
		&rev.Version, &rev.Description, &revType, &rev.Applied, &rev.Total,
		&rev.ExecutedAt, &execTimeNanos, &rev.Error, &rev.ErrorStmt,
		&rev.Hash, r.typeMap.SQLScanner(&partialHashes), &rev.OperatorVersion,
	)
	if err != nil {
		return nil, err
	}
	rev.Type = migrate.RevisionType(revType)
	rev.ExecutionTime = time.Duration(execTimeNanos)
	rev.PartialHashes = partialHashes
	return &rev, nil
}

// quoteIdent quotes a PostgreSQL identifier (schema/table name) to prevent SQL injection.
// It doubles any embedded double-quotes and wraps the result in double-quotes.
func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func setSearchPath(ctx context.Context, conn *sql.Conn, schema string) error {
	if _, err := conn.ExecContext(ctx, "SET search_path TO "+quoteIdent(schema)); err != nil {
		return fmt.Errorf("migrate: set search_path to %q: %w", schema, err)
	}
	return nil
}

// doRebaseline replaces the existing migration history with a single baseline
// revision. It validates all preconditions, backs up the old history table,
// creates a fresh one, and writes the baseline revision and marker — all
// atomically. The caller must ensure that no marker exists for version.
//
// Preconditions (all checked before any persistent change):
//  1. Migration directory checksum is valid (atlas.sum matches files).
//  2. Exactly one versioned migration file exists in the directory.
//  3. The migration file version matches the configured rebaseline version.
//  4. The atlas_schema_revisions table exists and is non-empty.
//  5. The latest revision version matches the configured rebaseline version.
//  6. The latest revision is fully applied (applied == total) with no error.
//
// Atomic operation (single transaction):
//  1. Rename atlas_schema_revisions to atlas_schema_revisions_backup_<timestamp>.
//  2. Rename the primary-key index to <backup_table>_pkey.
//  3. Create a fresh atlas_schema_revisions table.
//  4. Write one baseline revision for the migration file.
//  5. Write the rebaseline marker.
//  6. Commit (or rollback on any failure).
//
// The migration file SQL is never executed.
func doRebaseline(ctx context.Context, conn *sql.Conn, dir migrate.Dir, version string, schema string) (err error) {
	start := time.Now()
	defer func() {
		if err != nil {
			slog.ErrorContext(ctx, "atlas migration: rebaseline failed", "error", err)
		}
	}()
	// 1. Validate migration directory checksum.
	if err := migrate.Validate(dir); err != nil {
		return fmt.Errorf("migrate: rebaseline: validate migration dir: %w", err)
	}

	// 2. Require exactly one migration file.
	files, err := dir.Files()
	if err != nil {
		return fmt.Errorf("migrate: rebaseline: list migration files: %w", err)
	}
	if len(files) != 1 {
		return fmt.Errorf("migrate: rebaseline: expected exactly 1 migration file, found %d", len(files))
	}

	// 3. Require file version to match configured version.
	fileVersion := files[0].Version()
	if fileVersion != version {
		return fmt.Errorf("migrate: rebaseline: migration file version %q does not match configured version %q", fileVersion, version)
	}

	// 4. Check history table existence without creating it.
	var tableExists bool
	if err := conn.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = $1 AND table_name = 'atlas_schema_revisions')`,
		schema,
	).Scan(&tableExists); err != nil {
		return fmt.Errorf("migrate: rebaseline: check history table: %w", err)
	}
	if !tableExists {
		return fmt.Errorf("migrate: rebaseline: atlas_schema_revisions table does not exist in schema %q", schema)
	}

	// 5-6. Read the latest revision and validate preconditions.
	latest, err := latestRevision(ctx, conn)
	if err != nil {
		return err
	}
	if latest.Version != version {
		return fmt.Errorf("migrate: rebaseline: latest history version %q does not match configured version %q", latest.Version, version)
	}
	if latest.Applied != latest.Total {
		return fmt.Errorf("migrate: rebaseline: latest revision %q is partially applied (applied=%d, total=%d)", latest.Version, latest.Applied, latest.Total)
	}
	if latest.Error != "" {
		return fmt.Errorf("migrate: rebaseline: latest revision %q has error: %s", latest.Version, latest.Error)
	}

	// --- Begin atomic operation ---
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("migrate: rebaseline: begin transaction: %w", err)
	}
	defer tx.Rollback()

	// Generate backup timestamp.
	now := time.Now().UTC()
	ts := fmt.Sprintf("%04d%02d%02dT%02d%02d%02d%09dZ",
		now.Year(), now.Month(), now.Day(),
		now.Hour(), now.Minute(), now.Second(), now.Nanosecond())
	backupTable := "atlas_schema_revisions_backup_" + ts
	backupIndex := backupTable + "_pkey"

	// 1. Rename the existing history table to the backup name.
	if _, err := tx.ExecContext(ctx,
		fmt.Sprintf("ALTER TABLE %s RENAME TO %s", quoteIdent("atlas_schema_revisions"), quoteIdent(backupTable)),
	); err != nil {
		return fmt.Errorf("migrate: rebaseline: rename history table: %w", err)
	}

	// 2. Rename the primary-key index so the fresh table can use the original name.
	// PostgreSQL auto-generates the PK index name as <table>_pkey when the
	// constraint is unnamed (which createRevTable relies on). If a future
	// change names the constraint explicitly, this must be updated.
	if _, err := tx.ExecContext(ctx,
		fmt.Sprintf("ALTER INDEX %s RENAME TO %s", quoteIdent("atlas_schema_revisions_pkey"), quoteIdent(backupIndex)),
	); err != nil {
		return fmt.Errorf("migrate: rebaseline: rename primary key index: %w", err)
	}

	// 3. Create the fresh history table.
	rrw := newPGRevisions(tx)
	if err := rrw.init(ctx); err != nil {
		return fmt.Errorf("migrate: rebaseline: create fresh history table: %w", err)
	}

	// 4. Write the baseline revision. Populate the hash from the migration
	// file checksum so that Atlas tooling can verify content integrity.
	hf, err := dir.Checksum()
	if err != nil {
		return fmt.Errorf("migrate: rebaseline: read migration checksum: %w", err)
	}
	fileHash, err := migrationFileHash(hf, files[0].Name())
	if err != nil {
		return fmt.Errorf("migrate: rebaseline: %w", err)
	}
	rev := &migrate.Revision{
		Version:     fileVersion,
		Description: files[0].Desc(),
		Type:        migrate.RevisionTypeBaseline,
		Applied:     1,
		Total:       1,
		ExecutedAt:  time.Now().UTC(),
		Hash:        fileHash,
	}
	if err := rrw.WriteRevision(ctx, rev); err != nil {
		return fmt.Errorf("migrate: rebaseline: write baseline revision: %w", err)
	}

	// 5. Record the marker in the same transaction as the history swap.
	if err := writeRebaselineMarker(ctx, tx, version, backupTable); err != nil {
		return fmt.Errorf("migrate: rebaseline: write marker: %w", err)
	}

	// 6. Commit.
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migrate: rebaseline: commit: %w", err)
	}

	slog.InfoContext(ctx, "atlas migration: rebaseline complete",
		"version", fileVersion,
		"backup_table", backupTable,
		"duration_ms", time.Since(start).Milliseconds(),
	)
	return nil
}

// latestRevision returns the highest revision in atlas_schema_revisions using
// compareVersions. Reading all rows avoids PostgreSQL text ordering, which
// misorders numeric dot-separated versions such as 1.8.9.9 and 1.8.9.11.
func latestRevision(ctx context.Context, conn *sql.Conn) (*migrate.Revision, error) {
	rows, err := conn.QueryContext(ctx, `SELECT version, applied, total, error FROM atlas_schema_revisions`)
	if err != nil {
		return nil, fmt.Errorf("migrate: rebaseline: read history revisions: %w", err)
	}
	defer rows.Close()

	var (
		latest *migrate.Revision
		found  bool
	)
	for rows.Next() {
		var (
			version string
			applied int
			total   int
			revErr  string
		)
		if err := rows.Scan(&version, &applied, &total, &revErr); err != nil {
			return nil, fmt.Errorf("migrate: rebaseline: scan history revision: %w", err)
		}
		if !found || compareVersions(version, latest.Version) > 0 {
			latest = &migrate.Revision{
				Version: version,
				Applied: applied,
				Total:   total,
				Error:   revErr,
			}
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("migrate: rebaseline: iterate history revisions: %w", err)
	}
	if !found {
		return nil, fmt.Errorf("migrate: rebaseline: atlas_schema_revisions table exists but contains no rows")
	}
	return latest, nil
}

// compareVersions orders dot-separated versions. The supported format is
// numeric components, including zero-padded timestamps and numeric semver-like
// values. Non-numeric components fall back to lexical comparison and are not
// part of the supported contract.
func compareVersions(a, b string) int {
	if a == b {
		return 0
	}
	aParts := strings.Split(a, ".")
	bParts := strings.Split(b, ".")
	n := len(aParts)
	if len(bParts) > n {
		n = len(bParts)
	}
	for i := 0; i < n; i++ {
		aPart, bPart := "0", "0"
		if i < len(aParts) && aParts[i] != "" {
			aPart = aParts[i]
		}
		if i < len(bParts) && bParts[i] != "" {
			bPart = bParts[i]
		}
		if cmp := compareVersionPart(aPart, bPart); cmp != 0 {
			return cmp
		}
	}
	return 0
}

func compareVersionPart(a, b string) int {
	if !isDigits(a) || !isDigits(b) {
		return strings.Compare(a, b)
	}
	a = strings.TrimLeft(a, "0")
	b = strings.TrimLeft(b, "0")
	if a == "" {
		a = "0"
	}
	if b == "" {
		b = "0"
	}
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// migrationFileHash returns the atlas.sum hash for name. Missing entries are an
// error: the baseline revision must never be written with an empty hash.
func migrationFileHash(hf migrate.HashFile, name string) (string, error) {
	for _, entry := range hf {
		if entry.N != name {
			continue
		}
		if entry.H == "" {
			break
		}
		return entry.H, nil
	}
	return "", fmt.Errorf("checksum entry missing for %q", name)
}

// Ensure pgRevisions implements the interface at compile time.
var _ migrate.RevisionReadWriter = (*pgRevisions)(nil)

// Compile-time checks: *sql.DB, *sql.Conn, and *sql.Tx all satisfy execQuerier.
var (
	_ execQuerier = (*sql.DB)(nil)
	_ execQuerier = (*sql.Conn)(nil)
	_ execQuerier = (*sql.Tx)(nil)
)
