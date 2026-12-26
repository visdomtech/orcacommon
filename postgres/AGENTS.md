# PostgreSQL Utilities

Connection pool management, Atlas-based migration runner, Cloud SQL connector, embedded Postgres provisioning, and TestContainer support. Provides a single `OpenPool` entry point that handles the full lifecycle: connect → migrate → return pool.

## Architecture

```
OpenPool(ctx, dbcfg, migrator)
    │
    ├── CloudSQLInstance set → openCloudSQL() (cloudsqlconn dialer)
    │
    └── Connect(ctx, dbcfg.ResolveURL(), key)
         │
         ├── "postgres:embedded:" prefix
         │    └── Provision embedded Postgres (fergusstrange/embedded-postgres/v2)
         │         ├── Per-data-path lock (probe and start never interleave)
         │         ├── Reuse existing instance (check PID file + port liveness)
         │         ├── Or fetch binaries via the v2 download cache, then start on a free port
         │         └── plpgsql probe (fail fast when the server cannot load libraries)
         │
         ├── "postgres:tc:" prefix
         │    └── Provision TestContainer (postgres Docker image)
         │
         └── Standard postgres:// URL → pgxpool.New()
    │
    └── runMigrations(ctx, pool, migrator, key, schema, rebaseline)
         ├── Load migration files from embed.FS into Atlas MemDir
         │    └── Duplicate version prefix detection (clear error)
         ├── Split source dir (when repeatables exist): validate the original atlas.sum
         │    ├── Versioned files → filtered Atlas MemDir
         │    └── Root-level R__description.sql files → repeatable runner
         ├── Set search_path to MigrationSchema (default: "public")
         ├── Acquire PostgreSQL advisory lock (key: 773492011, 30s timeout)
         │    └── Pinned *sql.Conn for session-level lock ownership
         ├── Rebaseline branch (when DB_REBASELINE_LAST_MIGRATION is set)
         │    ├── Validate migration dir checksum
         │    ├── Require exactly 1 versioned migration file matching configured version
         │    ├── Validate latest history revision matches and is complete
         │    ├── Atomic: rename old table → backup, rename pkey index
         │    ├── Atomic: create fresh table, write baseline revision
         │    └── Return (migration SQL never executes)
         ├── Open Atlas postgres driver (on pinned connection)
         ├── pgRevisions (custom RevisionReadWriter backed by atlas_schema_revisions)
         ├── Execute pending versioned migrations (non-linear order, WithAllowDirty)
         └── Execute new or changed repeatables in description order (one transaction per file)
```

## Components

### `DBConfig` (`dbconfig.go`)
Database connection parameters populated by the consuming service, typically
from its appconfig layer. The library does not read environment variables.
`ResolveURL()` expands a URL template with credential placeholders.
`IsEmbeddedPostgres()` and `IsTestContainer()` detect special connection modes.
`DBConfigFromReader(r, prefix)` materializes `DBConfig` from an `appconfig.Reader` (caller checks `r.Err()`).
`errors.go` provides `SQLState*` constants, `IsSQLState`, `Is*Violation`, `IsRetryableTxError`, `ConstraintName` (all `errors.As`-based so wrapped `*pgconn.PgError` values are handled), and the pool/tx-agnostic `Querier` and `TxQuerier` interfaces.
Implements `slog.LogValuer` (password redacted).

### `OpenPool` / `OpenPoolWithKey` (`pool.go`)
Process-wide singleton pool (or keyed pools for multi-database setups). Double-checked locking on a global map. Pool creation flow via `createPool`: connect → migrate → cache on success. On migration failure, the pool is closed and the error propagated — the pool is **not** cached (all-or-nothing). Uses pgxpool defaults (MaxConns = `runtime.NumCPU()`); consumers needing custom pool sizing should configure `pgxpool.Config` directly.

### `ClosePoolWithKey` / `ClosePools` (`pool.go`)
Runtime teardown for one keyed pool, or all currently registered keys, created by `OpenPoolWithKey` — no process exit required.
- **Empty key** → error `non-empty key is required` (mirrors `OpenPoolWithKey`).
- **Unknown key** → silent no-op, returns `nil` (idempotent, safe in `defer`).
- **Known key** → the cached `pgxpool` is removed from `keyedPools` and closed, then the embedded Postgres entry registered under the same key by `Connect` is removed from `embeddedInstances` and stopped through the shared `stopWithForceKill` path (library-started instances close via `server.Close()` and reused instances get SIGINT, then PID poll up to `stopTimeout`, SIGKILL fallback, and stale `postmaster.pid` cleanup).
- **Ordering** → the pool is closed *before* the embedded instance is stopped, matching `ClosePools` ordering. Both map deletions happen under `keyedPoolLock` / `embeddedPGLock` (never nested), and the slow work runs outside the locks — so a concurrent `OpenPoolWithKey` may register a fresh pool/instance under the same key while the old one is still being stopped; the old snapshot is stopped exactly once.
- Re-opening the same key afterwards builds a fresh pool. Closing the `"__shared__"` pool (`OpenPool`) is allowed but drops the process-wide singleton; there is no `ClosePool()` wrapper. A TestContainer (`postgres:tc:`) acquired through `OpenPoolWithKey` is terminated by the resource-release phase in reverse acquisition order; a direct `Connect` caller owns termination because no pool registry entry tracks it.

### `Connect` (`pool.go`)
Low-level connection function. Detects three special URL prefixes:
- **`postgres:embedded:`** — starts an embedded Postgres instance. Query params: `?datapath=`, `?user=`, `?password=`, `?name=`. Reuses existing instances by checking PID file liveness + port. When reusing, `ensureDatabaseExists` creates the target database if absent (`embedded-postgres` v2 creates a non-default database only on a fresh data directory). See [Embedded Postgres layout](#embedded-postgres-layout-poolgo) for storage paths, binary leases, the server log link, the plpgsql probe, and locking.
- **`postgres:tc:`** — starts a TestContainer (default image: `postgres:17.5`). Optional image tag: `postgres:tc:16` → `postgres:16`.
- **Standard URL** — connects directly via `pgxpool.New`.
- **Key required** — `key` must be non-empty; `Connect` returns `non-empty key is required` for an empty key, matching `OpenPoolWithKey`/`ClosePoolWithKey`. The key ties embedded-instance tracking and registry-managed TestContainer release to the same close call.

### Embedded Postgres layout (`pool.go`)

`embedded-postgres/v2` downloads pinned archives into a shared cache and runs each server under an external supervisor. `Storage` separates cache, work, and data directories. Binaries never sit inside a directory that start or close removes. First use downloads both the supervisor release and the Postgres archives from GitHub releases.

| Path | Contents | Lifetime |
|---|---|---|
| `Storage.CacheDir` (default `os.UserCacheDir()/embedded-postgres/v2`) | Extracted Postgres `18.6.1` archives and the v2 supervisor binary | Shared across keys and processes. v2 checks archive SHA-256 and a `.complete` marker, and locks cache entries across processes. |
| `embeddedRuntimePath(key)` (`Storage.WorkDir`): `$TMPDIR/orcacommon-embedded-pg/<key>` | Parent for a unique `embedded-postgres-*` session child per start | v2 removes only the unique child on `Close` or failed start. `Connect` removes the parent only when empty, so concurrent sessions under one key stay intact. |
| `DataDir` (`?datapath=`) | Cluster data files and `embedded-postgres.log` (non-Windows symlink target) | v2 never upgrades a data directory automatically. `Connect` removes it on stop only when `Connect` created it. |

Provisioning, start, and lock rules:

1. **Binary download and leases** — The default `DownloadProvider` verifies and extracts archives into `Storage.CacheDir`. `Connect` leaves `Provider` and `CacheDir` unset and sets `Storage.WorkDir` and `Storage.DataDir`. Do not set `BinariesPath`: v2 maps it to `LocalProvider`, which never downloads archives. v2 rejects an invalid cache directory that exists without a valid `.complete` marker. Remove or repair that cache directory explicitly. The library holds cache and data-dir file leases until `server.Close()` returns.
2. **Server log and start lifetime** — On non-Windows platforms a `BeforeStart` hook creates `<DataDir>/embedded-postgres.log` and links `<WorkDir>/postgres.log` to it. The hook runs after `initdb` so the log file never triggers v2's nonempty-data-dir check. The supervisor writes live server output straight to that file. v2 `Logger` only receives a redacted tail at close, so `Connect` leaves `Logger` unset. `Connect` starts with `StartContext(context.WithoutCancel(ctx))` and `startTimeout` (2 minutes, which also covers first downloads). Caller context cancellation after readiness cannot stop the server. On start error `StartContext` closes the instance before it returns.
3. **Capability probe and locks** — `DO $$ BEGIN END $$` probes plpgsql on every embedded `Connect`, including reuse. On failure `Connect` closes the pool, stops the instance, and returns an error with `plpgsql` and the data path. `lockEmbeddedStart` serializes probe, start, and register per data path inside one process. v2 file locks cover the data directory and cache entries across processes. Lock order in `Connect` is data-path lock, then `embeddedPGLock`. `Connect` does not hold a process-wide binaries lock, so starts for distinct data paths run concurrently.

`stopWithForceKill` stops library-started instances (`server != nil`) through `server.Close()` first. `Close` closes the supervisor lease pipe so the supervisor runs `pg_ctl stop -m fast` within `stopTimeout` (15 seconds). `Close` then releases the data-dir lock and cache lease and removes the session child. The existing PID liveness poll, SIGKILL fallback, and directory cleanup still run as a safety net. Reused instances (`server == nil`) keep the PID-only SIGINT path with the same SIGKILL fallback.

An instance started by an older release can still run from `embeddedRuntimePath(key)/bin/postgres`. `noticeLegacyBinaries` logs at Info when the reuse path finds such a postmaster, because only a restart moves it to the v2 cache. Detection compares the process executable (`/proc/<pid>/exe`, or `ps -p <pid> -o comm=`) with the symlink-resolved runtime path. It stays silent when the key has no legacy directory or the path cannot be read.

### `Migrator` / `runMigrations` (`migrate.go`)
Atlas-based migration runner:
- **`Migrator`** — bundles `fs.FS` (migration files). Constructed via `NewMigrator(migrationFiles fs.FS)`.
- **Advisory lock** — `pg_try_advisory_lock(773492011)` with 500ms polling, 30s max wait.
- **`pgRevisions`** — custom `RevisionReadWriter` backed by `atlas_schema_revisions` table (auto-created).
- **`embedDir`** — loads `fs.FS` into an Atlas `MemDir`, detects duplicate version prefixes, and rejects empty repeatable descriptions.
- **`splitMigrationDir`** — when repeatables are present, validates the original `atlas.sum`, removes repeatables from the Atlas view, and returns the repeatable files for the post-Atlas runner. The no-repeatable path returns the original directory unchanged.
- **Repeatable migrations** — root-level `R__description.sql` files run after all pending versioned migrations. See [Repeatable Migrations](#repeatable-migrations-repeatablego) below.
- **Rebaseline** — when `DBConfig.RebaselineLastMigration` is non-empty, checks the lifecycle marker, falls through for fresh/empty history, or replaces a non-empty history with one baseline revision. Rebaseline sees only the filtered versioned view. See [Rebaseline Operation](#rebaseline-operation) below and the [operator guide](../docs/guide/0003-postgres-rebaseline.md).

### Repeatable Migrations (`repeatable.go`)

A repeatable migration is a root-level `R__description.sql` file. No consumer
configuration or new entry point is required; `NewMigrator` and `OpenPool`
remain unchanged. See the
[operator guide](../docs/guide/0004-postgres-repeatable-migrations.md) for setup,
ordering, verification, and recovery.

- **Discovery:** only exact `R__` prefix and `.sql` suffix names are repeatable. `R__.sql` is rejected. Case-sensitive.
- **Checksum:** lowercase SHA-256 of the file's own bytes. It is independent of Atlas per-file hashes, so a versioned-file change does not rerun an unchanged repeatable.
- **Ordering:** new or changed files run by description, then filename.
- **Tracking:** `orcacommon_repeatable_migrations` stores `(name, checksum, applied_at)`. The table is explicitly qualified with `MigrationSchema`, so it does not depend on session `search_path`; the runner restores the configured `search_path` before each repeatable and before the fresh-rebaseline marker lookup. It is created only when repeatable files exist.
- **Execution:** after every successful Atlas pass, including the no-pending path. Each file runs its statements and checksum upsert in one transaction. Stop at the first failure; earlier files remain committed and later files do not run. The next call retries the failed file.
- **Checksum coverage:** consumers must regenerate `atlas.sum` after adding or changing any repeatable file. The original directory is validated before filtering so a stale checksum is not hidden.
- **Rebaseline isolation:** repeatables never enter `atlas_schema_revisions` and are excluded from rebaseline's one-versioned-file precondition.
- **SQL constraint:** transaction-unsafe statements such as `CREATE INDEX CONCURRENTLY` are not supported in repeatable files.
- **Removal and rename:** removing a repeatable does not remove database objects or its tracking row. A rename creates a new identity and runs as a new file.

### Explicit Shutdown (`pool.go`)
The package does not install signal handlers or expose a blocking wait.
Consuming applications own process signals and shutdown ordering, then call
`ClosePoolWithKey(ctx, key)` for one registry key or `ClosePools(ctx)` for all
currently registered pool and embedded-instance keys. `ClosePools` is
idempotent and attempts every registered key.

Cleanup is best-effort: each key's pool close, resource release, and embedded
stop runs to completion, and failures are logged rather than aborting the
remaining keys. The returned error therefore reports usage errors (such as an
empty key); it does not aggregate the logged release/stop failures. `ctx` is
forwarded to acquired-resource release callbacks, while `pgxpool.Close` and the
embedded stop wait (`stopTimeout`) are not ctx-bounded.

Each close:
1. Closes the keyed `pgxpool` and releases registered external resources
   (Cloud SQL dialer, TestContainer) in reverse acquisition order.
2. Stops the matching embedded Postgres instance through `stopWithForceKill`:
   - Library-started instances (`server != nil`) close through `server.Close()` first. The supervisor lease closes and the supervisor runs `pg_ctl stop -m fast`.
   - Reused instances (`server == nil`) get SIGINT (Postgres **fast** shutdown, equivalent to `pg_ctl stop -m fast`) sent to the Postgres PID via `postmaster.pid`. Fast shutdown disconnects lingering backends, so a shared instance still referenced by another key's open pool does not wait out the timeout. SIGTERM/smart shutdown is not used because it blocks until every client disconnects.
   - Poll for exit up to `stopTimeout` (default 15s).
   - SIGKILL fallback if shutdown fails or hangs.
   - PID verification and stale `postmaster.pid` cleanup after exit.

   Multiple pool keys may share one embedded data directory/process (for example a service and its bundled dev server using different databases). `ClosePools` visits keys in an unspecified order, and `ClosePoolWithKey` stops the instance immediately after closing its own pool. The first key to stop the shared postmaster shuts it down for every key: fast shutdown disconnects sibling pools and aborts their active transactions. Later keys observe the removed PID file and no-op. Callers must stop and drain every pool user before calling either close function.
3. `stopWithForceKill` is also reused by `Connect()` replacement and error-cleanup paths.

Callers must stop HTTP servers, River/workers, and other pool users before
closing pools, and serialize Open/Close transitions per key — do not close a
key while its first `OpenPoolWithKey`/`Connect` is still in flight. The package
has no shutdown flag and does not coordinate creation that starts after
`ClosePools` snapshots the registry; application shutdown ordering is the
synchronization boundary.

## Configuration

The keys below are conventional consuming-service appconfig/env names. The
library does not read them; map them to `DBConfig` fields in the service's
configuration layer.

| Conventional key | Default | Description |
|---|---|---|
| `HOST` | `localhost` | PostgreSQL host |
| `PORT` | `5432` | PostgreSQL port |
| `USER` | — | PostgreSQL username |
| `PASSWORD` | — | PostgreSQL password |
| `NAME` | — | Database name |
| `CLOUD_SQL_INSTANCE` | — | Cloud SQL instance (`project:region:instance`) |
| `MIGRATION_SCHEMA` | set explicitly; commonly `public` | PostgreSQL search_path for migrations |
| `REBASELINE_LAST_MIGRATION` | — (empty) | Enables the guarded rebaseline; set to the last applied migration version. May remain set after completion. |
| `URL_TEMPLATE` | `postgres:tc://[username]:[password]@[host]:[port]/[database_name]` | Connection URL template |

### Rebaseline Operation

When `DBConfig.RebaselineLastMigration` is non-empty (services typically map
`DB_REBASELINE_LAST_MIGRATION` to it), `runMigrations` checks the migration
lifecycle before doing any work:

1. **Marker exists for the version** → validate the active revision and skip rebaseline; normal migrations continue.
2. **History absent or empty** → treat as fresh; run normal migrations, then record a fresh marker.
3. **History non-empty, no marker row, any revision older than the target or no marker table** → validate and perform the atomic rebaseline.
4. **History non-empty, no marker row, marker table exists, only the target or later revisions** → treat as a completed fresh bootstrap; record the missing marker.

The marker table `atlas_schema_revisions_rebaseline` stores `(version, backup_table, applied_at)`. An empty `backup_table` means a fresh bootstrap. The marker table is created before a fresh migration starts. The marker is written inside the history-swap transaction, or after a successful fresh migration. If a fresh marker insert fails after migration succeeds, the next start finds the marker table with no row and records the missing marker.

**Rebaseline preconditions** (all checked before any persistent change):
1. Migration directory checksum is valid (`atlas.sum` matches files).
2. Exactly one versioned `.sql` migration file exists in the directory. This applies only to the first rebaseline of a non-empty history.
3. The migration file version matches the configured `RebaselineLastMigration`.
4. The `atlas_schema_revisions` table exists and is non-empty.
5. The highest revision version matches the configured version. The supported format is numeric dot-separated versions: zero-padded timestamps and numeric semver-like values. Prerelease and build suffixes are not supported.
6. The highest revision is fully applied (`applied == total`) with no error.
7. The `atlas.sum` entry for the file exists and has a non-empty hash.

If any precondition fails, a clear error is returned before any history change. A non-empty history with no marker fails closed; a fresh or empty history intentionally falls through to normal migration.

**Atomic operation** (single PostgreSQL transaction):
1. Rename `atlas_schema_revisions` → `atlas_schema_revisions_backup_<timestamp>`.
2. Rename `atlas_schema_revisions_pkey` → `<backup_table>_pkey`.
3. Create a fresh `atlas_schema_revisions` table.
4. Write one baseline revision (`RevisionTypeBaseline`) for the migration file.
5. Write the rebaseline marker.

**Backup format:** `atlas_schema_revisions_backup_YYYYMMDDTHHMMSSnnnnnnnnnZ` (UTC nanosecond timestamp). The backup retains all old revision rows and the renamed primary-key index.

**Idempotency:** Repeated or concurrent enabled starts validate the marker and skip the swap. At most one backup is created for a given configured version. The flag may remain enabled while later migrations are added; the marker is inert after completion.

**Recovery:** Automatic only for a missing marker after a completed fresh bootstrap. A fresh multi-file bootstrap that fails a later migration is not automatically recovered; unset the flag, fix and retry the failed migration normally, then re-enable the flag. History restore is manual. The library does not restore, retain, or delete backups. Schema drift detection, backup restoration, and backup retention remain outside the library. Deleting or truncating the active history while a marker exists is an inconsistency error.

**Required privileges:** The database user must own the `atlas_schema_revisions` table or have `ALTER` privilege on it, plus `CREATE TABLE` in the target schema for both the history and marker tables. This is in addition to whatever privileges normal migrations require.

### Special URL prefixes
- `postgres:embedded:?datapath=/tmp/pgdata&user=dev&password=dev_only&name=mydb` (local dev only — never use weak credentials for real data)
- `postgres:tc:` (TestContainer, default `postgres:17.5`), `postgres:tc:16` (override to `postgres:16`)
