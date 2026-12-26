# OrcaCommon — Shared Go Library

Shared Go library for Visdom/Orca services. It provides layered JSON configuration, PostgreSQL connection pooling and migrations, CDN-hosted SPA serving, transactional email, ephemeral token authentication, and general utilities.

**Module**: `github.com/visdomtech/orcacommon`
**Go version**: 1.26.4

---

## Global System Architecture

```
orcacommon/
├── appconfig/          Layered JSON configuration, substitution, ENV/GCP resolution, environment normalization
├── authapi/            Canonical auth-go console wire DTOs and enums (shared by auth-go and SDKs)
├── authclient/         Typed HTTP client for auth-go /console/* and OAuth2 vault APIs (authapi wire DTOs)
├── authn/              JWT claim constants, claims type/context helpers, unverified decode, RFC 9728 helpers
├── configstoreclient/  Stdlib Go SDK for the config store HTTP API and SSE event stream
├── email/              Mailgun transactional email sender
├── ephemeralauth/      Short-lived JWT gating for public API endpoints
├── humax/              Shared Huma v2 config, error model, per-router API cache, op registration, 404/405
├── httpserver/         HTTP server (SSE shutdown channel), middleware, redacted debug logging, SSE, CORS
├── lazy/              Generic thread-safe lazy initializer (singleflight + atomic.Pointer)
├── litespaserver/      CDN-hosted SPA server with CSP nonce injection, CSP DB persistence, refresh handler
├── postgres/           PostgreSQL pool, migrations (Atlas), SQLSTATE/Querier helpers, RestoreDump, embedded PG
├── ratelimit/          Per-key token-bucket and sliding-window rate limiters (LRU + idle eviction)
├── slack/              Slack webhook validation/delivery with retries, chat.postMessage bot client, mrkdwn
└── utils/              Conversion, HTTP/URL/SSRF safety, client IP resolution, slog helpers, embedded PG probes
```

Most packages are stateless libraries for downstream services. `appconfig` owns a `Config` lifecycle and must be closed. `postgres` has no package-level shutdown side effect: applications own signal handling and drain ordering, then close pools explicitly with `postgres.ClosePools` or `postgres.ClosePoolWithKey`.

> **Internal dependencies:** `postgres/` imports `appconfig/` (`DBConfigFromReader`) and `utils/` (embedded-PG probes, `GetFreePort`). `email/` imports `appconfig/` (`MailgunConfigFromReader`). `configstoreclient/`, `authclient/`, and `litespaserver/` import `utils/` (`ValidateBaseURL`, `ReadBounded`, `DrainAndClose`). `authapi/` imports stdlib and `github.com/google/uuid`. `authclient/` imports `authapi/`, `utils/`, and `github.com/google/uuid`; `humax/` imports `github.com/danielgtaylor/huma/v2` and `github.com/gorilla/mux`; `authn/` imports stdlib only. `httpserver/` and `slack/` import `utils/` only (stdlib-first). `ratelimit/` imports `golang.org/x/time/rate` and stdlib. `litespaserver/refresh.go` adds no external deps. `litespaserver/` also imports `ephemeralauth/` when `PublicAuth` config is set. `appconfig/` imports `lazy/` for Secret Manager client startup. No cycles.

---

## Sub-Module Architecture & Directory Guides

### 1. [AppConfig Package](appconfig/doc.go)
* **Responsibility**: Loads base and environment JSON from an `fs.FS`, with `${name}` substitution before decoding and recursive merge. Resolves dot-path scalar and list values. Supports `ENV`, `GCPSECRET`, and `GCPSECRETJSON`. GCP Secret Manager is optional and lazy. The caller closes it.
* **Path**: `appconfig/`

### 2. [Email Package](email/AGENTS.md)
* **Responsibility**: Mailgun-backed transactional email sender. `Sender` interface for mock injection, `MailgunClient` with connection pooling, file attachments (≤ 10 MB), CC/BCC support.
* **Path**: `email/`

### 3. [Ephemeral Auth](ephemeralauth/AGENTS.md)
* **Responsibility**: Short-lived (≤180s) stateless JWT gating for public API endpoints. Guest session cookies, token issuance with bot verification (Turnstile), and stateless protection middleware — all gorilla/mux-compatible.
* **Path**: `ephemeralauth/`

### 4. [Lazy Initializer](lazy/)
* **Responsibility**: Generic thread-safe lazy initializer `Lazy[T any]`. Uses `atomic.Pointer` for lock-free reads after successful init and `singleflight.Group` to deduplicate concurrent initialization attempts. Failed inits retry automatically on next access.
* **Path**: `lazy/`

### 5. [Lite SPA Server](litespaserver/AGENTS.md)
* **Responsibility**: Serves a CDN-hosted single-page app — resolves the live frontend version (locked via env, DB-backed, or embedded FS), proxies `index.html` + an allow-list of static files from the CDN, and injects a per-request CSP nonce. Optional `PublicAuth` integration auto-wires guest session middleware.
* **Path**: `litespaserver/`

### 6. [PostgreSQL Utilities](postgres/AGENTS.md)
* **Responsibility**: Connection pool management (`pgxpool`), Atlas-based migration runner with advisory locking and baseline support, Cloud SQL connector, embedded Postgres provisioning (`fergusstrange/embedded-postgres/v2`), and TestContainer support.
* **Path**: `postgres/`

### 7. [Utility Functions](utils/AGENTS.md)
* **Responsibility**: Struct↔map conversion (JSON and reflection-based), network helpers (localhost detection, free port allocation, JSON response writer), embedded Postgres process probes (PID file, port liveness), and a split-level `slog.Handler`.
* **Path**: `utils/`

### 8. [Config Store Client](configstoreclient/doc.go)
* **Responsibility**: Stdlib-only typed HTTP and SSE client for the auth-go config store API (`/configstore/v1`). Moved from `auth-go/configstoreclient`, which keeps a deprecated alias shim for one release cycle.
* **Path**: `configstoreclient/`

### 9. [Auth Client](authclient/AGENTS.md)
* **Responsibility**: Typed HTTP client for auth-go `/console/*`, `/apikeys/all`, and OAuth2 vault endpoints with DTOs from `authapi/`, bounded reads, and typed `APIError`. Moved from `orcaagents/service/authclient`.
* **Path**: `authclient/`

### 9a. [Auth API DTOs](authapi/enums.go)
* **Responsibility**: Canonical auth-go console wire structs and enums (`UserAccount`, `Role`, request DTOs, invitations, MCP OAuth grants). `auth-go` `internal/model` aliases them so JSON tags and OpenAPI schema names stay identical, and SDK clients import them without depending on `auth-go`.
* **Path**: `authapi/`

### 10. [Authn](authn/doc.go)
* **Responsibility**: Canonical JWT claim/cookie/role constants, `Claims` type with `AudienceStrings`, context helpers, `ParseUnverifiedClaims` (signature verification belongs to the LB/gateway), and RFC 9728 bearer challenges.
* **Path**: `authn/`

### 11. [Huma Extensions](humax/humax.go)
* **Responsibility**: Shared Huma v2 config (`{"error":...}` `StatusError`, 422→400 collapse, 10 MiB multipart default), spec-path normalization with collision panic, per-router `RouterCache`, `RegisterOp` defaults, CORS-aware 404/405 handlers.
* **Path**: `humax/`

### 12. [HTTP Server](httpserver/doc.go)
* **Responsibility**: `http.Server` construction with `ReadHeaderTimeout` default and SSE-friendly shutdown channel (`WithShutdown`/`ShutdownFromContext`); middleware (`Recovery`, `StripTrailingSlash`, `BodyLimit`, `Logging`, `ErrorResponseLogger`, `CORS` — never `*` + credentials); redacted diagnostic logging (`DebugTransport`, `SanitizeHeaders`); `SSEWriter` with per-write deadlines. Stdlib only.
* **Path**: `httpserver/`

### 13. [Slack](slack/doc.go)
* **Responsibility**: Incoming webhook URL validation (`hooks.slack.com`/`hooks.slack-gov.com`, HTTPS only), `PostWebhook` retry policy with URL-secret-safe errors, bot `chat.postMessage` client (`UserIDFromMeta`, `HTTPStatusError` with decoded envelope on non-2xx), and `mrkdwn` escape/truncate/date-token helpers.
* **Path**: `slack/`

### 14. [Rate Limit](ratelimit/doc.go)
* **Responsibility**: Per-key token-bucket (`BucketLimiter`) and sliding-window (`WindowLimiter`) rate limiters with SHA-256 map keys, LRU/idle eviction, and dynamic limit updates.
* **Path**: `ratelimit/`

---

## Core Development & Operation Rules

### 1. Build and Test
* The entire module must compile cleanly (`go build ./...`) before committing.
* Run tests with the race detector: `go test -race ./...`.
* **Unit tests:** pure Go, no external deps — `go test -race ./...`
* **E2E tests:** `task e2e:postgres` runs the PostgreSQL suite against one shared TestContainer (requires Docker). `task e2e:turnstile` runs the live Cloudflare Turnstile checks (requires network). `task e2e` runs the HTTP + PostgreSQL flow; the live Turnstile task is separate because it depends on an external service.
* **Platform-guarded tests:** `utils/embedded_pg_test.go` is excluded on Windows via `//go:build !windows`

**Testing discipline:**
* **Default to zero tests:** never create or update test files unless the user explicitly asks, or you are writing a pure non-I/O algorithmic function where edge cases must be proven.
* **Never change production code for tests:** never add hooks, wrappers, interfaces, dependency injection, or override points to support tests. Tests must use the existing design and public API.
* **Zero mocks:** never mock databases, network layers, or internal packages. Test pure logic directly or run against a real boundary (TestContainers, embedded Postgres, live Turnstile). If a real boundary does not exist, do not write the test.
* **Zero tautology tests:** never write tests that merely assert framework behavior, type interfaces, or basic getters/setters.

### 2. Dependency Discipline
* Keep the dependency tree lean. New external dependencies must be justified.
* Prefer `pgx/v5` over `lib/pq` for all PostgreSQL operations.
* The `email` package uses only stdlib `net/http` plus `orcacommon/appconfig` for `MailgunConfigFromReader`.

### 3. Configuration Convention
* Consuming services populate configuration structs, typically from their `appconfig` tree.
* This library does not read environment variables or define config struct tags.
* All config structs implement `slog.LogValuer` to redact secrets — currently `DBConfig` (password), `MailgunConfig` (password), and `ephemeralauth.Config` (signing key, Turnstile secret). Redact by replacing the value with `"[REDACTED]"`.

### 4. Database Shutdown
* The `postgres` package installs no signal handler and exposes no blocking wait. Applications own SIGINT/SIGTERM handling and must stop HTTP servers, background workers, and other pool users first.
* Tear pools, acquired resources, and embedded Postgres instances down explicitly with `postgres.ClosePools(ctx)` (all keys) or `postgres.ClosePoolWithKey(ctx, key)` (one key). Both are idempotent; per-key cleanup is best-effort and its failures are logged.
* Serialize pool creation and shutdown per key. Do not close a key while its first `OpenPoolWithKey`/`Connect` is still in flight; application shutdown ordering is the synchronization boundary.

### 5. Logging Conventions
* Use `slog` with structured key-value pairs (never `fmt.Print` / `log.Print`).
* Log only lifecycle events (pool open/close, migration applied, signal received) at Info. Use Debug for diagnostics, Error for unrecoverable failures.
* Use `utils.SplitLevelHandler` as the root slog handler in consuming services — it routes Info/Debug/Warn to stdout and Error+ to stderr, enabling cloud log routers to separate streams. `utils.SetupDefaultJSONLogger(level)` installs the standard JSON `SplitLevelHandler` default logger and accepts `slog.Level` or `*slog.LevelVar`.

### 6. Migration Safety
* Atlas migrations use a PostgreSQL advisory lock (`773492011`) to serialise across replicas.
* Migration files are embedded via `//go:embed` and loaded into an Atlas `MemDir`.
* Duplicate migration version prefixes are detected early with a clear error.
