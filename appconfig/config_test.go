package appconfig

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/fstest"
)

func TestLoadAndLookup(t *testing.T) {
	fsys := fstest.MapFS{
		"app.default.json": &fstest.MapFile{Data: []byte(
			`{"host":"base","nested":{"a":"base","b":"base"},"array":["a"],"build":"${BUILD}","null":null}`,
		)},
		"app.prod.json": &fstest.MapFile{Data: []byte(
			`{"host":"prod","nested":{"b":"prod","c":"prod"},"array":["b"],"null":null}`,
		)},
	}

	cfg, err := Load(fsys, Options{
		Environment:   "prod",
		Substitutions: map[string]string{"BUILD": "1.0"},
	})
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if got, err := cfg.Lookup(context.Background(), "host"); err != nil || got != "prod" {
		t.Fatalf("Lookup(host) = %q, %v; want prod, nil", got, err)
	}
	if got, err := cfg.Lookup(context.Background(), "nested.a"); err != nil || got != "base" {
		t.Fatalf("Lookup(nested.a) = %q, %v; want base, nil", got, err)
	}
	if got, err := cfg.Lookup(context.Background(), "nested.b"); err != nil || got != "prod" {
		t.Fatalf("Lookup(nested.b) = %q, %v; want prod, nil", got, err)
	}
	if got, err := cfg.Lookup(context.Background(), "nested.c"); err != nil || got != "prod" {
		t.Fatalf("Lookup(nested.c) = %q, %v; want prod, nil", got, err)
	}
	if got, err := cfg.LookupList(context.Background(), "array"); err != nil || len(got) != 1 || got[0] != "b" {
		t.Fatalf("LookupList(array) = %#v, %v; want [b], nil", got, err)
	}
	if got, err := cfg.Lookup(context.Background(), "build"); err != nil || got != "1.0" {
		t.Fatalf("Lookup(build) = %q, %v; want 1.0, nil", got, err)
	}
	if _, err := cfg.Lookup(context.Background(), "null"); !errors.Is(err, ErrNull) {
		t.Fatalf("Lookup(null) error = %v, want ErrNull", err)
	}

	if err := cfg.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if _, err := cfg.Lookup(context.Background(), "host"); !errors.Is(err, ErrClosed) {
		t.Fatalf("Lookup() after Close error = %v, want ErrClosed", err)
	}
	if err := cfg.Close(); err != nil {
		t.Fatalf("second Close() error = %v, want nil", err)
	}
}

func TestLoadErrors(t *testing.T) {
	validFS := fstest.MapFS{
		"app.default.json": &fstest.MapFile{Data: []byte(`{"a":"b"}`)},
	}

	t.Run("missing base file", func(t *testing.T) {
		_, err := Load(fstest.MapFS{}, Options{})
		if err == nil || !strings.Contains(err.Error(), "app.default.json") {
			t.Fatalf("Load() error = %v, want app.default.json context", err)
		}
	})

	t.Run("missing overlay file", func(t *testing.T) {
		_, err := Load(validFS, Options{Environment: "prod"})
		if err == nil || !strings.Contains(err.Error(), "app.prod.json") {
			t.Fatalf("Load() error = %v, want app.prod.json context", err)
		}
	})

	t.Run("invalid environment", func(t *testing.T) {
		_, err := Load(validFS, Options{Environment: "../prod"})
		if err == nil || !strings.Contains(err.Error(), "path separators") {
			t.Fatalf("Load() error = %v, want path separator error", err)
		}
	})

	t.Run("undefined substitution", func(t *testing.T) {
		fsys := fstest.MapFS{
			"app.default.json": &fstest.MapFile{Data: []byte(`{"a":"${MISSING}"}`)},
		}
		_, err := Load(fsys, Options{})
		if err == nil || !strings.Contains(err.Error(), "MISSING") {
			t.Fatalf("Load() error = %v, want MISSING context", err)
		}
	})

	t.Run("invalid GCP project id", func(t *testing.T) {
		_, err := Load(validFS, Options{GCPProjectID: "pro/ject"})
		if err == nil || !strings.Contains(err.Error(), "invalid GCPProjectID") {
			t.Fatalf("Load() error = %v, want invalid GCPProjectID context", err)
		}
	})

	t.Run("disabled GCP ignores project id shape", func(t *testing.T) {
		cfg, err := Load(validFS, Options{GCPProjectID: "pro/ject", DisableGCPSecrets: true})
		if err != nil {
			t.Fatalf("Load() error = %v, want nil", err)
		}
		if err := cfg.Close(); err != nil {
			t.Fatalf("Close() error = %v", err)
		}
	})
}

func TestValidateEnvironment(t *testing.T) {
	valid := []string{"prod", "prod.us", "prod-1", "prod 1"}
	for _, environment := range valid {
		t.Run("valid "+environment, func(t *testing.T) {
			if err := validateEnvironment(environment); err != nil {
				t.Fatalf("validateEnvironment(%q) error = %v", environment, err)
			}
		})
	}

	invalid := []struct {
		name        string
		environment string
		fragment    string
	}{
		{name: "separator", environment: "prod/us", fragment: "path separators"},
		{name: "backslash", environment: `prod\us`, fragment: "path separators"},
		{name: "dot", environment: ".", fragment: "valid path element"},
		{name: "dot dot", environment: "..", fragment: "valid path element"},
		{name: "control", environment: "prod\x01", fragment: "control characters"},
		{name: "invalid utf8", environment: "prod\xff", fragment: "UTF-8"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			err := validateEnvironment(tc.environment)
			if err == nil {
				t.Fatalf("validateEnvironment(%q) error = nil, want error", tc.environment)
			}
			if !strings.Contains(err.Error(), tc.fragment) {
				t.Fatalf("validateEnvironment(%q) error = %q, want fragment %q", tc.environment, err, tc.fragment)
			}
		})
	}
}
