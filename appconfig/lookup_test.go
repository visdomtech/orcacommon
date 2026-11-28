package appconfig

import (
	"context"
	"errors"
	"testing"
)

func newTestConfig(t *testing.T, source string) *Config {
	t.Helper()
	root, err := decodeObject([]byte(source), "test.json")
	if err != nil {
		t.Fatalf("decodeObject() error = %v", err)
	}
	return &Config{root: root}
}

func TestLookupScalars(t *testing.T) {
	cfg := newTestConfig(t, `{
		"text": "hello",
		"empty": "",
		"int": 42,
		"frac": 1.2500,
		"big": 1234567890123456789,
		"yes": true,
		"no": false,
		"nested": {"level": {"value": "deep"}},
		"spaced key": "spaced"
	}`)

	cases := []struct {
		path string
		want string
	}{
		{"text", "hello"},
		{"empty", ""},
		{"int", "42"},
		{"frac", "1.2500"},
		{"big", "1234567890123456789"},
		{"yes", "true"},
		{"no", "false"},
		{"nested.level.value", "deep"},
		{"spaced key", "spaced"},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			got, err := cfg.Lookup(context.Background(), tc.path)
			if err != nil {
				t.Fatalf("Lookup(%q) error = %v", tc.path, err)
			}
			if got != tc.want {
				t.Fatalf("Lookup(%q) = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}

func TestLookupErrors(t *testing.T) {
	cfg := newTestConfig(t, `{
		"null": null,
		"object": {"a": "b"},
		"array": ["a"],
		"scalar": "text",
		"nested": {"null": null}
	}`)

	cases := []struct {
		name     string
		path     string
		wantSent error
	}{
		{"missing", "missing", ErrNotFound},
		{"null value", "null", ErrNull},
		{"nested null", "nested.null", ErrNull},
		{"object value", "object", ErrType},
		{"array value", "array", ErrType},
		{"through scalar", "scalar.child", ErrNotFound},
		{"through null", "nested.null.child", ErrNotFound},
		{"empty path", "", ErrNotFound},
		{"empty segment", "nested..null", ErrNotFound},
		{"leading separator", ".null", ErrNotFound},
		{"trailing separator", "null.", ErrNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := cfg.Lookup(context.Background(), tc.path)
			if err == nil {
				t.Fatalf("Lookup(%q) error = nil, want %v", tc.path, tc.wantSent)
			}
			if !errors.Is(err, tc.wantSent) {
				t.Fatalf("Lookup(%q) error = %v, want errors.Is(_, %v)", tc.path, err, tc.wantSent)
			}
		})
	}
}

func TestLookupAfterClose(t *testing.T) {
	cfg := newTestConfig(t, `{"a":"b"}`)
	if err := cfg.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if _, err := cfg.Lookup(context.Background(), "a"); !errors.Is(err, ErrClosed) {
		t.Fatalf("Lookup() error = %v, want ErrClosed", err)
	}
	if _, err := cfg.LookupList(context.Background(), "a"); !errors.Is(err, ErrClosed) {
		t.Fatalf("LookupList() error = %v, want ErrClosed", err)
	}
	if err := cfg.Close(); err != nil {
		t.Fatalf("second Close() error = %v, want nil", err)
	}
}

func TestLookupList(t *testing.T) {
	cfg := newTestConfig(t, `{
		"list": ["a", "b"],
		"empty": [],
		"nested": {"list": ["x"]},
		"numbers": [1, 2],
		"mixed": ["a", 1],
		"nulls": ["a", null],
		"scalar": "not-a-list",
		"null": null
	}`)

	t.Run("string list", func(t *testing.T) {
		got, err := cfg.LookupList(context.Background(), "list")
		if err != nil {
			t.Fatalf("LookupList() error = %v", err)
		}
		if len(got) != 2 || got[0] != "a" || got[1] != "b" {
			t.Fatalf("LookupList() = %#v, want [a b]", got)
		}
		got[0] = "mutated"
		again, err := cfg.LookupList(context.Background(), "list")
		if err != nil {
			t.Fatalf("second LookupList() error = %v", err)
		}
		if again[0] != "a" {
			t.Fatalf("LookupList() returned shared storage: %#v", again)
		}
	})

	t.Run("empty list", func(t *testing.T) {
		got, err := cfg.LookupList(context.Background(), "empty")
		if err != nil {
			t.Fatalf("LookupList() error = %v", err)
		}
		if got == nil || len(got) != 0 {
			t.Fatalf("LookupList() = %#v, want empty non-nil slice", got)
		}
	})

	t.Run("nested list", func(t *testing.T) {
		got, err := cfg.LookupList(context.Background(), "nested.list")
		if err != nil {
			t.Fatalf("LookupList() error = %v", err)
		}
		if len(got) != 1 || got[0] != "x" {
			t.Fatalf("LookupList() = %#v, want [x]", got)
		}
	})

	errorCases := []struct {
		name     string
		path     string
		wantSent error
	}{
		{"numbers", "numbers", ErrType},
		{"mixed", "mixed", ErrType},
		{"null element", "nulls", ErrType},
		{"scalar", "scalar", ErrType},
		{"null", "null", ErrNull},
		{"missing", "missing", ErrNotFound},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := cfg.LookupList(context.Background(), tc.path)
			if err == nil {
				t.Fatalf("LookupList(%q) error = nil, want %v", tc.path, tc.wantSent)
			}
			if !errors.Is(err, tc.wantSent) {
				t.Fatalf("LookupList(%q) error = %v, want errors.Is(_, %v)", tc.path, err, tc.wantSent)
			}
		})
	}
}
