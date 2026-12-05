# ADR: PostgreSQL Repeatable Migrations

**Status:** Accepted

**Date:** 2026-12-05

**Deciders:** Architecture team

**Operator guide:** [PostgreSQL Repeatable Migrations Guide](guide/postgres-repeatable-migrations.md)

## Context

The `postgres` package uses Atlas to apply versioned migrations from an
`fs.FS`. Atlas has no Flyway-style repeatable migration mode. A consumer that
needs a view, function, or other idempotent SQL object refreshed whenever its
definition changes cannot express that with a versioned migration without
creating a new version for every edit.

The goal is to support root-level `R__description.sql` files through the
existing `NewMigrator` / `OpenPool` workflow. Consumers must not need a new
constructor, configuration field, or migration entry point. Existing versioned
migration behavior, including rebaseline, must remain compatible.

## Decision

Add a private repeatable path inside `postgres`:

1. **Split the source directory before Atlas runs.** When repeatable files are
   present, validate the original directory with `migrate.Validate`, partition
   root-level `R__description.sql` files from versioned files, and build a
   versioned-only `migrate.MemDir` for Atlas and rebaseline. If no repeatable
   files exist, return the original directory unchanged.
2. **Hash repeatable content independently.** Store a lowercase SHA-256 of each
   file's own bytes. Do not use Atlas's per-file hashes as repeatable state.
3. **Track state in a schema-local table.** Create
   `orcacommon_repeatable_migrations`, explicitly qualified with
   `DBConfig.MigrationSchema`, only when repeatables are present. Store
   `(name, checksum, applied_at)` and load all rows with one query.
4. **Run after Atlas succeeds.** Execute new or changed files after every
   successful Atlas pass, including the no-pending path and after a rebaseline
   history swap. Run before a fresh rebaseline marker is recorded.
5. **Run one file per transaction.** Parse statements with
   `migrate.FileStmts` and the Atlas PostgreSQL driver. Execute each file's
   statements and its checksum upsert in one transaction, in description order.
6. **Keep Atlas history versioned-only.** Repeatable files never enter
   `atlas_schema_revisions` and are excluded from rebaseline's one-file
   precondition.

No public API, `DBConfig` field, or dependency changes are required.

## Naming and ordering

Only exact, case-sensitive root-level `R__description.sql` names are
repeatable. `R__.sql` and an empty or whitespace-only description are errors.
A versioned filename, a lowercase `r__` prefix, and a non-`.sql` suffix are not
repeatable.

Files run in ascending description order, then filename for duplicate
descriptions. Renaming a file creates a new identity. Removing a file does not
remove database objects or its tracking row.

## Checksum and execution semantics

The repeatable checksum covers only the file's bytes. An unrelated versioned
migration change therefore cannot cause an unchanged repeatable to rerun.

Each repeatable file is a single transaction:

- All statements and the tracking-row upsert commit together.
- A failure rolls back both SQL and the checksum update.
- Earlier files in the same pass remain committed.
- Later files do not run.
- The next call skips earlier successes and retries the failed file.

Statements that cannot run inside a transaction, such as
`CREATE INDEX CONCURRENTLY`, are unsupported in repeatable files.

## Tracking and schema selection

`orcacommon_repeatable_migrations` is explicitly qualified with
`DBConfig.MigrationSchema`. The tracking path therefore follows the configured
schema even when a repeatable statement changes the session `search_path`.
Before each repeatable runs, the runner restores `search_path` to
`DBConfig.MigrationSchema`, so one file's session state cannot affect the next.
It restores `search_path` again before the fresh-rebaseline marker lookup,
which runs after repeatables and must read `atlas_schema_revisions` in the
configured schema.

The table is created only when the source has repeatable files. A run without
repeatables adds no table, driver, query, or transaction.

## Rebaseline interaction

`runMigrations` passes the filtered versioned-only directory to every
rebaseline helper and to Atlas. Repeatables execute after the rebaseline
history replacement and after the versioned pass. A fresh rebaseline marker is
written only after repeatables succeed.

The original directory is validated before filtering. This prevents a stale
`atlas.sum` from being hidden by the smaller Atlas view. Consumers must include
repeatable files in their `atlas.sum`; any add or change requires the same
checksum regeneration as a versioned migration.

## Rejected alternatives

1. **Store repeatables in `atlas_schema_revisions`.** Synthetic versions alter
   Atlas ordering, pending calculations, and rebaseline assumptions.
2. **Pass `R__` files directly to Atlas.** Atlas treats them as version `R`,
   rejects duplicate repeatables, and cannot rerun changed complete files.
3. **Filter before original checksum validation.** This hides a missing or
   stale consumer `atlas.sum` and weakens migration integrity.
4. **Use Atlas per-file hashes as repeatable state.** A change to an earlier
   file can alter the hash view and rerun an unchanged repeatable.
5. **Cache repeatable state in process memory.** Pool keys do not safely
   identify a database and schema, and mutable `fs.FS` sources can change.
6. **Use `WHERE name = ANY($1)` for checksum lookup.** The single table read is
   simpler and avoids array driver support.

## Consequences

- Consumers get Flyway-style repeatable behavior without configuration.
- Existing versioned and rebaseline paths keep their current APIs and
  semantics.
- Repeatable SQL must be transaction-safe and idempotent in effect. Unchanged
  files do not rerun, but a manual rerun after a checksum reset can execute the
  file again.
- Tracking rows are not removed when a file is deleted or renamed; operators
  own cleanup.
- Rebaseline still requires exactly one versioned migration file for a
  non-empty history. Repeatables do not relax that constraint.
