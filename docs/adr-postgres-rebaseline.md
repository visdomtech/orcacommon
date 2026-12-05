# ADR: PostgreSQL Rebaseline Operation

## Status
Accepted (amended 2026-12-05 for fresh-history, idempotency, and version-ordering behavior)

## Context
The `postgres` package manages Atlas-based database migrations using the `atlas_schema_revisions` history table. After migration files are consolidated (e.g., squashing multiple migrations into one), the history table contains stale entries that no longer match the migration directory. Without a rebaseline mechanism, operators must manually manipulate the history table — a fragile and error-prone process.

The original `Migrator.IsBaseline` mechanism (now removed) only handled the initial deployment baseline (first migration marked as already applied). It did not support replacing an existing history after consolidation.

## Decision
Add `DBConfig.RebaselineLastMigration` (env: `DB_REBASELINE_LAST_MIGRATION`) to enable a guarded, atomic rebaseline operation. When set, start by determining the lifecycle state:

| History state | Marker for version | Action |
|---|---|---|
| Absent | Absent | Treat as fresh; run normal migrations and record a fresh marker |
| Empty | Absent | Treat as fresh with a warning; run normal migrations and record a fresh marker |
| Non-empty with any revision older than the target | Absent | Validate and perform the atomic rebaseline |
| Non-empty with only the target or later revisions, no marker table | Absent | Validate and perform the atomic rebaseline |
| Non-empty with only the target or later revisions, marker table exists with no row | Absent | Treat as a completed fresh bootstrap; record the missing marker |
| Any | Present and active revision valid | Skip rebaseline; run normal migrations |
| Any | Present but active revision missing/incomplete | Fail closed |

### Marker table
`atlas_schema_revisions_rebaseline` records completed lifecycle operations:

```sql
CREATE TABLE IF NOT EXISTS atlas_schema_revisions_rebaseline (
    version       TEXT        NOT NULL PRIMARY KEY,
    backup_table  TEXT        NOT NULL DEFAULT '',
    applied_at    TIMESTAMPTZ NOT NULL DEFAULT now()
)
```

An empty `backup_table` means the version was bootstrapped on a fresh database. The marker table is created before a fresh migration starts. The marker row is written after normal migration succeeds. If the marker insert fails after migration succeeds, the next start finds the marker table with no row and records the missing marker. For a rebaseline, the marker is written in the same transaction as the history swap.

The marker makes the setting safe to leave enabled: a restart or a later migration set skips the rebaseline branch and executes normal migrations. A marker whose version is missing from the active history is an explicit inconsistency error.

### Rebaseline preconditions
For a non-empty history with no marker, all of the following are checked before any persistent change:

1. Migration directory checksum is valid (`atlas.sum` matches files).
2. Exactly one versioned migration file exists in the directory.
3. The migration file version matches the configured rebaseline version.
4. `atlas_schema_revisions` exists and is non-empty.
5. The highest revision version (version-aware comparison) matches the configured version.
6. The highest revision is fully applied (`applied == total`) with no error.
7. The `atlas.sum` entry for the file exists and has a non-empty hash.

The one-file rule applies only to the first rebaseline of a non-empty history. Fresh bootstraps and later migration sets may contain multiple files.

### Atomic operation
For a non-empty history, a single PostgreSQL transaction performs:

1. Rename `atlas_schema_revisions` to `atlas_schema_revisions_backup_<UTC timestamp>`.
2. Rename the primary-key index to `<backup_table>_pkey`.
3. Create a fresh `atlas_schema_revisions` table.
4. Write one baseline revision (`RevisionTypeBaseline`) with the file checksum.
5. Write the rebaseline marker.
6. Commit, or roll back on any failure.

Migration SQL is never executed during the rebaseline. Fresh/empty history follows the normal Atlas migration path instead.

### Version ordering
The highest revision is selected by reading revisions and comparing versions in Go. The supported format is numeric dot-separated versions: zero-padded timestamps (`20260101000000`) and numeric semver-like values (`1.8.9.11` vs `1.8.9.9`). Numeric components compare numerically. Prerelease and build suffixes, such as `1.8.9.11-alpha`, are not supported. Non-numeric components fall back to lexical comparison and are outside the contract.

The single `RebaselineLastMigration` field remains sufficient because this implementation requires the consolidated migration file version to equal the last applied history version. Unlike the Java implementation, there is no separate baseline-package version.

### Rejected Alternatives

1. **Copy rows into a backup with `CREATE TABLE AS`**: Adds data-copy I/O and does not preserve the complete table definition (indexes, constraints). `ALTER TABLE RENAME` preserves the old table directly with zero copy.
2. **Delete old revisions and insert the baseline in the same table**: Does not produce a separate backup table. Higher recovery risk.
3. **Use `Executor.Pending()` with `WithBaselineVersion` inside the transaction**: Atlas supports this, but it adds executor and dirty-check behavior to a metadata-only operation. Direct revision insertion is smaller and guarantees no migration SQL execution.
4. **No marker; infer completion from a single revision plus hash**: Cannot distinguish a completed baseline from an existing database that already had the target revision, and breaks once later migrations exist.
5. **Use a version-keyed backup table as the marker**: Fresh bootstraps create no backup, and it conflates recovery artifacts with lifecycle control state.
6. **Ignore mismatches and continue normal migration**: Hides unsafe rebaseline configurations. Enabled runs fail closed.
7. **Archived-migration catch-up for lagging databases**: Out of scope for this iteration; mixing SQL execution with the metadata reset would weaken the atomicity guarantee.

### Connection Pinning
The advisory lock and rebaseline transaction use a dedicated `*sql.Conn` pinned from the pool. This prevents the session-level advisory lock from drifting between pooled connections. The `pgRevisions` struct was generalized to an `execQuerier` interface (satisfied by `*sql.DB`, `*sql.Conn`, and `*sql.Tx`) to support transaction-bound revision writes.

## Consequences

### Positive
- Fresh environments can boot with the setting enabled; normal migration applies the bundled baseline.
- Retries and concurrent replicas create at most one backup.
- The setting can remain enabled across later migration sets.
- Atomic operation with PostgreSQL transactional DDL guarantees all-or-nothing.
- Old history preserved as a backup table for manual recovery.
- Migration SQL never executes during a rebaseline.
- All preconditions validated before any persistent change.

### Negative
- Adds one marker table in the migration schema.
- Recovery from backup is manual (no library-provided restore).
- The first rebaseline of a non-empty history still requires exactly one migration file.
- Schema drift detection tools (e.g., Atlas CLI) will report drift after rebaseline — this is expected.

### Risks
- Backup table accumulation across multiple baselines; operators manage retention.
- A marker is authoritative: deleting or truncating the active history without clearing the marker causes a fail-closed inconsistency error.
- Timestamp collision is theoretically possible but astronomically unlikely (nanosecond precision).

## Configuration

| Field | Env Tag | Default | Description |
|-------|---------|---------|-------------|
| `RebaselineLastMigration` | `REBASELINE_LAST_MIGRATION` | empty | Set to the last applied migration version to enable the guarded rebaseline. May remain set after completion; the marker makes later starts no-ops. |

With the `DB_` prefix: `DB_REBASELINE_LAST_MIGRATION=20260101000000`.

## Operational Notes
- The marker table is intentionally retained as an audit record. Do not delete it while the setting may still be enabled.
- Backup tables follow the pattern `atlas_schema_revisions_backup_YYYYMMDDTHHMMSSnnnnnnnnnZ`.
- The library does not restore, retain, or delete backups.
- Schema drift checks and backup retention remain outside the library.
- A fresh database with the setting enabled records a marker with an empty `backup_table`.
