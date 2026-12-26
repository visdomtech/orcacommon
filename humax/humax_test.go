package humax

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestNormalizeSpecPath(t *testing.T) {
	cases := []struct{ in, want string }{
		{"/orcaagents/things/{id:[0-9]+}", "/orcaagents/things/{id}"},
		{"/a/{x}/{y:.*}/z", "/a/{x}/{y}/z"},
		{"/plain", "/plain"},
		{"/broken/{id:[0-9]+", "/broken/{id:[0-9]+"},
	}
	for _, tc := range cases {
		if got := NormalizeSpecPath(tc.in); got != tc.want {
			t.Errorf("NormalizeSpecPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig(APIConfig{Title: "OrcaAgents", Version: "1.0.0", BasePathPrefix: "/orcaagents"})
	if cfg.OpenAPIPath != "/orcaagents/openapi" || cfg.DocsPath != "" || cfg.SchemasPath != "" {
		t.Fatalf("unexpected paths: %+v", cfg)
	}
	if cfg.Formats["application/json"].Marshal == nil || cfg.Formats["application/problem+json"].Marshal == nil {
		t.Fatal("expected json and problem+json formats")
	}
}

func TestMethodNotAllowedHandlerConcurrentDefaultStatus(t *testing.T) {
	h := MethodNotAllowedHandler(nil, 0)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				req := httptest.NewRequest(http.MethodOptions, "http://example.test/x", nil)
				rw := httptest.NewRecorder()
				h.ServeHTTP(rw, req)
				if rw.Code != http.StatusOK {
					t.Errorf("OPTIONS status = %d, want 200", rw.Code)
					return
				}
			}
		}()
	}
	wg.Wait()

	rw := httptest.NewRecorder()
	h.ServeHTTP(rw, httptest.NewRequest(http.MethodGet, "http://example.test/x", nil))
	if rw.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", rw.Code)
	}
}
