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
	clearSessionCookies(w, "app.example.com:443", true)
	cookies := w.Result().Cookies()
	if len(cookies) != 4 {
		t.Fatalf("got %d cookies, want 4 (2 domain-clears + 2 host-only)", len(cookies))
	}
	for _, c := range cookies {
		if c.MaxAge != -1 || !c.HttpOnly || !c.Secure || c.Path != "/" || c.Value != "" {
			t.Fatalf("unexpected cookie: %+v", c)
		}
	}
}

func TestSetSessionCookiesExpiresDomainVariants(t *testing.T) {
	w := httptest.NewRecorder()
	until := time.Now().Add(time.Hour)
	setSessionCookies(w, "app.example.com", "at", until, "rt", until.Add(time.Hour), true)
	cookies := w.Result().Cookies()
	if len(cookies) != 4 {
		t.Fatalf("got %d cookies, want 4", len(cookies))
	}
	var hostOnlyTokens int
	for _, c := range cookies {
		if c.Value == "" {
			if c.Domain != "app.example.com" || c.MaxAge != -1 {
				t.Fatalf("expected domain-clear cookie, got %+v", c)
			}
			continue
		}
		if c.Domain != "" {
			t.Fatalf("token cookie must be host-only, got Domain=%q", c.Domain)
		}
		hostOnlyTokens++
	}
	if hostOnlyTokens != 2 {
		t.Fatalf("hostOnlyTokens = %d, want 2", hostOnlyTokens)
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
