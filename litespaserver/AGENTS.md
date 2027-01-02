# Lite SPA Server

Serves a CDN-hosted single-page app: resolves the live frontend version, fetches `index.html` and an allow-list of static files from a CDN, applies an optional caller-supplied index transform, injects a per-request CSP nonce, and serves the result. Generic and reusable — no dependency on any specific application's configuration.

## Architecture

```
Request → Server.ServeRoot()
    │
    ├── JSON Accept header → 404
    │
    ├── Static file (path matches allow-list glob)
    │    ├── Embedded FS mode → serve from fs.FS
    │    └── CDN mode → staticRetriever.retrieve() (singleflight, bounded cache)
    │
    └── SPA route (no file extension)
         │    (has extension but not static → 404 with base headers)
         ├── Generate per-request CSP nonce (crypto/rand)
         ├── Embedded FS mode → read index.html from fs.FS
         ├── CDN mode
         │    ├── Check in-memory indexCache (version-keyed, capacity 10)
         │    └── fetcher.fetch() with singleflight collapse
         │         └── CDN response validated: 2xx + body contains CDN prefix
         └── render(): IndexTransform (optional) → nonce substitution on every placeholder
```

## Components

### `Server` (`serve.go`)
Entry point. Routes requests to static-file or SPA-index paths. Applies security headers (`Cache-Control: no-store`, `X-Frame-Options`, `Referrer-Policy`, `X-Content-Type-Options`, CSP). Owns the version-keyed `indexCache` (capacity 10, arbitrary eviction — not LRU) and `singleflight.Group` for CDN fetches. `render` applies `Config.IndexTransform` (when set) to every index.html response before nonce substitution, so `indexCache` only ever holds the raw CDN body and a per-request rewrite never invalidates it. The policy is snapshotted once per request (`cspSnapshot`) and threaded through both the header and the markup, so a concurrent `SetCSP` cannot desynchronise them. `X-Frame-Options: SAMEORIGIN` is emitted only when the policy carries no `frame-ancestors` (or carries no policy at all) — it is the legacy equivalent of that directive, and keeping it would break framing by an origin the policy allows.

Public methods: `ServeRoot(w, r)`, `RefreshVersion(ctx)`, `Manager() VersionManager`, `FlushCache()`. `FlushCache` fully clears the index cache. It is not registered automatically; consumers that want automatic invalidation after `SetVersion` must call `server.Manager().OnChange(server.FlushCache)` so the next request after a version change fetches from a cold cache.

### `VersionManager` interface (`version.go`)
Defines the version manager contract used by `Server`: `Version(ctx) string`, `ForceRefresh(ctx)`, `SetVersion(ctx, candidate) bool`, and `OnChange(fn func())`. Set `Config.VersionManager` to replace the default implementation.

### `Manager` (`version.go`)
Default `VersionManager` implementation. Owns frontend version resolution via a private `versionProvider` interface:
- **`staticProvider`** — fixed version from config (when `CDNVersion` is set or embedded mode).
- **`dbProvider`** — reads from `litespa_settings` table with a 5-minute TTL cache (singleflight-guarded). Falls back to cached value on DB error.

`SetVersion` validates the candidate against the CDN before persisting. `OnChange` listeners are fired after a successful version update (with panic recovery).

### `dao` (`dao.go`)
Reads/writes the `litespa_settings` key-value table. Required DDL:
```sql
CREATE TABLE "litespa_settings" (
  "id"         TEXT PRIMARY KEY,
  "value"      TEXT NOT NULL,
  "updated_on" TIMESTAMPTZ NOT NULL DEFAULT now()
);
```
The consuming service must create this table via their own migration.

### `fetcher` (`fetcher.go`)
Fetches `{cdn}/{version}/index.html` from the CDN. Validates: 2xx status AND response body contains the CDN prefix (guards against CDN error pages returning 200).

### `staticRetriever` (`static.go`)
Serves an allow-list of static files. Paths support exact matches, single-segment globs (`/assets/*`), and recursive globs (`/assets/**`) via `doublestar`. Bounded in-memory cache (capacity 16, arbitrary eviction when at capacity), singleflight-guarded CDN fetches.

### CSP (`csp.go`)
Builds the `Content-Security-Policy` header from `CSPConfig` allow-lists — one list per directive. A list the caller leaves empty falls back to a `'self'`-only value — `object-src` and `frame-src` to `'none'`, `media-src` to `'self'`, `img-src` to `'self' blob: data:` — so the module assumes no CDN, no identity provider, no wildcard and no inline-style allowance, because those are facts about an application, not about a SPA server. A consumer that loads scripts, styles, fonts or frames from elsewhere, or calls cross-origin APIs, must declare every such source. `BaseURIs`, `FormActions` and `FrameAncestors` are emitted only when set. Nonce generated from `crypto/rand` (alphanumeric, length 12).

`CSPConfig.NonceMode` selects where the per-request nonce is appended: `both` (zero value, `script-src` + `style-src`), `script`, `style`, or `none` (header still served, no nonce anywhere). Use `script` or `none` for a runtime CSS-in-JS app such as antd/cssinjs: a nonce makes `'unsafe-inline'` ineffective in the directive it lands in (CSP3), it can never authorise style attributes, and it does not cover CSSOM insertions. `Disable` omits the header entirely.

`CSPConfig.Normalize()` converts nil source slices to empty slices and turns the empty `NonceMode` into `both`; `CSPConfig.Validate()` rejects unknown nonce modes, empty sources, and directive/header-breaking characters, naming the directive in the error. The serve path does not ask callers to validate: `NewServer` and `SetCSP` run `sanitize()`, which drops every source value containing a semicolon, comma, whitespace or control separator (a value that would end its directive and start another) and logs each dropped value with its directive, so a malformed config narrows the policy instead of adding directives to the header. An unrecognised `NonceMode` is not rewritten: `usesNonce`/`nonceOnScripts`/`nonceOnStyles` all treat it as `both`, which is what `cspRule` and the substitution both apply. `LoadCSPConfig` does not validate stored rows. `LoadCSPConfig(ctx, pool, frontendName)` and `SaveCSPConfig(ctx, pool, frontendName, cfg)` persist `CSPConfig` JSON in `litespa_settings` under `frontend.csp_config` (or `frontend.csp_config.<frontendName>` for non-empty names).

CDN fetches (`fetcher.go`, `static.go`) default to a shared `http.Client` with a 10-second timeout when no client is injected, and cap response reads at 4 MiB via `utils.ReadBounded`.

> **SPA build contract:** When `NonceMode` covers scripts or styles, the frontend build must emit a `nonce="NONCE"` attribute on every inline `<script>`/`<style>` in the shell that the nonce is meant to authorise. The double-quoted form is load-bearing for anything that executes: a missing attribute, `nonce='NONCE'`, or `nonce=NONCE` leaves that element outside the policy and, because a matched nonce knocks `'unsafe-inline'` out of its directive, with no fallback. Substitution is decided per element by one left-to-right scan of the served markup: the placeholder becomes the live nonce only at an attribute position of a start tag whose directive carries it, and a placeholder anywhere the parser reads as text — a script literal, a style rule, a comment, a doctype, a processing instruction — is left exactly as the build wrote it. With `both` a `<script>`/`<style>` placeholder is substituted, with `script` the `<script>` one is substituted and the `<style>`/`<link>` one is removed, with `style` the reverse, and with `none` every placeholder is removed rather than substituted — a nonce the policy does not authorise would block the element *and* knock `'unsafe-inline'` out for it. A placeholder on an element no directive can authorise (anything but `<script>`, `<style>`, `<link>`) is removed as well, so a shell may keep both placeholders for every mode.

### Migrating from the previous fallbacks

Before the fallbacks became application-neutral, a zero-valued `CSPConfig` emitted the doublefin CDN and Google identity-provider hosts plus 13 shell style hashes. A consumer that relied on that must declare the sources itself before upgrading, because the empty list now means `'self'`:

| Directive | Declare |
|---|---|
| `script-src` | every script origin (CDN, third-party) |
| `style-src` | every style origin, plus `'unsafe-inline'` for a shell that injects `<style>`, with a `NonceMode` that keeps the nonce out of `style-src` |
| `font-src`, `manifest-src` | the CDN origin that serves them |
| `img-src`, `media-src` | any origin beyond `'self' blob: data:` |
| `connect-src` | every API, storage and identity-provider endpoint |
| `frame-src` | every embedded frame origin (`'none'` otherwise) |

Consumers on an older release cannot express these until they upgrade (the fields and `NonceMode` do not exist there), so the declaration has to ship in the same change as the dependency bump: `doublefin.ai` currently declares only `script-src`/`connect-src` and must add the style, font and manifest lists; `orcaagents` reads its policy from the stored `frontend.csp_config` row and must fill in every list its SPA uses.

## Configuration

```go
litespaserver.Config{
    CDNPrefix:      "https://hc-cdn.example.com",  // CDN base URL
    CDNVersion:     "v1.2.3",                       // locks version, bypasses DB
    StaticPaths:     []string{"/unsubscribed.html", "/assets/**"},
    DefaultVersion:  "v1.0.0",                       // seeded into DB if absent
    CSP:             litespaserver.CSPConfig{...},   // optional CSP overrides
    EmbeddedContent: embeddedFS,                     // fs.FS for local dev (bypasses CDN + DB)
    IndexTransform:  transformIndex,                 // optional per-request HTML rewrite; output must be trusted
    FrontendName:    "admin",                        // namespaces version key for multi-SPA
    VersionManager:  myVersionManager,               // optional custom VersionManager; nil uses the built-in Manager
    PublicAuth:      &ephemeralauth.Config{...},     // optional ephemeral token auth
}
```

### Version resolution priority
1. `Config.VersionManager` non-nil → the custom implementation resolves the version. `CDNVersion`, `DefaultVersion`, `FrontendName`, and the pool do not configure version resolution.
2. `EmbeddedContent` non-nil → version locked to `"embedded"`, DB never touched.
3. `CDNVersion` non-empty → version locked, DB never touched.
4. Otherwise → `dbProvider` reads from `litespa_settings` table, seeded with `DefaultVersion` if absent.

`FrontendName` namespaces the `litespa_settings` row key so multiple SPAs can share one database. Empty = `frontend.version`; non-empty = `frontend.version.<FrontendName>`. The default `Manager` uses this field.

## Prerequisites

Unless `EmbeddedContent` or a custom `Config.VersionManager` is used, consumers must create the `litespa_settings` table before calling `NewServer`. See `dao.go` for the required DDL.

## Ephemeral Auth Integration (`PublicAuth`)

When `Config.PublicAuth` is set to a non-nil `*ephemeralauth.Config`, the server:

1. **Applies guest session middleware** to `ServeRoot` — this is **cookie bootstrapping, not protection**. The `GuestSession` middleware never blocks requests; it only provisions a `guest_session` HMAC-signed cookie on the initial page load so the browser has it available for subsequent token issuance calls. The SPA page itself remains publicly accessible — the real gate is on the API endpoints (token issuance validates the cookie, and `Protect` middleware validates both the cookie and the JWT). The wrapped handler is cached in `wrappedServeRoot` at construction time to avoid per-request closure allocations.
2. **Exposes `PublicAuthHandler()`** — returns the `POST /api/auth/ephemeral-token` issuance handler (nil when not configured).
3. **Exposes `PublicAuthMiddleware()`** — returns stateless protection middleware enforcing signature, expiry, context binding (session/IP/UA), and `RequiredScopes` (nil when not configured).

Consumer wiring:
```go
server := litespaserver.NewServer(ctx, pool, cfg)

// Mount on consumer's router:
mux.Handle("/api/auth/ephemeral-token", server.PublicAuthHandler())
mux.Handle("/api/public/*", server.PublicAuthMiddleware()(apiHandler))
```

When `PublicAuth` is nil, all three methods return nil and `ServeRoot` behavior is unchanged — zero impact on existing consumers.

**Bot verifier:** When `PublicAuth.TurnstileSecret` is non-empty, a `TurnstileVerifier` is constructed automatically. If empty, `PublicAuthHandler()` returns nil (consumer must provide an external verifier via standalone `ephemeralauth` usage).

**Scope enforcement:** Set `PublicAuth.RequiredScopes` to enforce scope checks in `PublicAuthMiddleware()`. When empty, any valid token is accepted.

**Request lifecycle with PublicAuth:**
```
1. Browser → GET / (ServeRoot)
   GuestSession middleware: no valid cookie → generates session ID,
   signs it with HMAC, sets guest_session cookie via Set-Cookie.
   Page is served regardless. (Bootstrapping, not gating.)

2. SPA JS boots → renders Turnstile widget → solves challenge
   → obtains bot_token (client-side, from Cloudflare widget callback)

3. Browser → POST /api/auth/ephemeral-token { bot_token }
   Server validates: guest cookie (from step 1) + Turnstile token
   (via Cloudflare siteverify) → issues short-lived JWT bound to
   session ID, IP hash, and UA hash.

4. Browser → GET /api/public/data
   Authorization: Bearer <jwt>
   Protect middleware: verifies JWT signature + expiry, checks
   session/IP/UA binding match, checks scopes → passes or rejects.
```
