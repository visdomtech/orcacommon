package appconfig

import (
	"context"
	"strings"
	"testing"
)

func TestParseReference(t *testing.T) {
	cases := []struct {
		raw      string
		wantKind resolverKind
		wantRef  string
	}{
		{raw: "plain text", wantKind: resolverRaw},
		{raw: "http://example.com/a", wantKind: resolverRaw},
		{raw: "ENV:HOME", wantKind: resolverEnv, wantRef: "HOME"},
		{raw: "env:HOME", wantKind: resolverEnv, wantRef: "HOME"},
		{raw: " Env : HOME ", wantKind: resolverEnv, wantRef: "HOME"},
		{raw: "GCPSECRET:my-secret/v1", wantKind: resolverGCPSecret, wantRef: "my-secret/v1"},
		{raw: "gcpsecret:my-secret/v1", wantKind: resolverGCPSecret, wantRef: "my-secret/v1"},
		{raw: "GCPSECRETJSON:my-secret/v1/field", wantKind: resolverGCPSecretJSON, wantRef: "my-secret/v1/field"},
		{raw: "GCPSECRET:", wantKind: resolverGCPSecret, wantRef: ""},
		{raw: "ENV:A:B", wantKind: resolverEnv, wantRef: "A:B"},
		{raw: ":ENV", wantKind: resolverRaw},
		{raw: "unknown:thing", wantKind: resolverRaw},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			kind, ref := parseReference(tc.raw)
			if kind != tc.wantKind || ref != tc.wantRef {
				t.Fatalf("parseReference(%q) = (%v, %q), want (%v, %q)", tc.raw, kind, ref, tc.wantKind, tc.wantRef)
			}
		})
	}
}

func TestLookupUnknownPrefixReturnsRaw(t *testing.T) {
	cfg := newTestConfig(t, `{"url": "http://example.com/a", "unknown": "bogus:ref", "plain": "text"}`)
	for _, path := range []string{"url", "unknown", "plain"} {
		got, err := cfg.Lookup(context.Background(), path)
		if err != nil {
			t.Fatalf("Lookup(%q) error = %v", path, err)
		}
		want := cfg.root[path].(string)
		if got != want {
			t.Fatalf("Lookup(%q) = %q, want raw %q", path, got, want)
		}
	}
}

func TestLookupMalformedEnvReference(t *testing.T) {
	cfg := newTestConfig(t, `{"empty": "ENV:", "spaced": "ENV: A B "}`)
	cases := []struct {
		path     string
		fragment string
	}{
		{path: "empty", fragment: "empty variable name"},
		{path: "spaced", fragment: "whitespace"},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			_, err := cfg.Lookup(context.Background(), tc.path)
			if err == nil {
				t.Fatalf("Lookup(%q) error = nil, want malformed reference error", tc.path)
			}
			if !strings.Contains(err.Error(), tc.fragment) {
				t.Fatalf("Lookup(%q) error = %q, want fragment %q", tc.path, err, tc.fragment)
			}
		})
	}
}
