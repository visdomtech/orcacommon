// Package litespaserver serves a CDN-hosted single-page app: it resolves a
// live frontend version, fetches the SPA's index.html (and an allow-list of
// static files) from a CDN, injects a per-request CSP nonce, and serves the
// result. It is a generic, reusable module with no dependency on any specific
// application's configuration package.
//
// # Prerequisites
//
// Unless EmbeddedContent or Config.VersionManager is used (both bypass the
// built-in database manager), consumers must create the "litespa_settings"
// table before calling NewServer. See dao.go for the required DDL.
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

	// DefaultVersion is seeded into the litespa_settings table by the default
	// Manager when no version row exists yet. The caller should resolve
	// environment-specific values (e.g. "v1.0.0" for prod, "b530c16" for dev)
	// before passing.
	DefaultVersion string

	// CSP overrides the Content-Security-Policy directives. When zero-valued,
	// every directive falls back to a 'self'-only policy, so a consumer that
	// serves scripts, styles, fonts or frames from elsewhere, or calls
	// cross-origin APIs, must declare those sources here. Source values that
	// could break out of their directive are dropped when the server is built
	// (and by SetCSP), so a malformed list narrows the policy instead of adding
	// directives to it.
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
	//
	// The returned HTML is trusted. Escape any untrusted value before
	// interpolating it, and never let one produce a nonce="NONCE" placeholder:
	// the transform runs before nonce substitution, so anything carrying that
	// placeholder receives the live nonce of the request. A panic is not
	// recovered; it aborts the request and the HTTP server closes the connection.
	IndexTransform func(html string) string

	// FrontendName namespaces the version key in the litespa_settings table
	// so multiple SPAs can share the same database. When empty (default),
	// the key is "frontend.version". When non-empty, the key becomes
	// "frontend.version.<FrontendName>". The default Manager uses this field.
	FrontendName string

	// VersionManager, when non-nil, replaces the built-in Manager. Use it to
	// resolve and store the frontend version in an application-owned system.
	// When set, CDNVersion, DefaultVersion, FrontendName, and pool do not
	// configure version resolution. When nil, NewServer builds the default
	// Manager from those fields.
	VersionManager VersionManager

	// PublicAuth, when non-nil, enables ephemeral token authentication:
	// the guest-session middleware is applied to SPA page responses, and
	// the server exposes PublicAuthHandler() and PublicAuthMiddleware()
	// for the consumer to mount on their own router.
	PublicAuth *ephemeralauth.Config
}

// CSPConfig parameterises the Content-Security-Policy directives. Each list
// maps to one directive. A nil or empty list falls back to a 'self'-only
// default: the module assumes no other origin, no inline-style allowance and no
// wildcard, so a consumer that loads scripts, styles, fonts, frames or calls
// APIs elsewhere must declare those sources. BaseURIs, FormActions and
// FrameAncestors are omitted from the header when empty.
type CSPConfig struct {
	// DefaultSrcs is the default-src allow-list (fallback: 'self').
	DefaultSrcs []string
	// FontSrcs is the font-src allow-list (fallback: 'self').
	FontSrcs []string
	// ScriptSrcs is the script-src allow-list (fallback: 'self'). The
	// per-request nonce is appended to it when NonceMode covers scripts, and a
	// nonce makes 'unsafe-inline' in the same list ineffective (CSP3), so an
	// inline script must carry the nonce placeholder.
	ScriptSrcs []string
	// ConnectSrcs is the connect-src allow-list (fallback: 'self').
	ConnectSrcs []string
	// StyleSrcs is the style-src allow-list (fallback: 'self'). A nonce makes
	// 'unsafe-inline' ineffective for the whole directive and can never
	// authorise style attributes, so a runtime CSS-in-JS app (antd/cssinjs)
	// needs 'unsafe-inline' here plus a NonceMode that leaves style-src
	// nonce-free.
	StyleSrcs []string
	// ManifestSrcs is the manifest-src allow-list (fallback: 'self').
	ManifestSrcs []string
	// ImgSrcs is the img-src allow-list (fallback: 'self' blob: data:).
	ImgSrcs []string
	// MediaSrcs is the media-src allow-list (fallback: 'self').
	MediaSrcs []string
	// ObjectSrcs is the object-src allow-list (fallback: 'none').
	ObjectSrcs []string
	// FrameSrcs is the frame-src allow-list (fallback: 'none').
	FrameSrcs []string
	// BaseURIs, FormActions and FrameAncestors are emitted only when non-empty.
	// Setting FrameAncestors suppresses the X-Frame-Options header: it is the
	// legacy equivalent, and leaving it would break framing by an origin the
	// policy allows in every browser that still reads it. The exception is
	// Disable, where no policy is served and the header is the only protection
	// left, so X-Frame-Options stays.
	BaseURIs       []string
	FormActions    []string
	FrameAncestors []string
	// NonceMode selects which directives receive the per-request nonce. The
	// placeholder substitution in the served markup follows the same selection:
	// an element governed by a directive the mode excludes does not receive it.
	NonceMode NonceMode
	// Disable omits the Content-Security-Policy header entirely.
	Disable bool
}

// NonceMode selects the directives that receive the per-request nonce. A nonce
// makes 'unsafe-inline' ineffective in the directive it is added to (CSP3), so
// a consumer that relies on inline styles must not add it to style-src.
type NonceMode string

const (
	// NonceModeBoth is the zero value: the nonce is appended to script-src and
	// style-src, and inline styles must carry the nonce placeholder.
	NonceModeBoth NonceMode = "both"
	// NonceModeScript appends the nonce to script-src only, leaving
	// 'unsafe-inline' effective in style-src.
	NonceModeScript NonceMode = "script"
	// NonceModeStyle appends the nonce to style-src only.
	NonceModeStyle NonceMode = "style"
	// NonceModeNone omits the nonce from every directive, so 'unsafe-inline'
	// in the lists takes effect.
	NonceModeNone NonceMode = "none"
)
