package litespaserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNewRefreshHandlerBodyValidation(t *testing.T) {
	srv := newTestServer("https://cdn.example", "v1.0.0", nil)
	h := NewRefreshHandler(map[string]*Server{"": srv})

	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{"empty body refreshes", "", http.StatusOK},
		{"empty JSON refreshes", "{}", http.StatusOK},
		{"malformed JSON rejected", `{"fever":`, http.StatusBadRequest},
		{"wrong field type rejected", `{"fever":123}`, http.StatusBadRequest},
		{"oversized body rejected", `{"frontend":"` + strings.Repeat("a", 1100) + `"}`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/fever/refresh/db", strings.NewReader(tc.body))
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

func TestSaveCSPConfigNilPoolReturnsError(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("SaveCSPConfig panicked on nil pool instead of returning error: %v", r)
		}
	}()
	if err := SaveCSPConfig(context.Background(), nil, "", CSPConfig{}); err == nil {
		t.Fatal("expected error on nil pool")
	}
}
