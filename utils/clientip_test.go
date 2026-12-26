package utils

import (
	"net/http/httptest"
	"testing"
)

func TestClientIPResolver(t *testing.T) {
	r, err := NewClientIPResolver([]string{"10.0.0.0/8", "127.0.0.0/8", "2001:db8::/32"})
	if err != nil {
		t.Fatalf("NewClientIPResolver: %v", err)
	}
	ip := func(remote, xff, real string) string {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = remote
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		if real != "" {
			req.Header.Set("X-Real-IP", real)
		}
		return r.ClientIP(req)
	}
	if got := ip("203.0.113.9:443", "1.2.3.4", "5.6.7.8"); got != "203.0.113.9" {
		t.Errorf("untrusted peer: got %s", got)
	}
	if got := ip("[::ffff:10.0.0.5]:1234", "1.2.3.4, 10.1.0.1", ""); got != "1.2.3.4" {
		t.Errorf("v4-mapped trusted peer walk: got %s", got)
	}
	if got := ip("10.0.0.5:1234", "garbage", "198.51.100.7"); got != "10.0.0.5" {
		t.Errorf("malformed XFF must NOT fall back to X-Real-IP: got %s", got)
	}
	if got := ip("10.0.0.5:1234", "", "198.51.100.7"); got != "198.51.100.7" {
		t.Errorf("X-Real-IP when XFF absent: got %s", got)
	}
	if got := ip("10.0.0.5:1234", "garbage, 198.51.100.10", ""); got != "198.51.100.10" {
		t.Errorf("rightmost untrusted wins: got %s", got)
	}
}
