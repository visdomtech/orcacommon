package authn

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func makeRawJWT(t *testing.T, payload map[string]any) string {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return "eyJhbGciOiJIUzI1NiJ9." + base64.RawURLEncoding.EncodeToString(b) + ".sig"
}

func validPayload() map[string]any {
	return map[string]any{
		"ws":    "ws-1",
		"sub":   "user-1",
		"email": "a@b.com",
		"exp":   time.Now().Add(time.Hour).Unix(),
	}
}

func TestAudienceStringsUnmarshal(t *testing.T) {
	var single, multi struct {
		Aud AudienceStrings `json:"aud"`
	}
	if err := json.Unmarshal([]byte(`{"aud":"API"}`), &single); err != nil {
		t.Fatal(err)
	}
	if len(single.Aud) != 1 || single.Aud[0] != "API" {
		t.Fatalf("scalar aud = %v", single.Aud)
	}
	if err := json.Unmarshal([]byte(`{"aud":["API","https://example.com/mcp"]}`), &multi); err != nil {
		t.Fatal(err)
	}
	if len(multi.Aud) != 2 {
		t.Fatalf("array aud = %v", multi.Aud)
	}
}

func TestParseUnverifiedClaims(t *testing.T) {
	tok := makeRawJWT(t, validPayload())
	c, err := ParseUnverifiedClaims(tok)
	if err != nil || c.WorkspaceID != "ws-1" {
		t.Fatalf("valid token: c=%+v err=%v", c, err)
	}

	// Cookie string with s= works; xs= must NOT match.
	cookieStr := "foo=1; s=" + tok + "; xs=" + tok + "tamper"
	if c, err := ParseUnverifiedClaims(cookieStr); err != nil || c.Subject != "user-1" {
		t.Fatalf("cookie-wrapped: %v", err)
	}
	xsOnly := "xs=" + tok
	if _, err := ParseUnverifiedClaims(xsOnly); err == nil {
		t.Fatal("xs= cookie must not be parsed as session cookie")
	}

	// Missing exp must fail even if other claims present.
	p := validPayload()
	delete(p, "exp")
	if _, err := ParseUnverifiedClaims(makeRawJWT(t, p)); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("missing exp err = %v, want ErrInvalidToken", err)
	}

	// Expired token returns ErrExpiredToken.
	p = validPayload()
	p["exp"] = time.Now().Add(-time.Minute).Unix()
	if _, err := ParseUnverifiedClaims(makeRawJWT(t, p)); !errors.Is(err, ErrExpiredToken) {
		t.Fatalf("expired err = %v, want ErrExpiredToken", err)
	}

	// Instance/shard claim aliases cross-populate in both directions.
	p = validPayload()
	p["inst"] = "1000"
	c, err = ParseUnverifiedClaims(makeRawJWT(t, p))
	if err != nil || c.InstanceID != "1000" || c.ShardID != "1000" {
		t.Fatalf("inst-only: c=%+v err=%v", c, err)
	}
	p = validPayload()
	p["sh"] = "1000"
	c, err = ParseUnverifiedClaims(makeRawJWT(t, p))
	if err != nil || c.InstanceID != "1000" || c.ShardID != "1000" {
		t.Fatalf("sh-only: c=%+v err=%v", c, err)
	}

	// Missing email reports (email) key, not (em).
	p = validPayload()
	delete(p, "email")
	_, err = ParseUnverifiedClaims(makeRawJWT(t, p))
	if !errors.Is(err, ErrInvalidToken) || !strings.Contains(err.Error(), "missing email (email)") {
		t.Fatalf("missing email err = %v", err)
	}
}

func TestExtractors(t *testing.T) {
	r, _ := http.NewRequest("GET", "http://example.test/", nil)
	r.Header.Set("Authorization", "bearer abc123")
	if got := ExtractBearerToken(r); got != "abc123" {
		t.Fatalf("ExtractBearerToken = %q", got)
	}
	r.Header.Set("Cookie", "xs=wrong; s=right; r=refresh")
	if got := ExtractSessionToken(r, SessionCookieName); got != "right" {
		t.Fatalf("ExtractSessionToken = %q", got)
	}
	if got := ExtractCookieValue("xs=wrong; s=right", "s"); got != "right" {
		t.Fatalf("ExtractCookieValue = %q", got)
	}
}

func TestMatchPathPrefixAndScope(t *testing.T) {
	if p, ok := MatchPathPrefix("/mcp/v1", []string{"/mcp/"}); !ok || p != "/mcp/" {
		t.Fatalf("MatchPathPrefix = %q, %v", p, ok)
	}
	if _, ok := MatchPathPrefix("/mcp2", []string{"/mcp"}); ok {
		t.Fatal("segment boundary violated")
	}
	c := &Claims{Scope: "mcp:access openid", RoleNames: []string{RoleSystemAdmin}}
	if !c.HasScope("mcp:access") || c.HasScope("admin") || !c.IsAdmin() {
		t.Fatal("scope or admin check failed")
	}
}
