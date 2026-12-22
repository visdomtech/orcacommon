# ADR: Pluggable Lite SPA Version Manager

**Status:** Accepted
**Date:** 2026-12-22
**Deciders:** Architecture team

## Context

`litespaserver.NewServer` always builds the package `Manager`. That manager selects a private static provider or a private DB-backed provider. The provider interface and the `dao` store are private. An application cannot use its own version source or store without forking the package.

The server needs four version operations. `Version` reads the current version for each request. `ForceRefresh` reloads the version from its source. `SetVersion` validates and persists a new version. `OnChange` notifies listeners after a change.

## Decision

Export a `VersionManager` interface with those four operations. Add a `Config.VersionManager` field. When the field is non-nil, `NewServer` uses that implementation and skips the built-in `Manager`. When the field is nil, `NewServer` builds the default `Manager` as before.

`Server.Manager()` returns `VersionManager`. `Manager` remains the default implementation.

```go
type VersionManager interface {
	Version(ctx context.Context) string
	ForceRefresh(ctx context.Context)
	SetVersion(ctx context.Context, candidate string) bool
	OnChange(fn func())
}
```

### Key Decisions

#### 1. Inject through `Config`, not through the `NewServer` signature

**Decision:** Add `Config.VersionManager` and keep `NewServer(ctx, pool, cfg)` unchanged.

**Rationale:** Existing consumers keep compiling. The default path stays unchanged when the field is nil. The package already uses `Config` for all optional behavior, such as `IndexTransform` and `PublicAuth`.

**Trade-off:** Callers can set both `VersionManager` and built-in version fields. The `VersionManager` field takes precedence.

#### 2. Replace the whole manager, not only the provider

**Decision:** Export the full manager contract.

**Rationale:** A custom manager can change validation, storage, or caching. A provider-only hook leaves `SetVersion` persistence tied to `dao`.

**Trade-off:** A custom implementation must supply all four methods, even when it changes only the version source.

#### 3. Keep `Manager` as the default implementation

**Decision:** `Manager` implements `VersionManager` and `NewManager` keeps its current behavior.

**Rationale:** The change is additive for existing users. The DB-backed and static behavior stays in one tested implementation.

## Alternatives Considered

### Pass the manager as a `NewServer` argument

**Pros:** The dependency is visible in the function signature.

**Cons:** Breaks every existing call site. Callers must build the default manager themselves, but embedded-content resolution is private.

**Rejected:** The break costs more than the visibility gain.

### Export only the private `versionProvider` interface

**Pros:** Smaller interface with two methods.

**Cons:** `SetVersion` still writes through `dao`. A custom provider cannot own persistence or validation.

**Rejected:** It does not meet the goal of custom version manager implementations.

### Use functional options such as `WithVersionManager`

**Pros:** Common Go pattern for optional dependencies.

**Cons:** Adds a second configuration style to a package that uses a `Config` struct.

**Rejected:** `Config.VersionManager` matches the existing API.

## Consequences

- Applications can back the served version with any store or policy.
- Existing `NewServer` callers and `Manager` method calls still compile.
- A custom manager must include `OnChange` so callers can wire `server.FlushCache` on version changes.
- The `litespa_settings` table is not required when a custom `VersionManager` is set.