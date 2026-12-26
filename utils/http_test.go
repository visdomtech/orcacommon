package utils

import (
	"errors"
	"net/netip"
	"strings"
	"testing"
)

func TestValidateBaseURL(t *testing.T) {
	got, err := ValidateBaseURL("HTTPS://Example.com:8443/base/")
	if err != nil || got != "https://Example.com:8443/base" {
		t.Fatalf("ValidateBaseURL = %q, %v", got, err)
	}
	for _, bad := range []string{"ftp://example.com", "example.com", "https:///x", "https://u:p@example.com", "https://example.com?q=1", "https://example.com#frag", "://bad"} {
		if _, err := ValidateBaseURL(bad); err == nil {
			t.Errorf("ValidateBaseURL(%q) expected error", bad)
		}
	}
}

func TestReadBounded(t *testing.T) {
	b, err := ReadBounded(strings.NewReader("12345"), 5)
	if err != nil || string(b) != "12345" {
		t.Fatalf("exact limit: %q, %v", b, err)
	}
	_, err = ReadBounded(strings.NewReader("123456"), 5)
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("over limit error = %v, want ErrResponseTooLarge", err)
	}
}

func TestIsPublicIP(t *testing.T) {
	cases := map[string]bool{
		"8.8.8.8": true, "1.1.1.1": true, "2606:4700:4700::1111": true,
		"127.0.0.1": false, "::ffff:127.0.0.1": false, "10.1.2.3": false, "::ffff:10.1.2.3": false,
		"172.16.0.1": false, "192.168.1.1": false, "169.254.169.254": false, "100.64.0.1": false,
		"192.0.2.10": false, "198.18.0.1": false, "198.51.100.1": false, "203.0.113.1": false,
		"224.0.0.1": false, "fc00::1": false, "fe80::1": false, "64:ff9b::a00:1": false,
		"64:ff9b:1::1": false, "100::1": false, "2001:db8::1": false, "3fff::1": false,
	}
	for raw, want := range cases {
		if got := IsPublicIP(netip.MustParseAddr(raw)); got != want {
			t.Errorf("IsPublicIP(%s) = %v, want %v", raw, got, want)
		}
	}
}
