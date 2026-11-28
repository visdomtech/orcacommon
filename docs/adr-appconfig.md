# ADR: Application Configuration Package

**Status:** Accepted
**Date:** 2026-11-28
**Deciders:** Architecture team

## Context

Visdom/Orca Go services have no shared application configuration package. Each
service assembles JSON files, environment lookups, and Secret Manager calls on
its own. The Java `dfconfig` library provides the reference behavior: it loads
`app.default.json`, applies an optional `app.<environment>.json` overlay,
substitutes `${name}` parameters, supports dot-path scalar and list lookups,
and resolves environment and GCP Secret Manager references lazily at lookup
time.

The Go library should preserve the useful behavior without copying
Java-specific API choices. It must also follow OrcaCommon rules: simple
idiomatic APIs, lean dependencies, no production test hooks, and no logging of
configuration values.

## Decision

Add an `appconfig` package with a small stateful API:

```go
type Options struct {
    Environment       string
    Substitutions     map[string]string
    GCPProjectID      string
    DisableGCPSecrets bool
}

func Load(fsys fs.FS, opts Options) (*Config, error)
func (c *Config) Lookup(ctx context.Context, path string) (string, error)
func (c *Config) LookupList(ctx context.Context, path string) ([]string, error)
func (c *Config) Close() error
```

Sentinel errors: `ErrNotFound`, `ErrNull`, `ErrType`, `ErrClosed`.

### Key Decisions

#### 1. `fs.FS` with a fixed `app.` prefix

**Decision:** `Load` accepts an `fs.FS` and always reads
`app.default.json` / `app.<environment>.json`.

**Rationale:** One API serves embedded files (`embed.FS` plus `fs.Sub`) and
operating-system files (`os.DirFS`). A configurable filename prefix was
rejected because no consumer needs it and it widens the contract.

**Trade-off:** Callers embedding files below a directory must call `fs.Sub`
first. This is a one-line adaptation and keeps the package free of path
configuration.

#### 2. Explicit environment

**Decision:** The environment is an `Options` field. Callers pass
`os.Getenv("ENV")` themselves.

**Rationale:** OrcaCommon's configuration convention keeps environment parsing
in consuming services. Reading process state inside `Load` hides a dependency
and complicates tests.

**Trade-off:** One extra line at each call site. The package documentation
shows the pattern.

#### 3. Fail-fast substitution before decoding

**Decision:** Apply `${name}` substitution to raw JSON text before decoding.
Missing or malformed references fail `Load` with the parameter name and file.

**Rationale:** Substitution before decoding allows values to supply numbers,
objects, and arrays, not only strings. Fail-fast prevents an unresolved
reference from silently becoming a literal in a running service. Java's
`StringSubstitutor` leaves unresolved references in place, which is a frequent
source of misconfiguration.

**Trade-off:** Callers must supply valid JSON text for the position where a
value is inserted. This is documented in `doc.go` and the ADR.

#### 4. Private immutable tree and sentinel errors

**Decision:** Decode into a private `map[string]any` with `json.Number`, merge
once, and never mutate it. Lookups return sentinel errors instead of nullable
strings.

**Rationale:** An immutable tree supports concurrent reads without defensive
copying or a lock on every traversal. Sentinel errors let callers distinguish
missing, null, and type mismatches with `errors.Is`; Java's nullable strings
and unchecked casts cannot.

**Trade-off:** `Lookup` never returns a nil string with a nil error. Callers
must handle the error explicitly. This is consistent with OrcaCommon style.

#### 5. Internal resolver dispatch, no public registry

**Decision:** Parse `PREFIX:reference` internally and dispatch `ENV`,
`GCPSECRET`, and `GCPSECRETJSON`. Unknown prefixes return the raw string.

**Rationale:** Three built-ins do not justify a resolver interface,
registration API, or Java-style class hierarchy. Keeping dispatch internal
avoids committing to an extension point before a consumer needs one.

**Trade-off:** Adding a fourth resolver later requires a package change rather
than consumer registration. That is acceptable while the set remains small and
stable.

#### 6. GCP Secret Manager: official SDK, lazy reuse, per-lookup fetch

**Decision:** Add `cloud.google.com/go/secretmanager` and reuse
`lazy.Lazy` from this module to create one client per `Config`. Retrieve the
secret on every lookup; cache only the client. Hold a lifecycle `RWMutex` during
lookups and `Close`.

**Rationale:** Per-call clients (Java behavior) add connection and credential
overhead to every resolution. Caching payloads would require rotation and
invalidation state. The lazy client plus per-lookup fetch gives rotation
visibility and bounded state. `lazy.Lazy` already provides deduplicated startup
and retry after failure, so a second initializer is unnecessary.

**Trade-off:** Every lookup pays a Secret Manager request. Configuration values
are typically read at startup or on low-frequency paths, so this cost is
acceptable. Callers that need payload caching should cache at their layer.

#### 7. Secret version normalization

**Decision:** Accept `latest` or a positive version number, plus the `v1`
form used in existing dfconfig files, and normalize `v1` to `1`.

**Rationale:** Secret Manager resource names use numeric versions. Existing
Java configuration commonly writes `v1`; rejecting it would break migration
for no benefit. Normalization keeps the stored reference readable while
producing a valid resource name.

**Trade-off:** A reference that literally names a non-numeric version cannot
exist in Secret Manager, so no real value is shadowed.

### Dependency Choice

`cloud.google.com/go/secretmanager v1.24.0` is the only new direct dependency.
It is the official generated client for Secret Manager and uses the same
credential chain (`GOOGLE_APPLICATION_CREDENTIALS` / ADC) as the existing
`cloudsqlconn` dependency. `go mod tidy` also raised several indirect modules
(`google.golang.org/api`, `google.golang.org/grpc`, `cloud.google.com/go/auth`,
`go.opentelemetry.io/otel`, and `golang.org/x/*`) to versions required by the
SDK's module graph. No new direct dependency beyond the official client was
added, and no alternative HTTP client was written.

### Behavior Differences from Java dfconfig

| Area | Java dfconfig | Go appconfig |
|------|---------------|--------------|
| Environment selection | `DFConfig.create()` reads `ENV` internally | Caller passes `Options.Environment`; docs show `os.Getenv("ENV")` |
| Lookup miss / null | Returns `null` | Returns `ErrNotFound` / `ErrNull` |
| Type mismatch | Unchecked casts; may throw `ClassCastException` | Returns `ErrType` without panicking |
| Substitution | `StringSubstitutor`; unresolved references remain in text | Fail-fast error naming parameter and file |
| Substitution scope | Applied to raw file text | Same, before decoding |
| Number representation | Jackson numeric types (`Integer`, `Long`, `Double`) | `json.Number`; literal preserved |
| List lookup | Casts to `List<String>` | Requires string elements; resolves each; returns a new slice |
| Unknown prefix | Raw value | Raw value (same) |
| GCP disabled | Raw value | Raw value; additionally guarantees no client is created |
| Secret client lifetime | New client per resolution, closed per call | One lazy client per `Config`, closed by `Close` |
| Secret payload caching | None | None (same); only the client is cached |
| Secret version syntax | Passed through as written (examples use `v1`) | Accepts `latest`, numeric, and `v1`; normalizes `v1` to `1` |
| Resource location | Classpath `/config/<prefix><name>.json` | `fs.FS` root, fixed `app.` prefix; `fs.Sub` for subdirectories |
| Logging | Logs active file and final merged config | No logging of configuration or resolved values |
| Cleanup | No public lifecycle | `Close` is explicit and idempotent |

### Rejected Alternatives

- **Cache resolved secret payloads:** rotation would need invalidation
  semantics and concurrent cache state. Rejected; the client cache covers the
  expensive part.
- **Read `ENV` inside `Load`:** hidden process state conflicts with OrcaCommon's
  configuration convention.
- **Substitute only decoded string values:** the approved gate requires
  substitution before JSON decoding, and raw substitution supports non-string
  positions.
- **Public resolver registry:** unnecessary for three built-ins and would
  freeze an extension contract before a real need exists.
- **New client per secret lookup:** avoidable connection and credential
  overhead; Java behavior is not worth preserving.
- **Split GCP into a separate public subpackage:** extra wiring and a public
  resolver contract outweigh the dependency savings at this size.
- **Custom REST client instead of the official SDK:** would duplicate auth,
  retry, and resource-name logic and violate dependency discipline.
- **Integration or example `_test.go` files:** repository rules permit only
  pure algorithmic tests; real-boundary behavior is verified with an external
  smoke harness instead.

## Consequences

### Positive

- One package replaces per-service JSON loading, merging, substitution, and
  resolver wiring.
- Immutable tree and explicit errors remove a class of nil and cast panics.
- Optional GCP integration adds no client startup for services that do not use
  secrets.
- Payloads are neither cached nor logged, reducing accidental disclosure.

### Negative

- Consumers must select the environment and call `Close`.
- Every GCP lookup performs a Secret Manager request; latency depends on the
  caller's context deadline.
- The `secretmanager` SDK raises several indirect dependency versions across
  the module, which increases the blast radius of the change even though only
  `appconfig` imports the new package.

## Verification

Iteration evidence lives in `docs/as-goals/appconfig/1/`:
`verification.md` records build, race, filesystem, disabled-GCP, and live GCP
runs; `review.md` records code and security review; `evidence-manifest.md`
maps each gate to artifacts.
