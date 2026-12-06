# ADR: Application Configuration Package

**Status:** Accepted
**Date:** 2026-11-28
**Deciders:** Architecture team

## Context

Visdom/Orca Go services have no shared application configuration package. Each
service assembles JSON files, environment lookups, and Secret Manager calls on
its own. The Java `dfconfig` library provides the reference behavior. It loads
`app.default.json` and an optional `app.<environment>.json`. It substitutes
`${name}` parameters. It supports dot-path scalar and list lookups. It resolves
environment and GCP Secret Manager references at lookup time.

The Go library should preserve the useful behavior. It should not copy
Java-specific API choices. It must follow OrcaCommon rules. These rules cover
simple APIs, lean dependencies, no test hooks, and no logging of configuration
values.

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

type Reader struct { /* private state */ }
func NewReader(ctx context.Context, source *Config) *Reader
func (r *Reader) String(path string) string
func (r *Reader) Int(path string) int
func (r *Reader) Float32(path string) float32
func (r *Reader) Float64(path string) float64
func (r *Reader) Bool(path string) bool
func (r *Reader) Strings(path string) []string
func (r *Reader) Err() error
```

Sentinel errors: `ErrNotFound`, `ErrNull`, `ErrType`, `ErrClosed`.

### Key Decisions

#### 1. `fs.FS` with a fixed `app.` prefix

**Decision:** `Load` accepts an `fs.FS`. It always reads `app.default.json` and
`app.<environment>.json`.

**Rationale:** One API serves embedded files and operating-system files. Use
`embed.FS` with `fs.Sub` for embedded files. Use `os.DirFS` for disk files. A
configurable filename prefix had no consumer need.

**Trade-off:** Callers with embedded files below a directory must call `fs.Sub`.
This is a one-line adaptation.

#### 2. Explicit environment

**Decision:** The environment is an `Options` field. Callers pass
`os.Getenv("ENV")` themselves.

**Rationale:** OrcaCommon keeps environment parsing in consuming services.
Reading process state inside `Load` hides a dependency. It also complicates
tests.

**Trade-off:** Each call site needs one extra line. The package documentation
shows the pattern.

#### 3. Fail-fast substitution before decoding

**Decision:** Apply `${name}` substitution to raw JSON text before decoding.
Missing or malformed references fail `Load`. The error names the parameter and
file.

**Rationale:** Substitution before decoding lets values supply numbers,
objects, and arrays. Fail-fast prevents silent literal values in a running
service. Java `StringSubstitutor` leaves unresolved references in place. That
behavior causes frequent misconfiguration.

**Trade-off:** Callers must supply valid JSON text for each insertion point.
The package documentation states this rule.

**Escape:** `$${name}` produces a literal `${name}`. One leading dollar sign
is removed. An escaped reference does not need a parameter.

#### 4. Private immutable tree and sentinel errors

**Decision:** Decode into a private `map[string]any` with `json.Number`. Merge
once. Never mutate the tree. Lookups return sentinel errors.

**Rationale:** An immutable tree supports concurrent reads without defensive
copying. Sentinel errors let callers distinguish missing, null, and type
mismatches with `errors.Is`. Java nullable strings and unchecked casts cannot
do this.

**Trade-off:** `Lookup` never returns a nil string with a nil error. Callers
must handle the error.

#### 5. Internal resolver dispatch

**Decision:** Parse `PREFIX:reference` inside the package. Dispatch `ENV`,
`GCPSECRET`, and `GCPSECRETJSON`. Unknown prefixes return the raw string.

**Rationale:** Three built-ins do not justify a public registry or a class
hierarchy. An internal dispatch avoids an extension contract with no consumer
need.

**Trade-off:** A fourth resolver requires a package change. This is acceptable
while the set stays small.

**ENV fallback:** An ENV reference accepts a literal fallback in the form
`ENV:NAME=fallback`. The fallback applies only when the variable is unset. A
set variable wins, even when it is set to an empty value. The parse splits at
the first `=`, so the fallback can contain more `=` characters. Only ENV
references accept this form. A `=` in a GCP reference stays in the path and
fails validation.

**Rationale:** A variable is absent in some deployments, yet a fixed reference
must still fail when no value exists. A fallback lets the config file state a
safe default at the value site. The form adds no second optional marker and no
global mode switch. The set-empty rule keeps the `os.LookupEnv` distinction
between an unset variable and an empty value.

**Trade-off:** A fallback that looks real can hide a missing variable in
production. The package docs restrict fallbacks to non-sensitive settings.
The fallback is text. A caller that needs a typed default still validates the
result.

#### 6. GCP Secret Manager: official SDK, lazy reuse, per-lookup fetch

**Decision:** Add `cloud.google.com/go/secretmanager`. Reuse `lazy.Lazy` to
create one client per `Config`. Retrieve the secret on every lookup. Cache only
the client. Hold a lifecycle `RWMutex` during lookups and `Close`.

**Rationale:** Per-call clients add connection and credential overhead to every
resolution. Payload caching would need rotation and invalidation state. A lazy
client plus per-lookup fetch gives rotation visibility and bounded state.
`lazy.Lazy` already provides deduplicated startup and retry after failure.

**Trade-off:** Every lookup performs a Secret Manager request. Configuration
reads usually happen at startup or on low-frequency paths. Callers that need
payload caching should cache at their layer.

**Lifecycle:** Lookups hold a read lock while they resolve. Set a context
deadline. Close waits for active lookups. Do not call Close on a request path.
Close is idempotent. A failed close leaves the Config open for retry.

#### 7. Secret version normalization

**Decision:** Accept `latest` or a positive version number. Accept the `v1`
or `V1` form from existing dfconfig files. Normalize it to `1`.

**Rationale:** Secret Manager resource names use numeric versions. Existing
Java configuration commonly writes `v1`. Rejection would break migration for
no benefit. Normalization keeps the reference readable and produces a valid
resource name.

**Trade-off:** Secret Manager has no non-numeric version. Normalization cannot
shadow a real value.

#### 8. Shared typed startup reader

**Decision:** Add `Reader` with `String`, `Int`, `Float32`, `Float64`, `Bool`,
`Strings`, and `Err`. It stores the caller's context, the source `*Config`, and
the first error. After the first error, value methods return zero values without
another lookup or resolver call. `Int`, `Float32`, `Float64`, and `Bool` produce
path-aware conversion errors. `Config.Lookup` adds the configuration path to
resolver errors exactly once.

**Rationale:** Consumers repeat the same flat field mapping, parse conversions,
and first-error plumbing. A shared reader removes that duplication while
keeping an explicit struct literal as the consumer schema. It also centralizes
path context in `Config.Lookup` instead of relying on each consumer's
`strings.Contains` check.

**Trade-off:** Consumers add one `NewReader` call and one final `Err` check.
The reader is startup-only and does not support concurrent method calls. It
does not own the `Config`; the caller keeps `Close`. `Float32` and `Float64`
accept the `strconv.ParseFloat` grammar, including `NaN`, `+Inf`, `-Inf`, and
hexadecimal floating-point values; consumers that require finite values
validate them after the read.

### Dependency Choice

`cloud.google.com/go/secretmanager v1.24.0` is the only new direct module
dependency. It is the official generated client for Secret Manager. It uses the
same credential chain as the existing `cloudsqlconn` dependency. The chain reads
`GOOGLE_APPLICATION_CREDENTIALS` or ADC. `go mod tidy` also added or raised
several indirect modules to versions required by the SDK module graph. These
modules include `google.golang.org/api`, `google.golang.org/grpc`,
`cloud.google.com/go/auth`, `go.opentelemetry.io/otel`, and `golang.org/x/*`.
The SDK requires `cloud.google.com/go/auth` at the pseudo-version
`v0.24.1-0.20261001053825-dbc26066f70a`; track its tagged release. `go mod tidy`
also promoted `github.com/jackc/puddle/v2` from indirect to direct because
`postgres/resources_test.go` imports it. That change is unrelated to appconfig.
No custom HTTP client was written.

### Behavior Differences from Java dfconfig

| Area | Java dfconfig | Go appconfig |
|------|---------------|--------------|
| Environment selection | `DFConfig.create()` reads `ENV` internally | Caller passes `Options.Environment`. The docs show `os.Getenv("ENV")`. |
| Lookup miss or null | Returns `null` | Returns `ErrNotFound` or `ErrNull` |
| Type mismatch | Unchecked casts may throw `ClassCastException` | Returns `ErrType` without a panic |
| Substitution | `StringSubstitutor` leaves unresolved references in text | Fail-fast error names the parameter and file |
| Substitution scope | Raw file text | Raw file text before decoding |
| Number representation | Jackson numeric types | `json.Number` keeps the literal |
| List lookup | Casts to `List<String>` | Requires string elements, resolves each, returns a new slice |
| Unknown prefix | Raw value | Raw value |
| ENV fallback | None | `ENV:NAME=fallback` returns the fallback only when the variable is unset. A set empty value wins. |
| GCP disabled | Raw value | Raw value, and no client is created |
| Secret client lifetime | New client per resolution, closed per call | One lazy client per `Config`, closed by `Close` |
| Secret payload caching | None | None, only the client is cached |
| Secret version syntax | Passed through as written | Accepts `latest`, numeric, and `v1`/`V1`. Normalizes the letter form to 1. |
| Resource location | Classpath `/config/<prefix><name>.json` | `fs.FS` root, fixed `app.` prefix, `fs.Sub` for subdirectories |
| Logging | Logs the active file and final merged config | No logs of configuration or resolved values |
| Cleanup | No public lifecycle | `Close` is explicit and idempotent. A failed close can be retried. |

### Rejected Alternatives

- **Cache resolved secret payloads:** Rotation would need invalidation
  semantics. The client cache covers the expensive part.
- **Read `ENV` inside `Load`:** Hidden process state conflicts with the
  OrcaCommon configuration convention.
- **Substitute only decoded string values:** The frozen gate requires
  substitution before decoding.
- **Public resolver registry:** Unnecessary for three built-ins.
- **An `ENV?:NAME` optional marker:** A second syntax for the same axis.
  The `=fallback` suffix already marks an optional value.
- **A global default-to-empty option:** The same config file would mean
  different things per deployment. A blank credential would pass unnoticed.
- **New client per secret lookup:** Avoidable connection and credential
  overhead.
- **Split GCP into a separate public subpackage:** Extra wiring and a public
  resolver contract outweigh the dependency savings.
- **Custom REST client:** Duplicates auth, retry, and resource-name logic.
- **Integration or example `_test.go` files:** Repository rules permit only
  pure algorithmic tests. An external smoke harness verifies real boundaries.
- **Reflection or configuration tags for materialization:** A runtime schema
  hides field-to-path mapping and type changes from code review. The explicit
  consumer struct literal remains the schema.
- **A per-consumer `configReader`:** The two copies differ in path-wrapping
  heuristics and duplicate the same first-error behavior. A shared reader
  removes both without a new dependency.

## Consequences

### Positive

- One package replaces per-service loading, merging, substitution, and resolver
  wiring.
- The immutable tree and explicit errors remove nil and cast panics.
- Optional GCP integration creates no client for services without secrets.
- No payload cache and no payload logs reduce disclosure risk.

### Negative

- Consumers must select the environment and call `Close`.
- Every GCP lookup performs a Secret Manager request. Latency depends on the
  caller context deadline.
- The `secretmanager` SDK raises several indirect dependency versions. Only
  `appconfig` imports the new package.

## Verification

Run these commands from the repository root:

```sh
GOWORK=off go build ./...
GOWORK=off go vet ./...
GOWORK=off go test -race -count=1 ./...
GOWORK=off go mod tidy -diff
GOWORK=off go vet -tags=integration ./...
```

Manual smoke runs covered three areas: filesystem loads, disabled-GCP behavior,
and a live Secret Manager project. The live run used test secrets and did not
record payloads. Docker was not available for TestContainers integration tests.
