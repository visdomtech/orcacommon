// Package litespaserver serves a CDN-hosted single-page app: it resolves a
// live frontend version, fetches the SPA's index.html (and an allow-list of
// static files) from a CDN, injects a per-request CSP nonce, and serves the
// result. It is a generic, reusable module with no dependency on any specific
// application's configuration package.
//
// # Prerequisites
//
// Unless EmbeddedContent is used (which bypasses the database entirely),
// consumers must create the "litespa_settings" table before calling NewServer.
// See dao.go for the required DDL.
package litespaserver

import (
	"io/fs"

	"github.com/visdomtech/orcacommon/ephemeralauth"
)

// Config captures all caller-specific values needed to serve a CDN-hosted SPA.
// The caller resolves environment-specific defaults (prod vs dev) before
// constructing Config, keeping the module environment-agnostic.
type Config struct {
	// CDNPrefix is the CDN base URL, e.g. "https://hc-cdn.doublefin.com".
	CDNPrefix string

	// CDNVersion locks the served version when non-empty, bypassing the
	// database entirely. Useful for local development or pinning a release.
	CDNVersion string

	// StaticPaths is the allow-list of static file paths (e.g.
	// "/unsubscribed.html") served via the CDN proxy alongside index.html.
	StaticPaths []string

	// DefaultVersion is seeded into the litespa_settings table when no
	// version row exists yet. The caller should resolve environment-specific
	// values (e.g. "v1.0.0" for prod, "b530c16" for dev) before passing.
	DefaultVersion string

	// CSP overrides the default Content-Security-Policy source allow-lists.
	// When zero-valued, sensible defaults matching the original doublefin SPA
	// are used.
	CSP CSPConfig

	// EmbeddedContent, when non-nil, serves index.html and static files
	// directly from the filesystem instead of fetching from the CDN. The
	// filesystem must contain "index.html" at its root. Use fs.Sub to
	// re-root a subdirectory of an embed.FS. The Manager uses a static
	// provider so the database is never touched. Used for local development.
	EmbeddedContent fs.FS

	// IndexTransform, when non-nil, rewrites every index.html response before
	// the per-request CSP nonce is applied. It runs on embedded, cached, and
	// freshly fetched bodies, so a caller can inject per-request content (for
	// example a configuration snapshot) without invalidating the version-keyed
	// cache. It must be cheap and must be safe for concurrent use.
	IndexTransform func(html string) string

	// FrontendName namespaces the version key in the litespa_settings table
	// so multiple SPAs can share the same database. When empty (default),
	// the key is "frontend.version". When non-empty, the key becomes
	// "frontend.version.<FrontendName>".
	FrontendName string

	// PublicAuth, when non-nil, enables ephemeral token authentication:
	// the guest-session middleware is applied to SPA page responses, and
	// the server exposes PublicAuthHandler() and PublicAuthMiddleware()
	// for the consumer to mount on their own router.
	PublicAuth *ephemeralauth.Config
}

// CSPConfig parameterises the Content-Security-Policy source allow-lists.
// Each field corresponds to a CSP directive. When a field is nil or empty,
// the module falls back to built-in defaults suitable for the doublefin SPA.
type CSPConfig struct {
	FontSrcs     []string
	ScriptSrcs   []string
	ConnectSrcs  []string
	StyleSrcs    []string
	ManifestSrcs []string
	// Disable disables the default behavior of serving a CSP header
	Disable bool
	// DisableAppendNonce disables the default behavior of appending a dynamically generated CSP nonce to style-src
	DisableAppendNonce bool
}
