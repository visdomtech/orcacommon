# PostgreSQL Repeatable Migrations Guide

This guide covers the operator and consumer contract for repeatable SQL
migrations in `postgres`. For the design rationale, see the
[repeatable-migrations ADR](../adr-postgres-repeatable-migrations.md). For
schema-history rebaseline, see the
[rebaseline guide](0003-postgres-rebaseline.md).

## What the feature does

`postgres` now recognizes root-level `R__description.sql` files. A new or
changed repeatable file runs after all pending versioned migrations. An
unchanged repeatable file does not run.

The feature uses the existing `NewMigrator` and `OpenPool` workflow. Consumers
do not add a migration entry point, constructor, or configuration field.

## Naming and discovery

Only exact root-level names match:

```text
R__<description>.sql
```

Rules:

- The prefix is exactly `R__`, uppercase, and case-sensitive.
- The suffix is exactly `.sql`, case-sensitive.
- `description` must not be empty or whitespace.
- `R__.sql` fails startup with a clear name error.
- Versioned files such as `20260101000000_create_table.sql` keep their normal
  Atlas behavior.
- Subdirectories are not scanned.

Use `R__` only for repeatable SQL. Do not place versioned migration files in a
subdirectory unless your existing source loader already supports that layout.

## Consumer setup

The existing setup is sufficient. The only requirement is that the `fs.FS`
passed to `NewMigrator` has the same root that Atlas sees, and that root
contains a valid `atlas.sum`.

```go
//go:embed migrations/*.sql migrations/atlas.sum
var migrationFiles embed.FS

migrations, err := fs.Sub(migrationFiles, "migrations")
if err != nil {
    return err
}

migrator := postgres.NewMigrator(migrations)

pool, err := postgres.OpenPool(ctx, dbCfg, migrator)
if err != nil {
    return err
}
```

`DBConfig.MigrationSchema` must be set explicitly, as it is for any migration.
The repeatable tracking table is explicitly qualified with that schema, so it
remains correct even if a repeatable statement changes `search_path`:

```go
dbCfg := postgres.DBConfig{
    // Host, port, user, password, name, and URL template as usual.
    MigrationSchema: "public",
}

pool, err := postgres.OpenPool(ctx, dbCfg, postgres.NewMigrator(migrations))
```

## Add a repeatable migration

1. Add a file at the source root:

   ```text
   migrations/
   ├── 20260101000000_create_employee_table.sql
   ├── R__employee_directory.sql
   └── atlas.sum
   ```

2. Write transaction-safe SQL. A view is a typical use:

   ```sql
   CREATE OR REPLACE VIEW employee_directory AS
   SELECT id, name, department
   FROM employee;
   ```

   A dollar-quoted function is also supported:

   ```sql
   CREATE OR REPLACE FUNCTION employee_label(employee_id bigint)
   RETURNS text
   LANGUAGE sql
   AS $$
       SELECT name || ' (' || department || ')'
       FROM employee
       WHERE id = employee_id;
   $$;
   ```

3. Regenerate `atlas.sum` with the migration tooling used by the consumer.
   The checksum must cover versioned and repeatable files. A stale sum fails
   startup before any migration SQL runs.

4. Deploy normally. On startup, the repeatable file runs after the pending
   versioned migrations. It logs at Info level with the filename, description,
   and checksum.

## Ordering

New or changed files run in ascending description order. If two descriptions
match, the full filename breaks the tie.

Use numeric prefixes when order matters:

```text
R__01_create_schema_objects.sql
R__02_create_views.sql
R__03_refresh_functions.sql
```

The runner has no dependency graph. Order comes from the filename only. Split
dependent work into separate files only when the dependency is real and the
order is explicit.

## Checksums and reruns

The stored checksum is a lowercase SHA-256 of the repeatable file's own bytes.
It does not use Atlas per-file hashes. As a result, a versioned-file change does
not rerun an unchanged repeatable file.

Triggers:

| Change | Result |
|---|---|
| New file name | Runs once. |
| Same name, changed bytes | Runs again and updates the checksum. |
| Same name, same bytes | Skips. |
| Rename | New identity and runs again. The old tracking row remains. |
| Remove file | No database change and no tracking-row deletion. |

A comment-only edit changes the bytes and causes a rerun. Use this only when a
rerun is safe.

## Transactions and safe SQL

Each repeatable file runs in its own transaction. All statements and the
checksum update commit together.

Supported:

- `CREATE OR REPLACE VIEW`
- `CREATE OR REPLACE FUNCTION`
- `CREATE TABLE IF NOT EXISTS`
- `INSERT ... ON CONFLICT`
- Normal DDL and DML that can run inside a transaction

Unsupported:

- `CREATE INDEX CONCURRENTLY`
- `VACUUM`
- `CREATE DATABASE`
- Explicit transaction control such as `BEGIN` or `COMMIT`
- Any statement that PostgreSQL refuses inside a transaction block

Make the SQL safe to run again. A changed file will run again, and a forced
rerun can happen after an operator removes its tracking row.

## Failure and retry behavior

The runner stops at the first failure.

- The failed file's SQL and checksum update roll back.
- Earlier files in the same pass stay committed.
- Later files stay pending.
- The pool open call returns an error, so the service does not start.
- The next startup skips earlier successes and retries the failed file.

The advisory lock is held during checksum lookup and execution. Concurrent
replicas serialize instead of running the same file twice.

## Tracking table

When repeatables exist, the runner creates this table in the migration schema:

```sql
CREATE TABLE IF NOT EXISTS orcacommon_repeatable_migrations (
    name       TEXT        NOT NULL PRIMARY KEY,
    checksum   TEXT        NOT NULL,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
)
```

Inspect it with the schema prefix:

```sql
SELECT name, checksum, applied_at
FROM public.orcacommon_repeatable_migrations
ORDER BY name;
```

If `MigrationSchema` is `custom_schema`, use
`custom_schema.orcacommon_repeatable_migrations`.

The runner restores `search_path` to `MigrationSchema` before each repeatable
and qualifies the tracking table, so a repeatable can change `search_path` for
its own statements without affecting the next file or the checksum row. It
restores `search_path` again before the fresh-rebaseline marker lookup, which
runs after repeatables and must read `atlas_schema_revisions` in the configured
schema.

Repeatables never enter `atlas_schema_revisions`. An `R__` filename there is a
defect, not normal state.

## Rebaseline interaction

Rebaseline sees only versioned files. The one-file precondition applies to
versioned migrations only.

- A fresh rebaseline applies the bundled versioned files, then repeatables,
  then records the fresh marker.
- An existing-history rebaseline swaps the history and records its marker,
  then runs repeatables that are new or changed.
- A repeatable failure prevents the fresh marker write. For an existing-history
  rebaseline, the marker already exists and the next startup retries the failed
  repeatable.

Do not add repeatables to the one-file baseline count. Do not expect a
rebaseline to rerun an unchanged repeatable. Change the file or remove its
tracking row when a deliberate rerun is required.

## Verify the result

Use the migration schema in every query. The examples use `public`.

```sql
-- Tracking rows for repeatable files.
SELECT name, checksum, applied_at
FROM public.orcacommon_repeatable_migrations
ORDER BY name;

-- Repeatables must not appear in Atlas history.
SELECT version, description
FROM public.atlas_schema_revisions
WHERE version LIKE 'R__%';
```

The second query must return no rows. The first query should contain one row
for each repeatable filename.

If the schema object exists but the row is missing, the file did not run or its
transaction rolled back. Check startup logs for `migrate: repeatable failed`.

## Troubleshooting

| Error or state | Meaning | Action |
|---|---|---|
| `validate source migration dir: checksum mismatch` | `atlas.sum` does not cover the current files. | Regenerate `atlas.sum` with the consumer's Atlas tooling. |
| `repeatable migration description is empty` | A file is named `R__.sql` or has a whitespace-only description. | Rename the file. |
| `duplicate migration version` | Two versioned files share a prefix. This is not a repeatable error. | Rename one versioned file. |
| `relation ... already exists` | Changed SQL is not safe to rerun. | Use `CREATE OR REPLACE`, `IF NOT EXISTS`, or an explicit migration strategy. |
| `CREATE INDEX CONCURRENTLY cannot run inside a transaction block` | The repeatable file contains transaction-unsafe SQL. | Move it to a versioned migration or remove `CONCURRENTLY`. |
| `permission denied` | The database user lacks DDL privileges in the migration schema. | Grant schema ownership or the required DDL privileges. |
| Tracking row remains after file removal | Removal does not delete metadata. | Leave it, or remove the row only under a reviewed cleanup procedure. |
| An unchanged file does not rerun | The checksum matches. | Change the file bytes and regenerate `atlas.sum`, or remove the tracking row deliberately. |

## Limitations

- No Flyway callbacks, placeholders, undo migrations, or dependency graph.
- No transaction-unsafe SQL.
- No automatic cleanup for removed or renamed files.
- No automatic retry backoff. A failed startup retries on the next startup.
- One tracking table per migration schema, not per service or database role.
- A changed repeatable is assumed safe to run again. The runner cannot prove
  idempotency.

## Observability

Startup logs:

- `migrate: repeatable applied` — Info, with name, description, checksum.
- `migrate: repeatable unchanged` — Debug, with name and description.
- `migrate: no repeatable changes` — Debug, with the checked count.
- `migrate: repeatable failed` — Error, with name, description, and error.

Useful checks:

- tracking row count by schema;
- oldest and newest `applied_at`;
- startup errors containing `migrate: repeatable`;
- unexpected `R__` rows in `atlas_schema_revisions`.

## References

- [ADR: PostgreSQL Repeatable Migrations](../adr-postgres-repeatable-migrations.md)
- [PostgreSQL module notes](../../postgres/AGENTS.md)
- [Rebaseline operator guide](0003-postgres-rebaseline.md)
- Implementation: `postgres/repeatable.go`, `postgres/migrate.go`
- Tests: `postgres/repeatable_test.go`; real-PostgreSQL integration coverage is
  in `postgres/repeatable_integration_test.go` under the `integration` build tag.
