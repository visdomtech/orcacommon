# ADR: PostgreSQL Rebaseline Operation

**Status:** Accepted

**Date:** 2026-12-05

**Deciders:** Architecture team

## Context

The `postgres` package runs Atlas migrations against an `atlas_schema_revisions`
history table. After migration files are consolidated, the history table still
contains the old revision chain. The next normal migration cannot reconcile that
history with the new migration directory. Operators previously had to edit the
history table by hand, which is error-prone and easy to get wrong during a
rolling deployment.

The original `Migrator.IsBaseline` predicate only handled first-deployment
baselining: it marked the first migration as already applied. It did not replace
a non-empty history after consolidation.

The replacement must preserve these properties:

- Fresh and already-migrated databases can boot with the setting enabled.
- A non-empty history is replaced atomically, with the old history retained.
- Migration SQL never runs as part of the history replacement.
- Repeated and concurrent starts do not create extra backups.
- Ambiguous or inconsistent states fail closed instead of guessing.
- The setting can remain enabled after completion.
- Version selection follows the migration versions in use, not PostgreSQL text
  ordering.

The Java `DatabaseMigration` and `ApplyRebaseline` implementations are the
reference behavior. Java uses Flyway, applies archived migrations to catch up a
lagging database, and then archives `flyway_schema_history`. This Go package
uses Atlas, has no archived-migration location, and deliberately does not run
migration SQL during the history reset.

## Decision

Add `DBConfig.RebaselineLastMigration` and route it through
`OpenPool`/`OpenPoolWithKey` into `runMigrations`. The field is empty by
default. A non-empty value enables the guarded lifecycle.

The library does not read environment variables. A consuming service maps its
configuration key, conventionally `DB_REBASELINE_LAST_MIGRATION`, to this field
through its own appconfig layer.

### Lifecycle

When the field is set, `runMigrations` resolves the history and marker state
before applying migrations:

| History state | Marker for version | Action |
|---|---|---|
| Absent | Absent | Treat as fresh; run normal migrations and record a fresh marker |
| Empty | Absent | Treat as fresh with a warning; run normal migrations and record a fresh marker |
| Non-empty with any revision older than the target | Absent | Validate and perform the atomic rebaseline |
| Non-empty with only the target or later revisions, no marker table | Absent | Validate and perform the atomic rebaseline |
| Non-empty with only the target or later revisions, marker table exists with no row | Absent | Treat as a completed fresh bootstrap; record the missing marker |
| Any | Present and active revision valid | Skip rebaseline; run normal migrations |
| Any | Present but active revision missing or incomplete | Fail closed |

The configured version must exist in the migration directory before any
lifecycle branch runs. This keeps a missing baseline file from being bypassed by
the recovery path.

### Marker table

`atlas_schema_revisions_rebaseline` records completed lifecycle operations:

```sql
CREATE TABLE IF NOT EXISTS atlas_schema_revisions_rebaseline (
    version       TEXT        NOT NULL PRIMARY KEY,
    backup_table  TEXT        NOT NULL DEFAULT '',
    applied_at    TIMESTAMPTZ NOT NULL DEFAULT now()
)
```

An empty `backup_table` means the version was bootstrapped on a fresh database.
A non-empty value names the archived history table created by a rebaseline.

The marker table is created before a fresh migration starts. On the initial
fresh path, a fresh marker row is written only after normal migration succeeds.
If the marker insert fails after a completed fresh migration, the next start
finds the marker table with no row for the version and records the missing
marker; this recovery may run before any newly pending files are applied. For a
non-empty-history rebaseline, the marker is written in the same transaction as
the history swap.

A marker makes the setting safe to leave enabled: a restart or a later migration
set skips the rebaseline branch and continues normal migrations. A marker whose
version is missing from the active history is an explicit inconsistency error.

### Rebaseline preconditions

For a non-empty history with no marker, all of the following are checked before
any persistent change:

1. The migration directory checksum is valid (`atlas.sum` matches the files).
2. Exactly one versioned `.sql` migration file exists in the directory.
3. The migration file version matches the configured version.
4. `atlas_schema_revisions` exists and is non-empty.
5. The highest revision version, using the package's version-aware comparator,
   matches the configured version.
6. The highest revision is fully applied (`applied == total`) with no error.
7. The `atlas.sum` entry for the file exists and has a non-empty hash.

The one-file rule applies only to the first rebaseline of a non-empty history.
Fresh bootstraps and later migration sets may contain multiple files.

### Atomic operation

For a non-empty history, one PostgreSQL transaction performs:

1. Rename `atlas_schema_revisions` to
   `atlas_schema_revisions_backup_<UTC timestamp>`.
2. Rename the primary-key index to `<backup_table>_pkey`.
3. Create a fresh `atlas_schema_revisions` table.
4. Write one baseline revision (`RevisionTypeBaseline`) with the migration
   file checksum.
5. Write the rebaseline marker.
6. Commit, or roll back on any failure.

Migration SQL is never executed during the rebaseline. Fresh and empty history
use the normal Atlas migration path instead.

### Version ordering

The supported version format is numeric dot-separated components:
zero-padded timestamps (`20260101000000`) and numeric semver-like values
(`1.8.9.11` vs `1.8.9.9`). Components compare numerically. Prerelease and build
suffixes such as `1.8.9.11-alpha` are outside the contract. Non-numeric
components fall back to lexical comparison and are not supported.

The single `RebaselineLastMigration` field is sufficient because the
consolidated migration file version must equal the last applied history
version. Unlike the Java implementation, there is no separate baseline-package
version.

### Connection pinning and concurrency

The advisory lock and rebaseline transaction use a dedicated `*sql.Conn` pinned
from the pool. This keeps the session-level advisory lock from drifting between
pooled connections and serializes concurrent replicas. `runMigrations` sets
`search_path` on that connection, so the history, backup, and marker tables are
created in the configured migration schema.

The marker table and history checks use the migration schema in
`information_schema` queries; table and index operations use quoted identifiers
and the pinned connection's `search_path`.

### Recovery scope

Automatic recovery covers a completed fresh bootstrap whose marker insert
failed. It does not attempt to repair a history that is partial, errored, or
older than the target. Those states fail closed. Restoring an archived history
is an operator procedure; the library never restores, retains, or deletes
backups.

If a fresh multi-file bootstrap applies the baseline and a later migration
fails, the database is left with a marker table, no marker row, and a dirty
later revision. The current recovery predicate does not automatically clear that
state. The operator must unset the flag, fix and retry the failed migration
through normal Atlas execution, then re-enable the flag so the missing marker is
recorded. Automatic recovery for that case is a follow-up, not part of this
decision.

### Relationship to the Java implementation

| Area | Java `ApplyRebaseline` | Go `runMigrations` |
|---|---|---|
| Migration engine | Flyway | Atlas |
| Existing-history reset | Rename `flyway_schema_history` into `maintenance` | Rename `atlas_schema_revisions` to a backup table |
| Idempotency signal | `rebaseline_<version>` table in `maintenance` | `atlas_schema_revisions_rebaseline` marker table |
| Fresh database | Flyway `baselineOnMigrate` | Normal Atlas migration, then fresh marker |
| Lagging database catch-up | Applies `db/archived/<version>` migrations first | Not ported; every target database must already be at the target version |
| Configuration | Separate rebaseline and last-seen versions | One field; migration file version equals last applied version |

The Go implementation intentionally does not port archived-migration catch-up.
Mixing SQL execution with the metadata reset would weaken the atomicity and
"no migration SQL during rebaseline" guarantees.

## Alternatives Considered

### Keep the `IsBaseline` predicate

The old predicate handled only first-deployment baselining. It cannot replace a
non-empty history or record completion, so it would leave the original manual
history edit as the only option.

### Delete old revision rows and insert a baseline in place

This avoids a backup table but destroys the only recoverable copy of the old
history. Rejected.

### Copy rows into a backup with `CREATE TABLE AS`

A row copy adds I/O and does not preserve indexes and constraints.
`ALTER TABLE RENAME` preserves the old table directly with no copy. Rejected.

### Infer completion from one revision plus its hash

A single revision cannot distinguish a completed fresh bootstrap from an
existing database that already had the target revision. It also breaks once
later migrations exist. Rejected.

### Use a version-keyed backup table as the marker

Fresh bootstraps create no backup, and backup names conflate recovery artifacts
with lifecycle control state. Rejected.

### Run `Executor.Pending` with `WithBaselineVersion` inside the transaction

Atlas supports this, but it adds executor and dirty-check behavior to a
metadata-only operation. Direct revision insertion is smaller and guarantees
that no migration SQL runs. Rejected.

### Continue normal migration on a mismatch

This hides an unsafe configuration. Enabled runs fail closed instead. Rejected.

### Archived-migration catch-up for lagging databases

This is a Java parity gap, not part of the atomic history reset. It remains an
operational precondition and is tracked separately. Rejected for this iteration.

## Consequences

### Positive

- Fresh environments can boot with the setting enabled; normal migration applies
  all bundled migration files.
- Retries and concurrent replicas create at most one backup for a given version.
- The setting can remain enabled across later migration sets.
- PostgreSQL transactional DDL makes the history swap all-or-nothing.
- The old history is preserved in a backup table for manual recovery.
- Migration SQL never executes during a rebaseline.
- All non-empty-history preconditions are checked before any persistent change.

### Negative

- The migration schema gains one marker table.
- Restoring an archived history is manual; the library does not provide a
  restore command.
- The first rebaseline of a non-empty history still requires exactly one
  migration file.
- Schema drift tools such as Atlas CLI report drift after a rebaseline. This is
  expected because the baseline revision intentionally describes the
  consolidated schema rather than the old chain.

### Risks and operational limits

- Backup tables accumulate across repeated baselines. Operators manage
  retention.
- A marker is authoritative. Deleting or truncating the active history without
  clearing the marker causes a fail-closed inconsistency error.
- Timestamp collisions in backup names are theoretically possible but
  astronomically unlikely at nanosecond precision.
- There is no archived-migration catch-up. Every target database must already
  be at the configured last applied version.
- A failed later migration after a fresh baseline is not automatically
  recovered; see the recovery scope above.

## Compatibility

`NewMigrator` takes only the migration file source:

```go
NewMigrator(migrationFiles fs.FS)
```

The old two-argument form with an `IsBaseline` predicate is removed. Consumers
must use `DBConfig.RebaselineLastMigration` for rebaseline runs. This is a
breaking change for consumers that still call the old constructor.

## Implementation

- Configuration and plumbing: `postgres/dbconfig.go`, `postgres/pool.go`
- Lifecycle, marker, and atomic swap: `postgres/migrate.go`
- Real PostgreSQL coverage: `postgres/rebaseline_integration_test.go`
- Operator guide: [`docs/guide/postgres-rebaseline.md`](guide/postgres-rebaseline.md)
- Gap analysis and Java comparison:
  [`docs/postgres-rebaseline-gaps.md`](postgres-rebaseline-gaps.md)
- Agent-facing module notes: [`postgres/AGENTS.md`](../postgres/AGENTS.md)

## Configuration reference

| Field | Conventional service key | Default | Description |
|---|---|---|---|
| `RebaselineLastMigration` | `DB_REBASELINE_LAST_MIGRATION` | empty | Last applied migration version. A non-empty value enables the guarded rebaseline. The marker makes later starts no-ops. |

The library does not read this key directly. Map it in the consuming service's
appconfig layer, for example:

```go
dbCfg.RebaselineLastMigration = appCfg.DB.Rebaseline.LastMigration
```

Set `MigrationSchema` explicitly to the schema that holds the migration history
and marker tables, usually `public`.
