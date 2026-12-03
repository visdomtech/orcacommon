package appconfig

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestParseReference(t *testing.T) {
	cases := []struct {
		raw  string
		want reference
	}{
		{raw: "plain text", want: reference{kind: resolverRaw}},
		{raw: "http://example.com/a", want: reference{kind: resolverRaw}},
		{raw: "ENV:HOME", want: reference{kind: resolverEnv, path: "HOME"}},
		{raw: "env:HOME", want: reference{kind: resolverEnv, path: "HOME"}},
		{raw: " Env : HOME ", want: reference{kind: resolverEnv, path: "HOME"}},
		{raw: "ENV:PORT=8080", want: reference{kind: resolverEnv, path: "PORT", fallback: "8080", hasFallback: true}},
		{raw: "ENV:PORT=", want: reference{kind: resolverEnv, path: "PORT", hasFallback: true}},
		{raw: "ENV:TIMEOUT=30s ", want: reference{kind: resolverEnv, path: "TIMEOUT", fallback: "30s", hasFallback: true}},
		{raw: "ENV:DSN=postgres://u:p@h/db?sslmode=disable", want: reference{kind: resolverEnv, path: "DSN", fallback: "postgres://u:p@h/db?sslmode=disable", hasFallback: true}},
		{raw: "ENV:A:B", want: reference{kind: resolverEnv, path: "A:B"}},
		{raw: "ENV:A:B=3", want: reference{kind: resolverEnv, path: "A:B", fallback: "3", hasFallback: true}},
		{raw: "GCPSECRET:my-secret/v1", want: reference{kind: resolverGCPSecret, path: "my-secret/v1"}},
		{raw: "GCPSECRET:my-secret/v1=x", want: reference{kind: resolverGCPSecret, path: "my-secret/v1=x"}},
		{raw: "gcpsecretjson:my-secret/v1/field", want: reference{kind: resolverGCPSecretJSON, path: "my-secret/v1/field"}},
		{raw: "GCPSECRET:", want: reference{kind: resolverGCPSecret}},
		{raw: ":ENV", want: reference{kind: resolverRaw}},
		{raw: "unknown:thing", want: reference{kind: resolverRaw}},
		{raw: "unknown:thing=3", want: reference{kind: resolverRaw}},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			if got := parseReference(tc.raw); got != tc.want {
				t.Fatalf("parseReference(%q) = %+v, want %+v", tc.raw, got, tc.want)
			}
		})
	}
}

// unsetEnv removes a variable for one test and restores the prior value after.
func unsetEnv(t *testing.T, name string) {
	t.Helper()
	t.Setenv(name, "")
	if err := os.Unsetenv(name); err != nil {
		t.Fatalf("os.Unsetenv(%q) error = %v", name, err)
	}
}

func TestLookupEnvFallback(t *testing.T) {
	cfg := newTestConfig(t, `{
		"port": "ENV:APPCONFIG_TEST_PORT=8080",
		"empty": "ENV:APPCONFIG_TEST_EMPTY=",
		"required": "ENV:APPCONFIG_TEST_REQUIRED"
	}`)

	t.Run("unset uses fallback", func(t *testing.T) {
		unsetEnv(t, "APPCONFIG_TEST_PORT")
		got, err := cfg.Lookup(context.Background(), "port")
		if err != nil {
			t.Fatalf("Lookup(port) error = %v", err)
		}
		if got != "8080" {
			t.Fatalf("Lookup(port) = %q, want 8080", got)
		}
	})

	t.Run("set value wins", func(t *testing.T) {
		t.Setenv("APPCONFIG_TEST_PORT", "9090")
		got, err := cfg.Lookup(context.Background(), "port")
		if err != nil {
			t.Fatalf("Lookup(port) error = %v", err)
		}
		if got != "9090" {
			t.Fatalf("Lookup(port) = %q, want 9090", got)
		}
	})

	t.Run("set empty value wins", func(t *testing.T) {
		t.Setenv("APPCONFIG_TEST_PORT", "")
		got, err := cfg.Lookup(context.Background(), "port")
		if err != nil {
			t.Fatalf("Lookup(port) error = %v", err)
		}
		if got != "" {
			t.Fatalf("Lookup(port) = %q, want empty", got)
		}
	})

	t.Run("unset empty fallback returns empty", func(t *testing.T) {
		unsetEnv(t, "APPCONFIG_TEST_EMPTY")
		got, err := cfg.Lookup(context.Background(), "empty")
		if err != nil {
			t.Fatalf("Lookup(empty) error = %v", err)
		}
		if got != "" {
			t.Fatalf("Lookup(empty) = %q, want empty", got)
		}
	})

	t.Run("unset without fallback reports ErrNotFound", func(t *testing.T) {
		unsetEnv(t, "APPCONFIG_TEST_REQUIRED")
		_, err := cfg.Lookup(context.Background(), "required")
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("Lookup(required) error = %v, want ErrNotFound", err)
		}
	})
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
	cfg := newTestConfig(t, `{"empty": "ENV:", "spaced": "ENV: A B ", "fallback_empty": "ENV:=30s"}`)
	cases := []struct {
		path     string
		fragment string
	}{
		{path: "empty", fragment: "empty variable name"},
		{path: "spaced", fragment: "whitespace"},
		{path: "fallback_empty", fragment: "empty variable name"},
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
