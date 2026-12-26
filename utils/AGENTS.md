# Utility Functions

General-purpose helpers: struct↔map conversion (JSON-based and reflection-based), HTTP/network utilities, embedded Postgres process probes, and a split-level slog handler.

## Architecture

Pure utility functions with no internal orchestration or state management. Each file is independent — no cross-file coordination within the package. The embedded Postgres probes (`embedded_pg.go`) use POSIX signals and are excluded on Windows via build constraints; `embedded_pg_windows.go` provides no-op stubs.

## Components

### Struct↔Map Conversion (`convert.go`)

**JSON-based:**
- `StructToMap[T](*T)` — serializes a json-tagged struct pointer to `map[string]any` via `json.Marshal`/`Unmarshal`.
- `MapToStruct[T](map[string]any)` — deserializes a map back into a typed struct pointer.
- `PrettyJSON(v)` — indented JSON for debugging.

**Reflection-based (`StructToMapLC`):**
- Converts PascalCase field names to camelCase.
- Flattens embedded structs into the parent map.
- Respects `json.Marshaler` implementations (uses `MarshalJSON` instead of field reflection).
- Configurable via functional options:
  - `WithIDSuffix()` — `"UserID"` → `"userId"` instead of `"userID"`.
  - `WithOmitEmpty()` — skip empty strings, nil pointers, nil/empty slices.
  - `WithNilMapToEmpty()` — nil map → `{}` instead of `null`.
  - `WithNilSliceToEmpty()` — nil slice → `[]` instead of `null`.

### Network Helpers (`network.go`)
- `IsFromLocalhost(req)` — checks `RemoteAddr` against `127.0.0.1` / `::1`.
- `WriteJSONResponse(w, status, v)` — sets `Content-Type` and writes JSON.
- `RequestHost(req)` — returns `X-Forwarded-Host` or `req.Host`. Trusted verbatim: do not use it for security-sensitive redirect/reset links without an ingress that normalizes the header.
- `GetFreePort()` — allocates an unused TCP port on `127.0.0.1` (small race window in high-contention).

### HTTP, URL, and SSRF Safety (`http.go`)
- `ValidateBaseURL(raw)` — validates absolute http(s) URL with host, no userinfo/query/fragment; normalizes scheme and trailing path slashes. Returns unprefixed errors for callers to wrap.
- `ReadBounded(r, maxBytes)` — reads up to `maxBytes`, failing with `ErrResponseTooLarge` on overflow (never silently truncates).
- `DrainAndClose(r)` — bounded 4 KiB drain + close for HTTP keep-alive reuse.
- `IsPublicIP(addr)` — public unicast check blocking loopback, RFC1918, CGNAT, link-local/metadata, TEST-NETs, NAT64, discard, and documentation ranges.
- `PublicOnlyDialContext(ctx, network, addr)` and `NewPublicOnlyHTTPClient(timeout)` — SSRF-safe dialer/client (no proxy, no redirects, dials vetted resolved IPs).

### Client IP Resolution (`clientip.go`)
`NewClientIPResolver(cidrs)` + `ClientIP(req)` resolve caller IPs from a trusted-proxy CIDR list via right-to-left `X-Forwarded-For` walk with IPv4-mapped IPv6 unwrapping. Forwarding headers are ignored from untrusted peers. `X-Real-IP` is consulted only when `X-Forwarded-For` is absent, preventing fallback to spoofed `X-Real-IP` on malformed XFF chains.

### Embedded Postgres Probes (`embedded_pg.go`, `embedded_pg_windows.go`)
Unix-only (build constraint `!windows`). Windows has no-op stubs — all probes return zero values; `ReadPostmasterPort` additionally returns an error (`"not supported on windows"`).

- `IsDataPathInitialized(dataPath)` — checks for `PG_VERSION` file.
- `CheckPIDFile(dataPath)` — reads `postmaster.pid`, probes process liveness via `Signal(0)`.
- `IsPortListening(host, port, timeout)` — TCP dial check.
- `ReadPostmasterPort(dataPath)` — reads port from line 4 of `postmaster.pid`.
- `ReuseEmbeddedPG(dataPath)` — composite check: PID alive AND port listening → `(true, port)`.
- `IsEmbeddedPGRunning(dataPath)` — convenience wrapper around `ReuseEmbeddedPG`.
- `KillEmbeddedPG(pid)` — sends SIGKILL with waitpid fallback for zombie reaping; used as force-kill fallback when `pg_ctl stop` fails. Verifies process identity via `ps -p` before sending signal to guard against PID reuse. Polls up to 5s for process death.
- `IsProcessAlive(pid)` — `Signal(0)` liveness probe; handles Go 1.24+ `os.FindProcess` behavior.
- `ReapIfExited(pid)` — non-blocking `waitpid(WNOHANG)`: reaps `pid` if it is an exited child (zombie) of this process and reports whether it did. No-op on Windows. Use it instead of calling `syscall.Wait4` directly, which does not compile on Windows; all Unix-only process code lives in `embedded_pg.go` (`//go:build !windows`) with stubs in `embedded_pg_windows.go`.

### Split-Level slog Handler (`slog_handler.go`)
`SplitLevelHandler` routes log records to stdout (below `Error`) and stderr (`Error` and above). Implements `slog.Handler` interface. Composes two child handlers (`StdHandler`, `ErrHandler`).

> **Note:** `SplitLevelHandler` currently has no dedicated test coverage. Add tests when modifying.

## Configuration

N/A — pure utility functions, no configuration required.
