package litespaserver

import (
	"crypto/hmac"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/visdomtech/orcacommon/ephemeralauth"
)

//go:embed testdata/embed
var testEmbeddedFS embed.FS

// newTestServer builds a Server backed by a static (no-DB) version provider
// pointed at the given CDN base URL.
func newTestServer(cdn, version string, client *http.Client) *Server {
	return &Server{
		cdn:        cdn,
		csp:        CSPConfig{},
		manager:    &Manager{cdn: cdn, provider: &staticProvider{v: version}},
		static:     newStaticRetriever(client, []string{"/unsubscribed.html"}),
		fetcher:    newFetcher(client),
		indexCache: make(map[string]string),
	}
}

func TestServeRoot_JSONRequestIs404(t *testing.T) {
	s := newTestServer("https://cdn.example", "v1.0.0", nil)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept", "application/json")
	rec := httptest.NewRecorder()

	s.ServeRoot(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

func TestServeRoot_IndexHTMLInjectsNonce(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// index.html references the CDN (required) and carries a nonce="NONCE" attribute.
		_, _ = w.Write([]byte(`<script nonce="NONCE" src="` + srv.URL + `/app.js"></script>`))
	}))
	defer srv.Close()

	s := newTestServer(srv.URL, "v1.0.0", srv.Client())

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()

	s.ServeRoot(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, `nonce="NONCE"`) {
		t.Errorf("literal nonce=\"NONCE\" was not replaced: %q", body)
	}
	if !strings.Contains(body, `nonce="`) {
		t.Errorf("expected nonce attribute in body: %q", body)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "nonce-") {
		t.Errorf("CSP header missing nonce: %q", csp)
	}
	if got := rec.Header().Get("X-app-version"); got != "v1.0.0" {
		t.Errorf("X-app-version = %q, want v1.0.0", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
}

func TestServeRoot_InjectNonce_OnlyReplacesPlaceholder(t *testing.T) {
	// A second occurrence of "NONCE" in a comment or URL must not be replaced.
	body := `<script nonce="NONCE" src="/app.js"></script><!-- NONCE comment -->`
	nonce := "abc123"
	got := injectNonce(body, CSPConfig{}, nonce)

	if !strings.Contains(got, `nonce="abc123"`) {
		t.Errorf("placeholder not replaced: %q", got)
	}
	if !strings.Contains(got, "<!-- NONCE comment -->") {
		t.Errorf("second NONCE occurrence was incorrectly replaced: %q", got)
	}

	// No nonce: the attribute is removed, not substituted with an empty value,
	// because an unmatched nonce also disables 'unsafe-inline' for the element.
	stripped := injectNonce(body, CSPConfig{}, "")
	if strings.Contains(stripped, `nonce=`) {
		t.Errorf("placeholder attribute survived an empty nonce: %q", stripped)
	}
	if !strings.Contains(stripped, `<script  src="/app.js">`) {
		t.Errorf("element was not preserved: %q", stripped)
	}
	if !strings.Contains(stripped, "<!-- NONCE comment -->") {
		t.Errorf("second NONCE occurrence was incorrectly replaced: %q", stripped)
	}
}

// TestInjectNonce_RespectsElementContext pins what the substitution scan treats as
// a start-tag attribute and what it leaves as element content: a script literal (even
// a tag-shaped one), a style rule, a comment, a doctype and a processing instruction
// authorise nothing, while an attribute value containing '>' must not end its tag.
func TestInjectNonce_RespectsElementContext(t *testing.T) {
	const nonce = "abc123"
	both := CSPConfig{NonceMode: NonceModeBoth}
	for _, tc := range []struct {
		name string
		body string
		csp  CSPConfig
		want string
	}{
		{
			name: "script literal",
			body: `<script>const t = 'nonce="NONCE"';</script>`,
			csp:  both,
			want: `<script>const t = 'nonce="NONCE"';</script>`,
		},
		{
			name: "tag-shaped script literal",
			body: `<script>const t = '<link rel="stylesheet" nonce="NONCE">';</script>`,
			csp:  both,
			want: `<script>const t = '<link rel="stylesheet" nonce="NONCE">';</script>`,
		},
		{
			name: "unterminated script",
			body: `<script>nonce="NONCE"`,
			csp:  both,
			want: `<script>nonce="NONCE"`,
		},
		{
			name: "style rule",
			body: `<style>a[data-x='nonce="NONCE"']{}</style>`,
			csp:  both,
			want: `<style>a[data-x='nonce="NONCE"']{}</style>`,
		},
		{
			name: "comment",
			body: `<!-- nonce="NONCE" -->`,
			csp:  both,
			want: `<!-- nonce="NONCE" -->`,
		},
		{
			name: "comment around a tag-shaped placeholder",
			body: `<!-- <script nonce="NONCE"> -->`,
			csp:  both,
			want: `<!-- <script nonce="NONCE"> -->`,
		},
		{
			name: "doctype",
			body: `<!DOCTYPE html><script nonce="NONCE">x</script>`,
			csp:  both,
			want: `<!DOCTYPE html><script nonce="abc123">x</script>`,
		},
		{
			name: "processing instruction",
			body: `<?xml nonce="NONCE" ?><script nonce="NONCE">x</script>`,
			csp:  both,
			want: `<?xml nonce="NONCE" ?><script nonce="abc123">x</script>`,
		},
		{
			name: "closing tag",
			body: `</style>nonce="NONCE"`,
			csp:  both,
			want: `</style>nonce="NONCE"`,
		},
		{
			name: "attribute value containing >",
			body: `<script data-x="a > b" nonce="NONCE">x</script>`,
			csp:  both,
			want: `<script data-x="a > b" nonce="abc123">x</script>`,
		},
		{
			name: "uppercase start tag",
			body: `<SCRIPT nonce="NONCE">x</SCRIPT>`,
			csp:  both,
			want: `<SCRIPT nonce="abc123">x</SCRIPT>`,
		},
		{
			name: "element no directive can authorise",
			body: `<div nonce="NONCE">x</div>`,
			csp:  both,
			want: `<div >x</div>`,
		},
		{
			name: "script mode keeps the nonce out of style and link",
			body: `<script nonce="NONCE">a</script><style nonce="NONCE">b</style>` +
				`<link rel="stylesheet" nonce="NONCE">`,
			csp: CSPConfig{NonceMode: NonceModeScript},
			want: `<script nonce="abc123">a</script><style >b</style>` +
				`<link rel="stylesheet" >`,
		},
		{
			name: "style mode covers link and skips script",
			body: `<link rel="stylesheet" nonce="NONCE"><script nonce="NONCE">a</script>`,
			csp:  CSPConfig{NonceMode: NonceModeStyle},
			want: `<link rel="stylesheet" nonce="abc123"><script >a</script>`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := injectNonce(tc.body, tc.csp, nonce); got != tc.want {
				t.Errorf("injectNonce() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestServeRoot_IndexHTMLCachedPerVersion(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html>` + srv.URL + ` <script nonce="NONCE"></script></html>`))
	}))
	defer srv.Close()

	s := newTestServer(srv.URL, "v2.0.0", srv.Client())

	doReq := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Accept", "text/html")
		rec := httptest.NewRecorder()
		s.ServeRoot(rec, req)
		return rec
	}

	doReq() // populate cache
	rec := doReq()

	if got := rec.Header().Get("X-fe-version-cache"); got != "v2.0.0" {
		t.Errorf("X-fe-version-cache = %q, want v2.0.0 (second request should hit cache)", got)
	}
}

func TestServeRoot_StaticFileProxied(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1.0.0/unsubscribed.html" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		_, _ = w.Write([]byte("unsub-page"))
	}))
	defer srv.Close()

	s := newTestServer(srv.URL, "v1.0.0", srv.Client())

	req := httptest.NewRequest(http.MethodGet, "/unsubscribed.html", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()

	s.ServeRoot(rec, req)

	if rec.Body.String() != "unsub-page" {
		t.Errorf("body = %q, want unsub-page", rec.Body.String())
	}
	// Static responses carry no nonce.
	if strings.Contains(rec.Header().Get("Content-Security-Policy"), "nonce-") {
		t.Error("static response should not carry a nonce CSP")
	}
}

func TestServeRoot_StaticFileCDNError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	s := newTestServer(srv.URL, "v1.0.0", srv.Client())

	req := httptest.NewRequest(http.MethodGet, "/unsubscribed.html", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()

	s.ServeRoot(rec, req)

	if rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want 502 on CDN error", rec.Code)
	}
}

func TestServeRoot_FetchFailureFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusBadGateway)
	}))
	defer srv.Close()

	s := newTestServer(srv.URL, "v1.0.0", srv.Client())

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()

	s.ServeRoot(rec, req)

	if rec.Body.String() != fallbackBody+"\n" && rec.Body.String() != fallbackBody {
		t.Errorf("body = %q, want fallback", rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("Content-Type = %q, want text/plain", ct)
	}
}

func TestServeRoot_IndexHTMLSingleFlight(t *testing.T) {
	var fetchCount atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetchCount.Add(1)
		_, _ = w.Write([]byte(`<script nonce="NONCE" src="` + srv.URL + `/app.js"></script>`))
	}))
	defer srv.Close()

	s := newTestServer(srv.URL, "v3.0.0", srv.Client())

	const n = 20
	done := make(chan struct{}, n)
	for i := 0; i < n; i++ {
		go func() {
			defer func() { done <- struct{}{} }()
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("Accept", "text/html")
			rec := httptest.NewRecorder()
			s.ServeRoot(rec, req)
		}()
	}
	for i := 0; i < n; i++ {
		<-done
	}

	// All 20 concurrent cache misses should collapse to at most a few CDN calls.
	if got := fetchCount.Load(); got > 3 {
		t.Errorf("CDN fetch count = %d, singleflight should collapse concurrent misses", got)
	}
}

// newEmbeddedTestServer builds a Server backed by an embed.FS and a static
// version provider. The FS is expected to contain files under "testdata/embed".
func newEmbeddedTestServer(f embed.FS) *Server {
	sub, err := fs.Sub(f, "testdata/embed")
	if err != nil {
		panic(err)
	}
	return &Server{
		cdn:        "https://cdn.example",
		embedded:   sub,
		csp:        CSPConfig{},
		manager:    &Manager{cdn: "https://cdn.example", provider: &staticProvider{v: "embedded"}},
		static:     newStaticRetriever(nil, []string{"/unsubscribed.html"}),
		fetcher:    newFetcher(nil),
		indexCache: make(map[string]string),
	}
}

// newEmbeddedTestServerWithPatterns builds a Server backed by an embed.FS and
// glob-based static paths (e.g. "/assets/*").
func newEmbeddedTestServerWithPatterns(f embed.FS, patterns []string) *Server {
	sub, err := fs.Sub(f, "testdata/embed")
	if err != nil {
		panic(err)
	}
	return &Server{
		cdn:        "https://cdn.example",
		embedded:   sub,
		csp:        CSPConfig{},
		manager:    &Manager{cdn: "https://cdn.example", provider: &staticProvider{v: "embedded"}},
		static:     newStaticRetriever(nil, patterns),
		fetcher:    newFetcher(nil),
		indexCache: make(map[string]string),
	}
}

func TestServeRoot_EmbeddedFS_IndexHTML(t *testing.T) {
	s := newEmbeddedTestServer(testEmbeddedFS)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()

	s.ServeRoot(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, `nonce="NONCE"`) {
		t.Errorf("literal nonce=\"NONCE\" was not replaced: %q", body)
	}
	if !strings.Contains(body, `nonce="`) {
		t.Errorf("expected nonce attribute in body: %q", body)
	}
	if !strings.Contains(body, "<title>Test SPA</title>") {
		t.Errorf("expected embedded index.html content: %q", body)
	}
	if got := rec.Header().Get("X-app-version"); got != "embedded" {
		t.Errorf("X-app-version = %q, want embedded", got)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "nonce-") {
		t.Errorf("CSP header missing nonce: %q", csp)
	}
}

// TestServeRoot_CSPHeaderWithoutNonce pins the point of NonceModeNone: the
// policy is still served, it just carries no nonce.
func TestServeRoot_CSPHeaderWithoutNonce(t *testing.T) {
	s := newEmbeddedTestServer(testEmbeddedFS)
	s.csp = CSPConfig{
		NonceMode: NonceModeNone,
		StyleSrcs: []string{"'self'", "'unsafe-inline'"},
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()

	s.ServeRoot(rec, req)

	csp := rec.Header().Get("Content-Security-Policy")
	if csp == "" {
		t.Fatal("CSP header was not served")
	}
	if strings.Contains(csp, "nonce-") {
		t.Errorf("CSP header carries a nonce: %q", csp)
	}
	if !strings.Contains(csp, "style-src 'self' 'unsafe-inline'") {
		t.Errorf("style-src lost 'unsafe-inline': %q", csp)
	}
	// The shell's placeholder must not survive as an unauthorised nonce.
	body := rec.Body.String()
	if strings.Contains(body, `nonce=`) {
		t.Errorf("body carries a nonce attribute: %q", body)
	}
	if !strings.Contains(body, `<script  src="https://cdn.example/app.js">`) {
		t.Errorf("shell element was not preserved: %q", body)
	}
}

// TestServeRoot_NonceModePairsHeaderAndBody pins the invariant NonceMode exists
// for: the directives that carry the nonce in the header are exactly the
// elements that receive it in the markup. A mismatch blocks the element and, as
// a nonce defeats 'unsafe-inline', leaves it with no fallback.
func TestServeRoot_NonceModePairsHeaderAndBody(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><style nonce="NONCE">a{}</style><script nonce="NONCE" src="` +
			srv.URL + `/app.js"></script><link rel="stylesheet" nonce="NONCE" href="/a.css"></html>`))
	}))
	defer srv.Close()

	for _, mode := range []NonceMode{NonceModeBoth, NonceModeScript, NonceModeStyle, NonceModeNone} {
		t.Run(string(mode), func(t *testing.T) {
			s := newTestServer(srv.URL, "v-"+string(mode), srv.Client())
			s.csp = CSPConfig{
				NonceMode: mode,
				StyleSrcs: []string{"'self'", "'unsafe-inline'"},
			}

			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("Accept", "text/html")
			rec := httptest.NewRecorder()
			s.ServeRoot(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			rule := rec.Header().Get("Content-Security-Policy")
			body := rec.Body.String()
			for _, tc := range []struct{ directive, element, marker string }{
				{"script-src", "script", "<script nonce="},
				{"style-src", "style", "<style nonce="},
				{"style-src", "link", `<link rel="stylesheet" nonce=`},
			} {
				wantNonce := strings.Contains(directiveValue(rule, tc.directive), "'nonce-")
				gotNonce := strings.Contains(body, tc.marker)
				if gotNonce != wantNonce {
					t.Errorf("%s: markup nonce = %v, header nonce = %v\nheader: %q\nbody: %q",
						tc.directive, gotNonce, wantNonce, rule, body)
				}
			}
			for _, element := range []string{"<script", "<style", `<link rel="stylesheet"`} {
				if got := strings.Count(body, element); got > 1 {
					t.Errorf("%s appears %d times: %q", element, got, body)
				}
			}
		})
	}
}

// TestServeRoot_DisableOmitsCSPHeader pins the only opt-out: the policy header is
// absent while the other security headers stay, so a consumer that opted out can
// never be served a policy by accident.
func TestServeRoot_DisableOmitsCSPHeader(t *testing.T) {
	s := newEmbeddedTestServer(testEmbeddedFS)
	s.csp = CSPConfig{Disable: true}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	s.ServeRoot(rec, req)

	if got := rec.Header().Get("Content-Security-Policy"); got != "" {
		t.Errorf("Content-Security-Policy = %q, want none when Disable is set", got)
	}
	if got := rec.Header().Get("X-Frame-Options"); got != "SAMEORIGIN" {
		t.Errorf("X-Frame-Options = %q, want SAMEORIGIN (no policy to defer to)", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
}

// TestServeRoot_FrameAncestorsSuppressesXFrameOptions pins the precedence between
// the HTTP header and its CSP replacement.
func TestServeRoot_FrameAncestorsSuppressesXFrameOptions(t *testing.T) {
	ancestors := []string{"https://parent.example"}
	for _, tc := range []struct {
		name    string
		csp     CSPConfig
		wantXFO string
	}{
		{"no policy", CSPConfig{}, "SAMEORIGIN"},
		{"frame-ancestors set", CSPConfig{FrameAncestors: ancestors}, ""},
		{"frame-ancestors with the policy disabled", CSPConfig{FrameAncestors: ancestors, Disable: true}, "SAMEORIGIN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newEmbeddedTestServer(testEmbeddedFS)
			s.csp = tc.csp

			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("Accept", "text/html")
			rec := httptest.NewRecorder()
			s.ServeRoot(rec, req)

			if got := rec.Header().Get("X-Frame-Options"); got != tc.wantXFO {
				t.Errorf("X-Frame-Options = %q, want %q", got, tc.wantXFO)
			}
			if tc.wantXFO == "" {
				rule := rec.Header().Get("Content-Security-Policy")
				if !strings.Contains(rule, "frame-ancestors https://parent.example") {
					t.Errorf("frame-ancestors missing from the policy: %q", rule)
				}
			}
		})
	}
}

// TestSetCSP_DropsDirectiveBreakingSources covers the hot-reload path: a malformed
// list narrows the policy instead of adding a directive to the header.
func TestSetCSP_DropsDirectiveBreakingSources(t *testing.T) {
	s := newEmbeddedTestServer(testEmbeddedFS)
	s.SetCSP(CSPConfig{ScriptSrcs: []string{"'self'", "'self'; script-src *"}})

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	s.ServeRoot(rec, req)

	rule := rec.Header().Get("Content-Security-Policy")
	if got := strings.Count(rule, "script-src"); got != 1 {
		t.Errorf("script-src appears %d times, want 1\nfull: %q", got, rule)
	}
	if got := directiveValue(rule, "script-src"); !strings.HasPrefix(got, "script-src 'self'") {
		t.Errorf("script-src = %q, want it to start with script-src 'self'", got)
	}
}

func TestServeRoot_EmbeddedFS_StaticFileGlobPattern(t *testing.T) {
	s := newEmbeddedTestServerWithPatterns(testEmbeddedFS, []string{"/assets/*"})

	req := httptest.NewRequest(http.MethodGet, "/assets/app.js", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()

	s.ServeRoot(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "test app") {
		t.Errorf("expected embedded asset content: %q", body)
	}
	ct := rec.Header().Get("Content-Type")
	if !strings.Contains(ct, "javascript") {
		t.Errorf("Content-Type = %q, want javascript", ct)
	}
	// Static responses carry no nonce.
	if strings.Contains(rec.Header().Get("Content-Security-Policy"), "nonce-") {
		t.Error("static response should not carry a nonce CSP")
	}
}

func TestServeRoot_EmbeddedFS_StaticFile(t *testing.T) {
	s := newEmbeddedTestServer(testEmbeddedFS)

	req := httptest.NewRequest(http.MethodGet, "/unsubscribed.html", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()

	s.ServeRoot(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "unsubscribed") {
		t.Errorf("expected embedded static file content: %q", body)
	}
	// Static responses carry no nonce.
	if strings.Contains(rec.Header().Get("Content-Security-Policy"), "nonce-") {
		t.Error("static response should not carry a nonce CSP")
	}
}

func TestServeRoot_EmbeddedFS_StaticFallbackToCDN(t *testing.T) {
	// embed.FS has index.html but NOT a CDN-only static file.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("from-cdn"))
	}))
	defer srv.Close()

	sub, err := fs.Sub(testEmbeddedFS, "testdata/embed")
	if err != nil {
		t.Fatal(err)
	}

	s := &Server{
		cdn:        srv.URL,
		embedded:   sub,
		csp:        CSPConfig{},
		manager:    &Manager{cdn: srv.URL, provider: &staticProvider{v: "embedded"}},
		static:     newStaticRetriever(srv.Client(), []string{"/cdn-only.html"}),
		fetcher:    newFetcher(srv.Client()),
		indexCache: make(map[string]string),
	}

	req := httptest.NewRequest(http.MethodGet, "/cdn-only.html", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()

	s.ServeRoot(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Body.String(); got != "from-cdn" {
		t.Errorf("body = %q, want from-cdn (CDN fallback)", got)
	}
}

func TestServeRoot_PublicAuth_GuestCookieSet(t *testing.T) {
	sub, err := fs.Sub(testEmbeddedFS, "testdata/embed")
	if err != nil {
		t.Fatal(err)
	}

	gm := ephemeralauth.GuestSession([]byte("test-signing-key-for-litespa-test"))
	s := &Server{
		cdn:        "https://cdn.example",
		embedded:   sub,
		csp:        CSPConfig{},
		manager:    &Manager{cdn: "https://cdn.example", provider: &staticProvider{v: "embedded"}},
		static:     newStaticRetriever(nil, nil),
		fetcher:    newFetcher(nil),
		indexCache: make(map[string]string),
		// Wire guest middleware and its cached wrapper.
		guestMiddleware: gm,
		publicAuthCfg: &ephemeralauth.Config{
			SigningKey: "test-signing-key-for-litespa-test",
		},
	}
	s.wrappedServeRoot = gm(http.HandlerFunc(s.serveRootInner))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	s.ServeRoot(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	// Should have a Set-Cookie for the guest session.
	var found bool
	for _, c := range rec.Result().Cookies() {
		if c.Name == "guest_session" {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected guest_session cookie to be set")
	}
}

func TestServeRoot_NoPublicAuth_NoGuestCookie(t *testing.T) {
	sub, err := fs.Sub(testEmbeddedFS, "testdata/embed")
	if err != nil {
		t.Fatal(err)
	}

	s := &Server{
		cdn:        "https://cdn.example",
		embedded:   sub,
		csp:        CSPConfig{},
		manager:    &Manager{cdn: "https://cdn.example", provider: &staticProvider{v: "embedded"}},
		static:     newStaticRetriever(nil, nil),
		fetcher:    newFetcher(nil),
		indexCache: make(map[string]string),
		// No PublicAuth configured.
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	s.ServeRoot(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	// Should NOT have a guest session cookie.
	for _, c := range rec.Result().Cookies() {
		if c.Name == "guest_session" {
			t.Error("guest_session cookie should NOT be set when PublicAuth is nil")
		}
	}
}

func TestPublicAuthMiddleware_RequiredScopes(t *testing.T) {
	cfg := &ephemeralauth.Config{
		SigningKey:      "test-key-for-scope-enforcement!!",
		TokenTTLSeconds: 120,
		Scopes:          []string{"public:read"},
		RequiredScopes:  []string{"public:read"},
	}
	issuer := cfg.Issuer()
	s := &Server{
		indexCache:    make(map[string]string),
		publicAuthCfg: cfg,
		issuer:        issuer,
	}

	mw := s.PublicAuthMiddleware()
	if mw == nil {
		t.Fatal("PublicAuthMiddleware() returned nil")
	}

	// Create a token WITHOUT the required scope.
	signingKey := []byte(cfg.SigningKey)
	ipHash := ephemeralauth.HashContext(signingKey, "1.2.3.4")
	uaHash := ephemeralauth.HashContext(signingKey, "TestAgent")
	token, _, err := issuer.Issue("session-1", ipHash, uaHash, []string{"other:scope"})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}

	// Build request with token + guest cookie.
	cookie, _ := makeSessionCookieForTest(t, signingKey)
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest("GET", "/api/data", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.AddCookie(cookie)
	req.RemoteAddr = "1.2.3.4:1234"
	req.Header.Set("User-Agent", "TestAgent")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403 (missing required scope)", rec.Code)
	}
}

// makeSessionCookieForTest creates a valid guest cookie for litespaserver tests.
func makeSessionCookieForTest(t *testing.T, key []byte) (*http.Cookie, string) {
	t.Helper()
	id := make([]byte, 16)
	for i := range id {
		id[i] = byte(i)
	}
	derived := ephemeralauth.DeriveKey(key)
	h := hmacSHA256(id, derived)
	value := encodeB64URL(id) + "." + encodeB64URL(h)
	return &http.Cookie{
		Name:  "guest_session",
		Value: value,
	}, encodeB64URL(id)
}

func hmacSHA256(data, key []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(data)
	return mac.Sum(nil)
}

func encodeB64URL(data []byte) string {
	return base64.RawURLEncoding.EncodeToString(data)
}
