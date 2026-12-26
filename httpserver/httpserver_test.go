package httpserver

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCORSNeverPairsWildcardWithCredentials(t *testing.T) {
	cfg := CORSConfig{LocalWildcard: true, AllowCredentials: true, AllowedOrigins: []string{"https://app.example.com"}}
	h := CORS(cfg)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))

	// Disallowed origin: no Allow-Origin, no Allow-Credentials pairing with *.
	req, _ := http.NewRequest("GET", "http://x.test/", nil)
	req.Header.Set("Origin", "https://evil.example.com")
	rw := httptest.NewRecorder()
	h.ServeHTTP(rw, req)
	if rw.Header().Get("Access-Control-Allow-Origin") == "*" && rw.Header().Get("Access-Control-Allow-Credentials") == "true" {
		t.Fatal("wildcard origin paired with credentials")
	}

	// Allowed origin: reflected + Vary: Origin.
	req2, _ := http.NewRequest("GET", "http://x.test/", nil)
	req2.Header.Set("Origin", "https://app.example.com")
	rw2 := httptest.NewRecorder()
	h.ServeHTTP(rw2, req2)
	if rw2.Header().Get("Access-Control-Allow-Origin") != "https://app.example.com" {
		t.Fatalf("allow origin = %q", rw2.Header().Get("Access-Control-Allow-Origin"))
	}
	if !strings.Contains(strings.Join(rw2.Header().Values("Vary"), ","), "Origin") {
		t.Fatal("missing Vary: Origin")
	}
}

func TestBodyLimitAndStripAndRecovery(t *testing.T) {
	h := BodyLimit(10)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		w.WriteHeader(200)
	}))
	req := httptest.NewRequest("POST", "/", strings.NewReader(strings.Repeat("a", 20)))
	rw := httptest.NewRecorder()
	h.ServeHTTP(rw, req)
	if rw.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413, got %d", rw.Code)
	}

	st := StripTrailingSlash()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.URL.Path)
	}))
	rw2 := httptest.NewRecorder()
	st.ServeHTTP(rw2, httptest.NewRequest("GET", "http://x.test/api/items/", nil))
	if rw2.Body.String() != "/api/items" {
		t.Fatalf("strip path = %q", rw2.Body.String())
	}

	rec := Recovery()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { panic("boom") }))
	rw3 := httptest.NewRecorder()
	rec.ServeHTTP(rw3, httptest.NewRequest("GET", "http://x.test/panic", nil))
	if rw3.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on panic, got %d", rw3.Code)
	}
}

type sseTestWriter struct {
	header http.Header
	status int
	body   strings.Builder
}

func (s *sseTestWriter) Header() http.Header                { return s.header }
func (s *sseTestWriter) WriteHeader(c int)                  { s.status = c }
func (s *sseTestWriter) Write(b []byte) (int, error)        { return s.body.Write(b) }
func (s *sseTestWriter) Flush()                             {}
func (s *sseTestWriter) SetWriteDeadline(t time.Time) error { return nil }

func TestSSEWriterThroughMiddleware(t *testing.T) {
	s := &sseTestWriter{header: make(http.Header)}
	// Wrap inside statusRecorder to exercise Unwrap() traversal via ResponseController.
	rec := &statusRecorder{ResponseWriter: s, status: http.StatusOK}
	sse, err := StartSSE(rec, time.Second)
	if err != nil {
		t.Fatalf("StartSSE: %v", err)
	}
	if err := sse.WriteEvent("config", []byte(`{"k":"v"}`)); err != nil {
		t.Fatalf("WriteEvent: %v", err)
	}
	if err := sse.WriteComment("keepalive"); err != nil {
		t.Fatalf("WriteComment: %v", err)
	}
	got := s.body.String()
	if got != "event: config\ndata: {\"k\":\"v\"}\n\n: keepalive\n\n" {
		t.Fatalf("SSE output = %q", got)
	}
}

func TestErrorResponseLoggerRedactsBodySecrets(t *testing.T) {
	var logBuf strings.Builder
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(oldLogger)

	sawRawPassword := false
	h := ErrorResponseLogger(ErrorLogOptions{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sawRawPassword = strings.Contains(string(b), "top-secret-pw")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"token":"resp-secret-token"}`))
	}))

	body := `{"password":"top-secret-pw","nested":{"client_secret":"nested-secret"}}`
	req := httptest.NewRequest(http.MethodPost, "/setpassword", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rw := httptest.NewRecorder()
	h.ServeHTTP(rw, req)

	if rw.Code != http.StatusBadRequest || !sawRawPassword {
		t.Fatalf("handler should receive raw body and return 400, got code=%d sawRaw=%v", rw.Code, sawRawPassword)
	}
	logged := logBuf.String()
	for _, secret := range []string{"top-secret-pw", "nested-secret", "resp-secret-token"} {
		if strings.Contains(logged, secret) {
			t.Fatalf("log leaked secret %q: %s", secret, logged)
		}
	}
	if !strings.Contains(logged, "[REDACTED]") {
		t.Fatalf("expected redaction marker in log output: %s", logged)
	}
}

func TestRedactSensitiveJSONBodyEdgeCases(t *testing.T) {
	arr := redactSensitiveJSONBody([]byte(`[{"apiKey":"k","keep":"ok"},["raw","strings"],{"Current-Password":"p","MAX_TOKENS":100}]`))
	s := string(arr)
	for _, secret := range []string{"\"k\"", "\"p\""} {
		if strings.Contains(s, secret) {
			t.Fatalf("array element secret leaked in %s", s)
		}
	}
	if !strings.Contains(s, `"MAX_TOKENS":100`) || !strings.Contains(s, `"keep":"ok"`) {
		t.Fatalf("non-secret values altered: %s", s)
	}
	plain := []byte("user password = nope")
	if got := redactSensitiveJSONBody(plain); string(got) != string(plain) {
		t.Fatalf("non-JSON body modified: %s", string(got))
	}
}

func TestCORSSuffixRequiresHTTPS(t *testing.T) {
	cfg := CORSConfig{AllowedHostSuffixes: []string{"example.com"}, AllowCredentials: true, AllowLocalhost: true}
	if isOriginAllowed("http://app.example.com", nil, cfg) {
		t.Fatal("http origin on allowed suffix must not be reflected")
	}
	if !isOriginAllowed("https://app.example.com", nil, cfg) {
		t.Fatal("https origin on allowed suffix should be reflected")
	}
	if !isOriginAllowed("http://localhost:3000", nil, cfg) {
		t.Fatal("localhost http origin should still be allowed")
	}
}

func TestAttachShutdownSignalCleansRegistry(t *testing.T) {
	srv := &http.Server{}
	AttachShutdownSignal(srv)
	AttachShutdownSignal(srv)
	if _, ok := serverShutdowns.Load(srv); !ok {
		t.Fatal("expected server registered in shutdown map")
	}
	ctx := srv.ConnContext(context.Background(), nil)
	ch := ShutdownFromContext(ctx)
	if ch == nil {
		t.Fatal("expected shutdown channel on connection context")
	}
	if err := srv.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, present := serverShutdowns.Load(srv)
		if !present {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("serverShutdowns entry must be deleted after shutdown")
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("expected shutdown channel closed after Shutdown")
	}
}

func TestStripSSELineBreaks(t *testing.T) {
	if got := stripSSELineBreaks("config\n\nevent: forged\rdata: bad"); strings.ContainsAny(got, "\r\n") {
		t.Fatalf("CR/LF not stripped: %q", got)
	}
}
