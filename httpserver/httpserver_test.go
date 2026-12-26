package httpserver

import (
	"io"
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
