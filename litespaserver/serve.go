package litespaserver

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sync/singleflight"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/visdomtech/orcacommon/ephemeralauth"
)

// nonceLength is the per-request CSP nonce length.
const nonceLength = 12

// indexCacheCapacity bounds the per-version index.html cache.
const indexCacheCapacity = 10

// fallbackBody is returned when the SPA index.html cannot be fetched.
const fallbackBody = "Something unexpected happened - We'll be right back."

// Server serves the CDN-hosted SPA: index.html (with per-request CSP nonce) and
// an allow-list of static files. When embedded content is configured, it is
// served directly from the fs.FS without CDN fetches.
type Server struct {
	cdn      string
	embedded fs.FS // nil when no embedded content
	csp      CSPConfig
	manager  VersionManager
	static   *staticRetriever
	fetcher  *fetcher

	// indexTransform optionally rewrites index.html before the nonce is applied.
	indexTransform func(string) string

	mu         sync.Mutex
	indexCache map[string]string
	sf         singleflight.Group

	// Ephemeral auth fields (nil when PublicAuth is not configured).
	guestMiddleware  func(http.Handler) http.Handler
	issuer           *ephemeralauth.Issuer
	issuanceHandler  http.Handler
	publicAuthCfg    *ephemeralauth.Config
	wrappedServeRoot http.Handler // cached guest-middleware-wrapped serveRootInner
}

// NewServer builds a Server from the provided Config. When cfg.VersionManager
// is non-nil, the server uses that implementation for version resolution and
// does not build the default Manager. Otherwise, pool is used for the version
// manager's DB-backed provider (ignored when cfg.CDNVersion or
// cfg.EmbeddedContent is set).
func NewServer(ctx context.Context, pool *pgxpool.Pool, cfg Config) *Server {
	embedded := resolveEmbedded(cfg.EmbeddedContent)
	manager := cfg.VersionManager
	if manager == nil {
		manager = NewManager(ctx, pool, cfg, embedded)
	} else {
		slog.InfoContext(ctx, "litespaserver: using custom version manager")
	}
	csp, dropped := cfg.CSP.sanitize()
	if dropped > 0 {
		slog.WarnContext(ctx, "litespaserver: Config.CSP dropped directive-breaking source values",
			"dropped", dropped)
	}
	s := &Server{
		cdn:            cfg.CDNPrefix,
		embedded:       embedded,
		csp:            csp,
		manager:        manager,
		static:         newStaticRetriever(nil, cfg.StaticPaths),
		fetcher:        newFetcher(nil),
		indexTransform: cfg.IndexTransform,
		indexCache:     make(map[string]string),
	}

	// Wire ephemeral auth when configured.
	if cfg.PublicAuth != nil && cfg.PublicAuth.SigningKey != "" {
		s.publicAuthCfg = cfg.PublicAuth
		signingKey := []byte(cfg.PublicAuth.SigningKey)
		s.guestMiddleware = ephemeralauth.GuestSession(signingKey)
		s.issuer = cfg.PublicAuth.Issuer()

		// Build the bot verifier: use Turnstile if secret is configured,
		// otherwise the consumer must provide one externally.
		var verifier ephemeralauth.BotVerifier
		if cfg.PublicAuth.TurnstileSecret != "" {
			verifier = ephemeralauth.NewTurnstileVerifier(cfg.PublicAuth.TurnstileSecret)
		}
		if verifier != nil {
			s.issuanceHandler = ephemeralauth.IssuanceHandler(*cfg.PublicAuth, verifier, s.issuer)
		} else {
			slog.Warn("litespaserver: PublicAuth is configured but TurnstileSecret is empty; " +
				"PublicAuthHandler() will return nil")
		}
	}

	// Cache the guest-middleware-wrapped handler to avoid per-request closure allocations.
	if s.guestMiddleware != nil {
		s.wrappedServeRoot = s.guestMiddleware(http.HandlerFunc(s.serveRootInner))
	}

	return s
}

// resolveEmbedded validates the caller-supplied fs.FS. Returns nil when no
// filesystem was provided. Logs a warning when the FS is non-nil but missing
// index.html at its root (likely a misconfiguration) and returns nil so the
// server falls back to CDN mode rather than silently breaking.
func resolveEmbedded(f fs.FS) fs.FS {
	if f == nil {
		return nil
	}
	if _, err := f.Open("index.html"); err != nil {
		slog.Warn("litespaserver: EmbeddedContent has no index.html at root; " +
			"embedded mode disabled. Use fs.Sub to re-root a subdirectory")
		return nil
	}
	return f
}

// RefreshVersion reloads the live version from its backing source.
func (s *Server) RefreshVersion(ctx context.Context) {
	s.manager.ForceRefresh(ctx)
}

// Manager exposes the version manager (e.g. for SetVersion wiring).
func (s *Server) Manager() VersionManager { return s.manager }

// SetCSP replaces the active CSP configuration and flushes the page cache
// so the next request uses the new policy. Safe for concurrent use. Source
// values that would break out of their directive are dropped, so a malformed
// config narrows the policy instead of extending it.
func (s *Server) SetCSP(cfg CSPConfig) {
	cfg, dropped := cfg.sanitize()
	if dropped > 0 {
		slog.Warn("litespaserver: SetCSP dropped directive-breaking source values", "dropped", dropped)
	}
	s.mu.Lock()
	s.csp = cfg
	s.mu.Unlock()
	s.FlushCache()
}

// FlushCache invalidates the in-memory index.html cache. Called via Manager.OnChange
// so that a version update automatically evicts stale cached pages.
func (s *Server) FlushCache() {
	s.mu.Lock()
	clear(s.indexCache)
	s.mu.Unlock()
}

// ServeRoot handles a request for the SPA root or a static file. JSON requests
// get a 404, static files are proxied from the CDN, and everything else serves
// index.html with a fresh CSP nonce. When PublicAuth is configured, the guest
// session middleware is applied to set/refresh the guest cookie.
func (s *Server) ServeRoot(w http.ResponseWriter, r *http.Request) {
	// Apply cached guest session middleware when ephemeral auth is configured.
	if s.wrappedServeRoot != nil {
		s.wrappedServeRoot.ServeHTTP(w, r)
		return
	}
	s.serveRootInner(w, r)
}

// serveRootInner is the core ServeRoot logic, called directly or through
// the guest session middleware wrapper.
func (s *Server) serveRootInner(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// JSON callers do not want HTML; return 404.
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		http.NotFound(w, r)
		return
	}

	// Snapshot the policy once: the header and the body of this response must be
	// built from the same config even if SetCSP lands mid-request.
	csp := s.cspSnapshot()

	version := s.manager.Version(ctx)
	reqPath := r.URL.Path
	ext := path.Ext(reqPath)
	// Static files: proxy from CDN with base security headers, no nonce.
	if ext != "" && s.static.isStatic(reqPath) {
		// Embedded mode: try serving from fs.FS first.
		if s.embedded != nil {
			fsPath := strings.TrimPrefix(reqPath, "/")
			if data, err := fs.ReadFile(s.embedded, fsPath); err == nil {
				s.setBaseHeaders(w, csp, "")
				if ct := mime.TypeByExtension(filepath.Ext(fsPath)); ct != "" {
					w.Header().Set("Content-Type", ct)
				}
				_, _ = w.Write(data)
				return
			}
		}
		body, err := s.static.retrieve(ctx, s.cdn, version, reqPath)
		if err != nil {
			slog.WarnContext(ctx, "litespaserver: serve static file failed", "path", reqPath, "err", err)
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
			return
		}
		s.setBaseHeaders(w, csp, "")
		_, _ = w.Write([]byte(body))
		return
	}
	if ext != "" {
		s.setBaseHeaders(w, csp, "")
		http.NotFound(w, r)
		return
	}

	// index.html: per-request nonce (only when the policy carries one), version
	// header, version-keyed cache.
	nonce := ""
	if csp.usesNonce() {
		var err error
		nonce, err = generateNonce(nonceLength)
		if err != nil {
			slog.ErrorContext(ctx, "litespaserver: nonce generation failed", "err", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
	}
	s.setBaseHeaders(w, csp, nonce)
	w.Header().Set("X-app-version", version)

	// Embedded mode: read index.html from fs.FS, no CDN fetch or cache needed.
	if s.embedded != nil {
		data, err := fs.ReadFile(s.embedded, "index.html")
		if err != nil {
			slog.ErrorContext(ctx, "litespaserver: read embedded index.html failed", "err", err)
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(fallbackBody))
			return
		}
		_, _ = w.Write([]byte(s.render(string(data), csp, nonce)))
		return
	}

	if cached, ok := s.indexLookup(version); ok {
		w.Header().Set("X-fe-version-cache", version)
		_, _ = w.Write([]byte(s.render(cached, csp, nonce)))
		return
	}

	// Collapse concurrent cache misses for the same version to a single CDN fetch.
	result, _, shared := s.sf.Do(version, func() (any, error) {
		fv, ok := s.fetcher.fetch(ctx, s.cdn, version)
		if !ok {
			return nil, errors.New("fetch failed")
		}
		s.indexStore(version, fv.content)
		return fv, nil
	})
	_ = shared

	if result != nil {
		fv := result.(fetchedVersion)
		w.Header().Set("X-fe-version-url", fv.url)
		_, _ = w.Write([]byte(s.render(fv.content, csp, nonce)))
		return
	}

	slog.ErrorContext(ctx, "litespaserver: failed to serve index.html", "version", version)
	w.Header().Set("Content-Type", "text/plain")
	_, _ = w.Write([]byte(fallbackBody))
}

// cspSnapshot returns the active CSP configuration under one lock, so a request
// reads it once and builds both its header and its markup from that value.
func (s *Server) cspSnapshot() CSPConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.csp
}

// setBaseHeaders applies the no-store + security + CSP headers. A non-empty
// nonce is woven into the CSP directives selected by csp.NonceMode, which the
// caller passes as the request's snapshot of the policy.
func (s *Server) setBaseHeaders(w http.ResponseWriter, csp CSPConfig, nonce string) {
	h := w.Header()
	h.Set("Cache-Control", "no-store, max-age=0")
	h.Set("Content-Type", "text/html")
	// X-Frame-Options is the legacy counterpart of frame-ancestors: emit it only
	// when the policy carries none (or carries no policy at all), otherwise a
	// legacy browser would apply SAMEORIGIN and break a policy that allows
	// framing by another origin, while a CSP-aware one ignores it anyway.
	if csp.Disable || len(csp.FrameAncestors) == 0 {
		h.Set("X-Frame-Options", "SAMEORIGIN")
	}
	h.Set("Referrer-Policy", "origin-when-cross-origin")
	h.Set("X-Content-Type-Options", "nosniff")
	if !csp.Disable {
		h.Set("Content-Security-Policy", cspRule(csp, nonce))
	}
}

func (s *Server) indexLookup(version string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.indexCache[version]
	return v, ok
}

func (s *Server) indexStore(version, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.indexCache) >= indexCacheCapacity {
		for k := range s.indexCache {
			delete(s.indexCache, k)
			break
		}
	}
	s.indexCache[version] = body
}

// render applies the caller-supplied index transform, then the per-request
// nonce. The transform runs per request, so transformed content never enters
// the version-keyed index cache.
func (s *Server) render(body string, csp CSPConfig, nonce string) string {
	if s.indexTransform != nil {
		body = s.indexTransform(body)
	}
	return injectNonce(body, csp, nonce)
}

// noncePlaceholder is the attribute the SPA build emits on the elements it wants
// the per-request nonce to authorise. The double-quoted form is load-bearing.
const noncePlaceholder = `nonce="NONCE"`

// injectNonce rewrites the nonce="NONCE" placeholder the SPA build emits, per
// element and per NonceMode: only an element whose directive carries the nonce
// receives the live value. Substituting everywhere would block an element in the
// directive the mode excludes and, because a nonce knocks 'unsafe-inline' out of
// that directive, leave it with no fallback either. With no nonce at all the
// attribute is removed for the same reason. A placeholder that is element content
// rather than a start-tag attribute (a script literal, a comment) is left
// untouched — it authorises nothing.
func injectNonce(body string, csp CSPConfig, nonce string) string {
	if !strings.Contains(body, noncePlaceholder) {
		return body
	}
	var b strings.Builder
	b.Grow(len(body))
	prev := 0
	for {
		rel := strings.Index(body[prev:], noncePlaceholder)
		if rel < 0 {
			b.WriteString(body[prev:])
			return b.String()
		}
		start := prev + rel
		b.WriteString(body[prev:start])
		elem, isAttr := elementAt(body, start)
		switch {
		case !isAttr:
			b.WriteString(noncePlaceholder)
		case nonce != "" && csp.nonceCovers(elem):
			b.WriteString(`nonce="` + nonce + `"`)
		}
		prev = start + len(noncePlaceholder)
	}
}

// elementAt reports the lower-cased name of the start tag the attribute at pos
// belongs to, and whether pos is inside a start tag at all. A '>' between the tag
// start and pos means the tag already closed, and a '<!' or '<?' opener marks a
// comment, doctype or processing instruction: in both cases the placeholder is
// document content — a script literal, a comment — and must be left untouched.
func elementAt(body string, pos int) (string, bool) {
	open := strings.LastIndexByte(body[:pos], '<')
	if open < 0 || strings.ContainsRune(body[open:pos], '>') {
		return "", false
	}
	rest := body[open+1:]
	if rest == "" || rest[0] == '!' || rest[0] == '?' {
		return "", false
	}
	name := rest
	if end := strings.IndexAny(name, " \t\r\n/>"); end >= 0 {
		name = name[:end]
	}
	return strings.ToLower(name), true
}

// PublicAuthHandler returns the ephemeral token issuance handler
// (POST /api/auth/ephemeral-token) when PublicAuth is configured.
// Returns nil when PublicAuth is not set.
func (s *Server) PublicAuthHandler() http.Handler {
	return s.issuanceHandler
}

// PublicAuthMiddleware returns the protection middleware for guarding
// public API routes when PublicAuth is configured.
// Returns nil when PublicAuth is not set.
func (s *Server) PublicAuthMiddleware() func(http.Handler) http.Handler {
	if s.publicAuthCfg == nil || s.issuer == nil {
		return nil
	}
	return ephemeralauth.Protect(s.issuer, s.publicAuthCfg.TrustProxy, s.publicAuthCfg.RequiredScopes...)
}
