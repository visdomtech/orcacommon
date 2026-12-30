package appsession

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCookieTokenUnexpired(t *testing.T) {
	makeJWT := func(exp int64) string {
		b, _ := json.Marshal(map[string]any{"exp": exp})
		return "h." + base64.RawURLEncoding.EncodeToString(b) + ".s"
	}
	now := time.Now()
	if !cookieTokenUnexpired(makeJWT(now.Add(time.Minute).Unix()), now) {
		t.Fatal("future exp should be unexpired")
	}
	if cookieTokenUnexpired(makeJWT(now.Add(-time.Minute).Unix()), now) {
		t.Fatal("past exp should be expired")
	}
	if cookieTokenUnexpired("opaque", now) {
		t.Fatal("non-JWT value must not count as unexpired")
	}
}

func TestClearSessionCookiesHostOnly(t *testing.T) {
	w := httptest.NewRecorder()
	clearSessionCookies(w, true)
	cookies := w.Result().Cookies()
	if len(cookies) != 2 {
		t.Fatalf("got %d cookies, want 2", len(cookies))
	}
	for _, c := range cookies {
		if c.Domain != "" || c.MaxAge != -1 || !c.HttpOnly || !c.Secure || c.Path != "/" {
			t.Fatalf("unexpected cookie: %+v", c)
		}
	}
}

func TestRequireBrowserSessionOrRedirect(t *testing.T) {
	exp := time.Now().Add(time.Hour).Unix()
	b, _ := json.Marshal(map[string]any{"exp": exp})
	tok := "h." + base64.RawURLEncoding.EncodeToString(b) + ".s"
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })

	h := RequireBrowserSessionOrRedirect("accounts.example.com", next)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://app.example.com/ng/reports?a=1", nil))
	if w.Code != http.StatusFound || w.Header().Get("Location") == "" {
		t.Fatalf("expected 302, got %d", w.Code)
	}

	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "https://app.example.com/ng/reports", nil)
	req.AddCookie(&http.Cookie{Name: "r", Value: tok})
	h.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected passthrough with r cookie, got %d", w.Code)
	}
}
