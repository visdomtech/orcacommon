# PostgreSQL Rebaseline — Gap Analysis and Suggestions

- **Reviewed revision:** `ca1764c`
- **Scope:** Current Go implementation in `postgres/migrate.go` and `postgres/dbconfig.go`.
- **Reference implementation:** Java `DatabaseMigration.java` and `ApplyRebaseline.java` in `dfapps/backend/hcback/config-jdbi/`.
- **Status:** G1, G2, G3, G5, and G6 implemented; G4 deliberately out of scope.

> Historical gap analysis. The implemented lifecycle and operational
> procedures are documented in the
> [rebaseline ADR](adr-postgres-rebaseline.md) and the
> [operator guide](guide/postgres-rebaseline.md). Statements below that describe
> pre-implementation behavior are kept for context; G4 remains out of scope.

## Implementation update (2026-12-05)

The gaps below were implemented on top of `d7a1ed0`:

- **G1:** absent or empty `atlas_schema_revisions` is treated as fresh and falls through to normal migration; empty triggers a warning.
- **G2:** `atlas_schema_revisions_rebaseline` is an explicit marker table. A marker is written in the rebaseline transaction, or after a successful fresh bootstrap. The marker table is created before a fresh migration. If the marker insert fails after migration, the next start finds the marker table with no row and records the missing marker. Repeated and concurrent starts validate the marker and skip the swap.
- **G3:** the flag may remain enabled. Once a marker exists, later migration sets run normally. The first rebaseline of a non-empty history still requires exactly one migration file; fresh bootstraps may contain multiple files.
- **G5:** checksum lookup failures now fail the rebaseline; highest-revision selection uses a component-aware version comparator instead of PostgreSQL text ordering.
- **G6:** integration tests cover fresh, empty, fresh restart, fresh multi-file, repeated, concurrent, normal startup after rebaseline, marker survival with later migrations, marker inconsistency, fresh marker failure recovery, and a non-public schema. Pure unit tests cover version comparison and checksum lookup.
- **G4:** not implemented. Lagging-database catch-up remains an operational precondition.

## Assessment (pre-implementation)

At the reviewed revision, the Go implementation worked for one specific case:
an existing database whose latest history row was already at the configured
version, where the operator ran the rebaseline once and immediately removed
`RebaselineLastMigration`.

It was not yet a complete replacement for the Java lifecycle. The main gaps
were fresh-environment handling, idempotency, and the coupling between the
enable flag, the target version, and the single-file rule.

## Gap summary

| ID | Gap | Priority | Effort |
|---|---|---|---|
| G1 | Fresh or empty history is rejected instead of applying the bundled baseline | P0 — blocks fresh environments | Small |
| G2 | No durable “already rebaselined” check; retries and concurrent boots create extra backups | P0 — unsafe under normal rollout | Medium |
| G3 | One field is enable flag, expected history version, and file version; the one-file rule breaks if the flag stays set | P1 — operational coupling | Medium |
| G4 | No catch-up path for lagging databases | P1 — parity gap with Java | Large |
| G5 | Checksum error is ignored, and latest-version ordering is lexical | P2 — correctness hardening | Small |
| G6 | Test coverage misses fresh, idempotent, and post-rebaseline startup paths | P2 — regression risk | Medium |

## G1 — Fresh/empty history must fall through to normal migration

### Current behavior

- `runMigrations` sends every non-empty `RebaselineLastMigration` directly to `doRebaseline` (`postgres/migrate.go:84-87`).
- `doRebaseline` rejects a missing history table (`postgres/migrate.go:429-430`).
- `doRebaseline` rejects an existing but empty history table (`postgres/migrate.go:443-444`).
- `TestRebaseline_MissingHistory` currently asserts this failure.

A fresh database has no history to archive. The normal Atlas path already creates `atlas_schema_revisions` and applies the bundled baseline SQL. The rebaseline branch prevents that path from running.

### Suggested behavior

Classify history state after acquiring the advisory lock and before calling `doRebaseline`:

| State | Detection | Action |
|---|---|---|
| Absent | `information_schema.tables` has no `atlas_schema_revisions` in the configured schema | Skip rebaseline; continue normal migration |
| Empty | Table exists, `count(*) = 0` | Recommended: treat as fresh with a warning; alternatively fail closed by policy |
| Present | At least one row | Attempt rebaseline or idempotency check |

Pseudo-code:

```go
if rebaseline != "" {
    state, err := revisionHistoryState(ctx, conn, schema)
    if err != nil {
        return err
    }
    if state == historyAbsent || state == historyEmpty {
        slog.InfoContext(ctx, "atlas migration: skipping rebaseline for fresh history",
            "state", state, "version", rebaseline)
        // Fall through to the normal migration path.
    } else {
        return doRebaseline(ctx, conn, dir, rebaseline, schema)
    }
}
```

This mirrors Java, where `ApplyRebaseline` checks `!tableExist("flyway_schema_history")` and returns `NO_BASELINE`, after which Flyway migrates normally.

### Edge cases to decide

- **Absent table:** unambiguously fresh. Safe to apply the baseline SQL.
- **Empty table:** usually a database initialized but never migrated. Applying the baseline is normally safe. If the schema already contains objects, the migration will fail loudly rather than silently corrupt anything.
- **Absent history but non-empty schema:** cannot be distinguished from a fresh database without inspecting user tables. Document that this is treated as fresh and relies on the migration’s own safety.

### Acceptance

- A fresh database with `RebaselineLastMigration` set boots successfully and applies the bundled baseline SQL.
- No backup table is created.
- A subsequent normal startup with the flag removed does not re-execute the SQL.

## G2 — Add a durable idempotency marker

### Current behavior

- Backups are named `atlas_schema_revisions_backup_<UTC timestamp>` (`postgres/migrate.go:465-471`).
- `TestRebaseline_RepeatedRun` asserts that two valid runs create two distinct backup tables.
- `TestRebaseline_ConcurrentCalls` only requires one caller to succeed; the second may rebaseline again.

Consequences:

- A retry or a second pod can create a second backup.
- The advisory lock serializes the operations but does not make the second operation a no-op.
- The configuration cannot safely stay enabled across restarts.

### Suggested behavior

Before `doRebaseline`, determine whether the target baseline was already applied. Two options:

**Option A — minimal, no new table**

Treat the database as already baselined when all of the following hold:

- `atlas_schema_revisions` contains exactly one revision.
- Its version equals the configured target.
- `applied == total`, `error == ""`.
- Its `hash` equals the current bundled migration file’s `atlas.sum` hash.

Then skip `doRebaseline` and continue normal migration. If the hash differs, the migration file changed, so rebaseline is still required.

This handles:

- repeated runs after a successful rebaseline;
- a fresh database that already applied the file normally;
- concurrent pods, because the advisory lock serializes and the second caller sees the completed state.

It does not support a permanently enabled flag after additional migrations exist, because the history then has more than one row.

**Option B — explicit marker table (recommended if the flag may stay set)**

Create a small marker table in the migration schema:

```sql
CREATE TABLE IF NOT EXISTS atlas_schema_revisions_rebaseline (
    version       TEXT PRIMARY KEY,
    backup_table  TEXT NOT NULL,
    applied_at    TIMESTAMPTZ NOT NULL DEFAULT now()
)
```

Before rebaseline:

1. If a marker row exists for the target version, verify that the active history contains a revision for that version. If yes, skip and continue normal migration. If not, fail with an explicit “marker inconsistent with history” error.
2. If no marker exists, proceed with the normal state classification and rebaseline.
3. Write the marker row inside the same transaction as the history swap.

This provides an auditable record of which backup belongs to which baseline and makes a permanently enabled configuration safe for future migration sets.

**Option A vs B:**

| | Option A | Option B |
|---|---|---|
| New schema object | No | Yes |
| Handles repeated/concurrent boots | Yes | Yes |
| Handles permanently enabled flag with later migrations | No | Yes |
| Audit trail | No | Yes |
| Permissions | Existing only | Needs `CREATE TABLE` |

If the implementation remains intentionally one-shot, Option A plus documentation may be sufficient. If the goal is Java-like operation, Option B is the better fit.

### Fresh-database marker

If the flag is expected to remain enabled after a fresh bootstrap, the fresh path must also record that rebaseline is “handled”. Otherwise the next restart sees a non-empty history and attempts rebaseline again. With Option B, insert a marker row after the fresh migration succeeds (or explicitly document that the flag must be removed before restart).

### Acceptance

- A repeated valid run creates one backup, not two.
- Two concurrent callers create one backup.
- A marker, once written, is validated against the active history.
- A fresh bootstrap followed by a restart with the flag still set does not rebaseline.

## G3 — Separate configuration concerns, or document the one-shot contract

`RebaselineLastMigration` currently serves three purposes:

1. enable flag;
2. expected latest history version;
3. required version of the single migration file.

`doRebaseline` also requires exactly one migration file (`postgres/migrate.go:406-412`).

Failure scenarios:

- Flag left set after success: another backup is created.
- New migration files added while the flag is set: startup fails with “expected exactly 1 migration file”.
- Fresh environment followed by restart before the flag is removed: rebaseline is attempted against a newly created history.

### Suggestions

**If one-shot semantics are intentional:**

- Document the rollout order explicitly: rebaseline must run with exactly one migration file, then the flag must be removed before additional migrations are deployed or new environments are created.
- Emit a prominent warning after a successful rebaseline telling the operator to unset the flag.
- Keep the one-file rule; it is a useful guard against an ambiguous baseline.

**If the flag should stay enabled:**

- Add the marker from G2 so subsequent boots skip the rebaseline branch.
- Consider a second field:

```go
RebaselineVersion       string // baseline package identity, optional
RebaselineLastMigration string // expected last applied history version
```

Java needs two values because its baseline file is always `1.0.0.0__baseline_<package>.sql` while the last applied history version can be `1.8.9.11`. Go currently requires the file version to equal the last applied version, so one field is sufficient for the current design. A second field is only necessary if you want Java-style baseline package naming.

## G4 — Lagging-database catch-up is absent

Java runs Flyway against `db/archived/<rebaselineVersion>` before archiving `flyway_schema_history`. That lets it bring a database that missed earlier migrations up to the baseline state.

Go’s `doRebaseline` performs no migration work. It requires the database to already have the target as its latest, fully applied revision. If any environment is behind, startup fails permanently.

Options:

1. **Operational guarantee (smallest change):** require every target database to be at the consolidated version before enabling rebaseline. Add a preflight query/report that lists databases whose latest version does not match. Keep the strict failure.
2. **Archive catch-up (Java parity):** add a separate migration source for archived migrations and run it under the same advisory lock before the history swap. This needs:
   - an embedded `fs.FS` for archived migrations;
   - a defined rule for which archive applies to which target version;
   - validation that the archive reaches the target before archiving;
   - careful handling of the case where some migrations are already applied.
3. **Manual pre-migration:** operators run the archived migrations through the existing migration mechanism before enabling rebaseline. Document the procedure and keep the library metadata-only.

Do not bolt catch-up into `doRebaseline` without a separate design: it would mix SQL execution with the metadata reset and weaken the “migration SQL never executes during rebaseline” guarantee.

## G5 — Smaller correctness hardening

### Checksum error is ignored

`postgres/migrate.go:498-506` ignores the error from `dir.Checksum()` and writes an empty hash if the checksum map or file entry is unavailable. `migrate.Validate(dir)` already validates the directory, but the hash write should still fail rather than silently storing an empty value.

Suggested change:

```go
hf, err := dir.Checksum()
if err != nil {
    return fmt.Errorf("migrate: rebaseline: read migration checksum: %w", err)
}
fileHash := ""
for _, entry := range hf {
    if entry.N == files[0].Name() {
        fileHash = entry.H
        break
    }
}
if fileHash == "" {
    return fmt.Errorf("migrate: rebaseline: checksum entry missing for %q", files[0].Name())
}
```

### Lexical version ordering

`SELECT ... ORDER BY version DESC LIMIT 1` (`postgres/migrate.go:440-442`) uses text ordering. This is safe for zero-padded timestamp versions such as `20251201000000`, but wrong for numeric dot-separated values such as `1.8.9.9` vs `1.8.9.11`.

Options:

- enforce a numeric dot-separated version format for this package;
- query the revision whose version equals the target and separately reject any revision with a greater version using a version-aware comparison;
- store/read a sortable version representation.

### Backup naming collision

A UTC nanosecond timestamp is very unlikely to collide, but deterministic marker names (Option B) remove the need to reason about it.

### Backup restore and retention

Both implementations leave recovery manual. The Go library does not restore, retain, or delete backups. If operational policy requires a restore command or retention job, that is a separate feature.

## G6 — Missing tests

Add coverage for:

1. Fresh database with the flag set: baseline SQL executes, no backup.
2. Empty history table with the flag set: defined policy behavior.
3. Fresh bootstrap followed by a restart with the flag still set.
4. Repeated valid rebaseline with an idempotency check: one backup, second run is a no-op.
5. Two concurrent rebaseline callers: exactly one backup.
6. Normal startup after rebaseline with the flag removed: the baseline is accepted and SQL is not re-executed.
7. Fresh database with multiple migration files and the flag set: normal path applies all files.
8. Marker table exists but active history is missing or inconsistent: explicit error.
9. Checksum entry missing: rebaseline fails without writing a backup.
10. Semver-like version ordering, if that format is supported.

The existing tests cover the strict failure cases and the one-shot swap; they do not cover the lifecycle cases above.

## Suggested implementation sequence

### Phase 1 — Make fresh environments work

1. Add history-state detection in `runMigrations` before the rebaseline branch.
2. Fall through to normal migration for absent/empty history.
3. Add tests 1, 2, and 6.

### Phase 2 — Make retries and concurrency safe

1. Implement idempotency Option A or B.
2. Serialize the check under the existing advisory lock.
3. Add tests 4, 5, 8.
4. If the flag may stay enabled, add the fresh-path marker and test 3.

### Phase 3 — Decide parity scope

1. Decide whether lagging databases must be caught up.
2. If yes, design the archived-migration phase separately.
3. If no, document the preflight requirement and add an operational check.

### Phase 4 — Harden and document

1. Fix the checksum error handling.
2. Resolve version ordering.
3. Update the ADR with the new fresh/idempotency semantics.
4. Update `postgres/AGENTS.md` and the configuration contract.

## Properties to preserve

Any fix should keep the current safety properties:

- Single transaction for the history swap.
- Advisory lock on a pinned connection.
- All preconditions validated before persistent changes.
- Migration SQL never executes during a rebaseline.
- Old history preserved as a backup table.
- Fail closed on ambiguous or inconsistent states.
- No automatic backup deletion or restore.

## Open decisions

**Resolved by the implementation:** (1) the flag is a permanently safe setting once a marker exists; (2) empty history is fresh with a warning; (3) G4 remains excluded; (4) an explicit marker table is used; (5) the comparator supports zero-padded timestamps and numeric semver-like versions.

1. Is `RebaselineLastMigration` a one-shot rollout switch or a permanently enabled setting?
2. Is an empty history table fresh, or should it fail closed?
3. Is catch-up for lagging databases required, or can the rollout guarantee that every database is at the target version?
4. Is a version-keyed backup table sufficient as an idempotency marker, or is an explicit marker table with an audit record preferred?
5. **Resolved:** only numeric dot-separated versions are supported, including zero-padded timestamps and numeric semver-like values. Prerelease and build suffixes are outside the contract.

## Recommended minimum

If the immediate goal is to make the feature usable without a full Java-parity redesign:

1. Add the fresh/empty history fallback.
2. Add idempotency Option A (one complete revision with a matching hash).
3. Keep the one-shot contract and document the removal step prominently.
4. Add the lifecycle tests.
5. Leave lagging-database catch-up as an explicit operational precondition until a separate design is approved.

> **Superseded:** The implementation chose Option B (explicit marker table) and made the flag safe to leave enabled. G4 remains excluded by decision. See the ADR and `postgres/AGENTS.md` for the current contract.
