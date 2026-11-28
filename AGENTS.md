# OrcaCommon — Shared Go Library

Shared Go library for Visdom/Orca services. Provides reusable infrastructure: layered JSON application configuration with environment overrides and Secret Manager resolvers, PostgreSQL connection pooling and migrations (Atlas-based, with Cloud SQL and embedded Postgres support), CDN-hosted SPA serving with CSP nonce injection, transactional email via Mailgun, ephemeral token authentication for public API endpoints, and general-purpose utilities.

**Module**: `github.com/visdomtech/orcacommon`
**Go version**: 1.26.4

---

## Global System Architecture

```
orcacommon/
├── appconfig/          Layered JSON configuration, substitution, ENV and Secret Manager resolvers
├── email/              Mailgun transactional email sender
├── ephemeralauth/      Short-lived JWT gating for public API endpoints
├── lazy/              Generic thread-safe lazy initializer (singleflight + atomic.Pointer)
├── litespaserver/      CDN-hosted SPA server with CSP nonce injection
├── postgres/           PostgreSQL pool, migrations (Atlas), Cloud SQL, embedded PG
└── utils/              Struct↔map conversion, network helpers, embedded PG probes, slog handler
```

All packages are stateless libraries consumed by downstream services. The only process-level side effect is `postgres.init()`, which registers a SIGTERM/SIGINT handler for graceful pool and embedded-PG shutdown.

> **Internal dependencies:** `postgres/` imports `utils/` (for embedded-PG probes and `GetFreePort`). `litespaserver/` imports `ephemeralauth/` (when `PublicAuth` config is set). `appconfig/` imports `lazy/` for Secret Manager client initialization. All other packages are independent.

---

## Sub-Module Architecture & Directory Guides

### 1. [AppConfig Package](appconfig/doc.go)
* **Responsibility**: Loads `app.default.json` plus an optional `app.<environment>.json` overlay from an `fs.FS`, applies `${name}` substitution before decoding, merges recursively, and resolves dot-path scalar/list values. Resolvers: `ENV`, `GCPSECRET`, and `GCPSECRETJSON`; GCP Secret Manager is optional, lazily initialized, and closed by the caller.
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
* **Responsibility**: Connection pool management (`pgxpool`), Atlas-based migration runner with advisory locking and baseline support, Cloud SQL connector, embedded Postgres provisioning (`fergusstrange/embedded-postgres`), and TestContainer support.
* **Path**: `postgres/`

### 7. [Utility Functions](utils/AGENTS.md)
* **Responsibility**: Struct↔map conversion (JSON and reflection-based), network helpers (localhost detection, free port allocation, JSON response writer), embedded Postgres process probes (PID file, port liveness), and a split-level `slog.Handler`.
* **Path**: `utils/`

---

## Core Development & Operation Rules

### 1. Build and Test
* The entire module must compile cleanly (`go build ./...`) before committing.
* Run tests with the race detector: `go test -race ./...`.
* **Unit tests:** pure Go, no external deps — `go test -race ./...`
* **Integration tests:** `postgres/` uses `//go:build integration` tag — run with `go test -race -tags=integration ./postgres/...` (requires Docker for TestContainers). `ephemeralauth/` uses `//go:build integration` tag — run with `go test -race -tags=integration ./ephemeralauth/...` (requires network for live Cloudflare Turnstile API).
* **Platform-guarded tests:** `utils/embedded_pg_test.go` is excluded on Windows via `//go:build !windows`

**Testing discipline:**
* **Default to zero tests:** never create or update test files unless the user explicitly asks, or you are writing a pure non-I/O algorithmic function where edge cases must be proven.
* **Never change production code for tests:** never add hooks, wrappers, interfaces, dependency injection, or override points to support tests. Tests must use the existing design and public API.
* **Zero mocks:** never mock databases, network layers, or internal packages. Test pure logic directly or run against a real boundary (TestContainers, embedded Postgres, live Turnstile). If a real boundary does not exist, do not write the test.
* **Zero tautology tests:** never write tests that merely assert framework behavior, type interfaces, or basic getters/setters.

### 2. Dependency Discipline
* Keep the dependency tree lean. New external dependencies must be justified.
* Prefer `pgx/v5` over `lib/pq` for all PostgreSQL operations.
* The `email` package has zero external dependencies beyond the Go standard library.

### 3. Configuration Convention
* Struct tags follow the [caarlos0/env](https://github.com/caarlos0/env) convention (`env:"FIELD_NAME"`).
* Consuming services are responsible for parsing env vars; this library does not auto-read them.
* All config structs implement `slog.LogValuer` to redact secrets — currently `DBConfig` (password), `MailgunConfig` (password), and `ephemeralauth.Config` (signing key, Turnstile secret). Redact by replacing the value with `"[REDACTED]"`.

### 4. Graceful Shutdown
* `postgres.init()` registers a process-wide SIGTERM/SIGINT handler that closes all connection pools and stops embedded Postgres instances.
* Do not register additional signal handlers that conflict with this.

### 5. Logging Conventions
* Use `slog` with structured key-value pairs (never `fmt.Print` / `log.Print`).
* Log only lifecycle events (pool open/close, migration applied, signal received) at Info. Use Debug for diagnostics, Error for unrecoverable failures.
* Use `utils.SplitLevelHandler` as the root slog handler in consuming services — it routes Info/Debug/Warn to stdout and Error+ to stderr, enabling cloud log routers to separate streams.

### 6. Migration Safety
* Atlas migrations use a PostgreSQL advisory lock (`773492011`) to serialise across replicas.
* Migration files are embedded via `//go:embed` and loaded into an Atlas `MemDir`.
* Duplicate migration version prefixes are detected early with a clear error.
