# PostgreSQL Rebaseline Operator Guide

This guide covers rollout and recovery for the guarded PostgreSQL rebaseline in
`postgres`. For the design rationale, see
[the rebaseline ADR](../adr-postgres-rebaseline.md). For the original gap
analysis and Java comparison, see
[the gap analysis](../postgres-rebaseline-gaps.md).

## What the feature does

When `DBConfig.RebaselineLastMigration` is non-empty, `OpenPool` /
`OpenPoolWithKey` runs a guarded migration lifecycle before applying Atlas
migrations:

- **Existing database, non-empty history:** validates the last applied revision
  and replaces the history with one baseline revision in a single PostgreSQL
  transaction. The old history is renamed to
  `atlas_schema_revisions_backup_<UTC timestamp>`.
- **Fresh or empty history:** applies the bundled migrations normally, then
  records a marker with an empty backup table. No history backup is created.
- **Already marked:** validates the marker and continues normal migrations.

The rebaseline never executes migration SQL. It only changes migration
metadata.

## What it does not do

- It does not apply archived migrations or catch up a lagging database. Every
  target database must already be at the configured last applied version.
- It does not restore backups. Choosing and running a restore is a manual DBA
  procedure.
- It does not delete old backup tables. Retention is an operator decision.
- It does not make a failed migration after a fresh baseline self-heal. See
  [Known limitations](#known-limitations).
- It does not read environment variables. The consuming service maps its config
  value to `DBConfig.RebaselineLastMigration`.

## Before you start

- [ ] Take a database snapshot or verified backup. The rebaseline is metadata
  only, but a restore still needs a known-good starting point.
- [ ] Confirm every target database is already at the intended last applied
  version. There is no catch-up path.
- [ ] Confirm the migration directory contains exactly one `.sql` file for an
  existing database rebaseline, and that its version equals the configured
  target.
- [ ] Regenerate `atlas.sum` after changing migration files. Do not hand-edit it.
- [ ] Confirm the version is numeric dot-separated. Timestamps and numeric
  semver-like values are supported; prerelease/build suffixes are not.
- [ ] Confirm the database user can rename `atlas_schema_revisions`, rename its
  primary-key index, and create tables in the migration schema.
- [ ] Plan a maintenance window for the first rebaseline. Other replicas wait on
  the advisory lock, but stopping writes avoids surprises during verification.

## Configuration

The library field is `DBConfig.RebaselineLastMigration`. A consuming service
usually exposes the key `DB_REBASELINE_LAST_MIGRATION` through its appconfig
layer and maps it to the field:

```go
dbCfg := postgres.DBConfig{
    // Host, port, user, password, name, and URL template as usual.
    MigrationSchema:         "public",
    RebaselineLastMigration: appCfg.DB.Rebaseline.LastMigration,
}

pool, err := postgres.OpenPool(ctx, dbCfg, postgres.NewMigrator(migrationFS))
if err != nil {
    return err
}
```

`MigrationSchema` must be the schema that already contains the migration
history, or the schema where a fresh database should create it. Set it
explicitly; do not rely on an empty value.

| Field | Conventional key | Meaning |
|---|---|---|
| `RebaselineLastMigration` | `DB_REBASELINE_LAST_MIGRATION` | Last applied migration version. Empty disables the feature. |
| `MigrationSchema` | `DB_MIGRATION_SCHEMA` | Schema for `atlas_schema_revisions`, the backup table, and the marker table. |

The conventional keys are not read by `orcacommon`. They are examples of how a
service maps its own configuration.

## 1. Choose the target version

The target is the version of the **last migration already applied** to the
database. It is not a new arbitrary version.

Use a read-only query against the migration schema. The following ordering uses
numeric components; replace `public` with your schema:

```sql
SELECT version, applied, total, error
FROM public.atlas_schema_revisions
ORDER BY string_to_array(version, '.')::bigint[] DESC
LIMIT 5;
```

The target row must have:

- `version` equal to the version you will put in the consolidated baseline file;
- `applied = total`;
- `error` empty.

If the history table is absent or empty, this is a fresh database. The target
version must still be present in the bundled migration files; the normal Atlas
path applies the files.

## 2. Prepare the migration directory

For an existing database:

1. Consolidate schema changes through the target version into one file named
   `<target>_baseline.sql`.
2. Remove the other versioned `.sql` files from the directory used for this
   rollout. The rebaseline preconditions require exactly one file.
3. Regenerate `atlas.sum` using the repository's Atlas tooling.
4. Verify the file version exactly matches the configured target.

For a fresh database, multiple migration files are allowed. The normal Atlas
path applies them in order.

The one-file rule applies only to the first rebaseline of a non-empty history.
After the marker exists, later migration sets can contain multiple files again.

## 3. Roll out an existing database

1. Set `DB_REBASELINE_LAST_MIGRATION` in the service configuration and deploy
   one instance.
2. Watch startup logs for one of:
   - `atlas migration: rebaseline complete`;
   - `atlas migration: rebaseline already applied; continuing normal migration`;
   - `atlas migration: rebaseline failed`.
3. Let the instance finish startup before starting the rest. Concurrent
   instances are serialized by the advisory lock, but sequential verification is
   easier.
4. Run the checks in [Verification](#verification).
5. Keep the flag set if you want the marker to make later starts no-ops. Unset it
   after the rollout if your deployment convention is one-shot configuration.
   Both are valid.

Do not run manual `ALTER TABLE` or history edits while the application is
starting.

## 4. Roll out a fresh database

1. Set `DB_REBASELINE_LAST_MIGRATION` to the target version that exists in the
   bundled migration directory.
2. Deploy normally. The service applies all bundled migrations through Atlas.
3. Verify that the marker row exists with an empty `backup_table`.
4. No backup table should exist.

## Verification

Use the migration schema in every query. The examples use `public`.

```sql
-- The marker should have one row for the target.
SELECT version, backup_table, applied_at
FROM public.atlas_schema_revisions_rebaseline;

-- The active history should contain the baseline revision after an existing-
-- database rebaseline. A fresh database contains the normal applied revision chain.
SELECT version, applied, total, error
FROM public.atlas_schema_revisions
ORDER BY string_to_array(version, '.')::bigint[] DESC;

-- Existing-database rebaseline: exactly one backup table for this rollout.
SELECT table_name
FROM information_schema.tables
WHERE table_schema = 'public'
  AND table_name LIKE 'atlas_schema_revisions_backup_%'
ORDER BY table_name;
```

Expected result:

| Case | Marker `backup_table` | Backup tables | Active history |
|---|---|---|---|
| Existing database rebaseline | Non-empty backup name | One new backup | One baseline revision |
| Fresh database | Empty string | None | Normal applied chain |

If the marker is missing after a fresh migration, restart once. The recovery
path should record it when the marker table exists and the history is a
completed fresh bootstrap.

## 5. Later releases

After the marker exists, the setting is inert:

- Keep `DB_REBASELINE_LAST_MIGRATION` set and add normal migration files; Atlas
  applies them.
- Or unset it; normal migration behavior remains.
- Keep the baseline migration file in the directory while the flag can still be
  set. The lifecycle validates that the configured version exists.
- Do not delete or truncate the marker table unless you are intentionally
  clearing the lifecycle state as part of a reviewed recovery procedure.

## Failure recovery

| Error or state | Meaning | Action |
|---|---|---|
| `configured version ... is not present in migration files` | The configured target has no corresponding baseline file. | Restore the baseline file; do not change the target to an arbitrary version. |
| `expected exactly 1 migration file` | A non-empty-history rebaseline was attempted with multiple files. | Keep only the consolidated baseline for the rebaseline rollout, or complete a fresh bootstrap if the history is empty. |
| `latest history version ... does not match` | The configured target is not the last applied revision. | Confirm the actual last applied version; catch up or choose the correct target. Do not force the reset. |
| `latest revision ... is partially applied` | The last revision is incomplete. | Repair the migration/history state first; the rebaseline will not guess. |
| `latest revision ... has error` | The last revision recorded an error. | Repair the failed migration first. |
| `validate migration dir` or checksum error | `atlas.sum` does not match the files. | Regenerate `atlas.sum` with the repository's Atlas tooling and retry. |
| `marker exists ... but active history has no matching revision` | The marker and active history disagree. | Stop and restore from a known-good state; this is a fail-closed inconsistency. |
| `marker version ... is partially applied` | The marked baseline is incomplete. | Restore/repair the active history; do not delete the marker as a shortcut. |
| `permission denied` on rename/create | The database user lacks DDL privileges. | Grant ownership or the required `ALTER`/`CREATE` privileges, then retry. |
| Fresh marker insert failed after migration | The migration succeeded but the marker write failed. | Restart. Recovery records the marker when the history is a completed fresh bootstrap. |
| A later migration failed after a fresh baseline | The baseline is applied, but a later revision is dirty. | Unset the rebaseline flag, fix and retry the failed migration normally, then re-enable the flag so the marker can be recorded. See [Known limitations](#known-limitations). |

## Rollback

The library does not provide a restore command. A rollback after a successful
rebaseline is a DBA procedure:

1. Stop all application instances.
2. Identify the backup table named in the marker's `backup_table`.
3. Rename the current active history and its primary-key index aside.
4. Rename the backup table and its renamed primary-key index back to the
   expected `atlas_schema_revisions` names.
5. Remove the marker row for the target, or clear the marker table if you are
   intentionally resetting the lifecycle.
6. Start one instance and verify the restored history before starting the rest.

Do not attempt a rollback while any instance is running. The exact SQL depends
on the schema and index names; have a DBA review it against the backup table's
actual definition.

## Permissions and safety

The rebaseline needs:

- `ALTER` on `atlas_schema_revisions` (table rename);
- `ALTER` on `atlas_schema_revisions_pkey` (index rename);
- `CREATE TABLE` in the migration schema;
- normal migration privileges.

Schema and table identifiers are quoted. The `MigrationSchema` value is used to
set `search_path` on the pinned connection; the marker, history, and backup
tables are created there.

## Observability

Startup logs to watch:

- `atlas migration: rebaseline complete` — existing history was replaced.
- `atlas migration: rebaseline already applied; continuing normal migration` —
  marker validated, no swap.
- `atlas migration: fresh baseline recorded` — fresh bootstrap completed.
- `atlas migration: fresh baseline marker recovered` — missing fresh marker was
  recorded from a completed bootstrap.
- `atlas migration: rebaseline failed` — the swap failed and was rolled back.

Useful operational metrics:

- count of `atlas_schema_revisions_backup_%` tables per schema;
- age of the newest backup table;
- marker rows by version and `applied_at`;
- startup failures containing `migrate: rebaseline`.

Backup tables accumulate across repeated baselines. Archive or drop them only
under an approved retention policy, and only after the corresponding marker and
active history have been verified.

## Known limitations

- **No lagging-database catch-up.** The Java implementation applies archived
  migrations before rebaselining. This Go implementation requires every target
  database to be at the target version before the rollout.
- **Manual restore.** Backups are renamed tables, not managed snapshots. The
  library does not restore or delete them.
- **Backup retention.** Operators own the lifecycle of backup tables.
- **Later migration failure after a fresh baseline.** The current recovery
  predicate handles a missing marker after a completed fresh bootstrap, not a
  dirty later revision. The operator procedure is to unset the flag, fix and
  retry the failed migration, then re-enable the flag. Automatic recovery for
  this case is a follow-up.
- **Numeric versions only.** Prerelease and build suffixes are outside the
  support contract.
- **Schema drift is expected.** Atlas CLI and similar tools may report drift
  after a rebaseline because the baseline revision represents the consolidated
  schema, not the old revision chain.

## References

- [ADR: PostgreSQL Rebaseline Operation](../adr-postgres-rebaseline.md)
- [Gap analysis and Java comparison](../postgres-rebaseline-gaps.md)
- [PostgreSQL module notes](../../postgres/AGENTS.md)
- Implementation: `postgres/migrate.go`, `postgres/dbconfig.go`,
  `postgres/pool.go`
