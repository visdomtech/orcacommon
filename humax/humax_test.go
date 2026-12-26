package humax

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/gorilla/mux"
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

type mwTestOut struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

func TestRegisterOpMiddlewareKeyMismatchPanics(t *testing.T) {
	passThrough := func(next http.Handler) http.Handler { return next }

	for _, tc := range []struct {
		name   string
		apiKey string
		opKey  string
	}{
		{"custom API key with default RegisterOp key", "custom-key", ""},
		{"default API key with custom RegisterOp key", "", "custom-key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("expected panic on MiddlewareKey mismatch, got none")
				}
			}()
			router := mux.NewRouter()
			api := NewAPI(router, APIConfig{Title: "t", Version: "1.0.0", BasePathPrefix: "/api", MiddlewareKey: tc.apiKey})
			RegisterOp(api, huma.Operation{OperationID: "mw-mismatch", Method: http.MethodGet, Path: "/api/mw"}, OpDefaults{
				MiddlewareKey: tc.opKey,
				Middleware:    []mux.MiddlewareFunc{passThrough},
			}, func(ctx context.Context, in *struct{}) (*mwTestOut, error) {
				return &mwTestOut{}, nil
			})
			router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/mw", nil))
		})
	}
}

func TestRegisterOpMiddlewareAppliesWithMatchingKey(t *testing.T) {
	called := false
	mw := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
			next.ServeHTTP(w, r)
		})
	}
	router := mux.NewRouter()
	api := NewAPI(router, APIConfig{Title: "t", Version: "1.0.0", BasePathPrefix: "/api", MiddlewareKey: "custom-key"})
	RegisterOp(api, huma.Operation{OperationID: "mw-match", Method: http.MethodGet, Path: "/api/mw"}, OpDefaults{
		MiddlewareKey: "custom-key",
		Middleware:    []mux.MiddlewareFunc{mw},
	}, func(ctx context.Context, in *struct{}) (*mwTestOut, error) {
		return &mwTestOut{}, nil
	})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/mw", nil))
	if rec.Code != http.StatusOK || !called {
		t.Fatalf("expected middleware to run with 200 status, got status=%d called=%v", rec.Code, called)
	}
}
