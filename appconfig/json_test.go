package appconfig

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSubstituteParams(t *testing.T) {
	cases := []struct {
		name    string
		source  string
		params  map[string]string
		want    string
		wantErr []string
	}{
		{
			name:   "no references",
			source: `{"a":1}`,
			want:   `{"a":1}`,
		},
		{
			name:   "single string value",
			source: `{"env":"${ENV}"}`,
			params: map[string]string{"ENV": "prod"},
			want:   `{"env":"prod"}`,
		},
		{
			name:   "repeated and adjacent references",
			source: `${A}-${A}-${B}`,
			params: map[string]string{"A": "x", "B": "y"},
			want:   `x-x-y`,
		},
		{
			name:   "raw JSON object value",
			source: `{"limits":${LIMITS}}`,
			params: map[string]string{"LIMITS": `{"cpu":2}`},
			want:   `{"limits":{"cpu":2}}`,
		},
		{
			name:   "inserted value is not rescanned",
			source: `${OUTER}`,
			params: map[string]string{"OUTER": `${INNER}`},
			want:   `${INNER}`,
		},
		{
			name:   "escaped reference",
			source: `$${NAME}`,
			params: map[string]string{"NAME": "prod"},
			want:   `${NAME}`,
		},
		{
			name:   "escaped and live references",
			source: `$${NAME}-${NAME}`,
			params: map[string]string{"NAME": "prod"},
			want:   `${NAME}-prod`,
		},
		{
			name:   "escaped reference does not require parameter",
			source: `$${MISSING}`,
			params: nil,
			want:   `${MISSING}`,
		},
		{
			name:    "unterminated escaped reference",
			source:  `$${MISSING`,
			wantErr: []string{"config.json", "unterminated escaped"},
		},
		{
			name:    "undefined parameter",
			source:  `{"env":"${MISSING}"}`,
			params:  map[string]string{"ENV": "prod"},
			wantErr: []string{"config.json", "MISSING", "not defined"},
		},
		{
			name:    "unterminated reference",
			source:  `{"env":"${ENV`,
			wantErr: []string{"config.json", "unterminated"},
		},
		{
			name:    "empty parameter name",
			source:  `{"env":"${}"}`,
			wantErr: []string{"config.json", "malformed substitution parameter"},
		},
		{
			name:    "parameter name with whitespace",
			source:  `{"env":"${A B}"}`,
			wantErr: []string{"config.json", "A B", "malformed"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := substituteParams(tc.source, "config.json", tc.params)
			if len(tc.wantErr) > 0 {
				if err == nil {
					t.Fatalf("substituteParams() error = nil, want error containing %q", tc.wantErr)
				}
				for _, fragment := range tc.wantErr {
					if !strings.Contains(err.Error(), fragment) {
						t.Fatalf("substituteParams() error = %q, want fragment %q", err, fragment)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("substituteParams() error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("substituteParams() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDecodeObject(t *testing.T) {
	t.Run("object with preserved number literal", func(t *testing.T) {
		obj, err := decodeObject([]byte(`{"big":1234567890123456789,"frac":1.2500}`), "config.json")
		if err != nil {
			t.Fatalf("decodeObject() error = %v", err)
		}
		number, ok := obj["big"].(json.Number)
		if !ok {
			t.Fatalf("big value type = %T, want json.Number", obj["big"])
		}
		if got := number.String(); got != "1234567890123456789" {
			t.Fatalf("big literal = %q, want %q", got, "1234567890123456789")
		}
		frac, ok := obj["frac"].(json.Number)
		if !ok || frac.String() != "1.2500" {
			t.Fatalf("frac = %#v, want json.Number(1.2500)", obj["frac"])
		}
	})

	errorCases := []struct {
		name    string
		source  string
		wantErr []string
	}{
		{
			name:    "non-object root",
			source:  `[1,2]`,
			wantErr: []string{"config.json", "root value must be a JSON object", "array"},
		},
		{
			name:    "string root",
			source:  `"text"`,
			wantErr: []string{"config.json", "string"},
		},
		{
			name:    "empty document",
			source:  `  `,
			wantErr: []string{"config.json", "decode JSON"},
		},
		{
			name:    "trailing value",
			source:  `{"a":1} {"b":2}`,
			wantErr: []string{"config.json", "trailing JSON value"},
		},
		{
			name:    "trailing garbage",
			source:  `{"a":1} }`,
			wantErr: []string{"config.json", "trailing data"},
		},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeObject([]byte(tc.source), "config.json")
			if err == nil {
				t.Fatalf("decodeObject() error = nil, want error")
			}
			for _, fragment := range tc.wantErr {
				if !strings.Contains(err.Error(), fragment) {
					t.Fatalf("decodeObject() error = %q, want fragment %q", err, fragment)
				}
			}
		})
	}
}

func TestMergeInto(t *testing.T) {
	t.Run("nested objects merge and non-objects replace", func(t *testing.T) {
		base := map[string]any{
			"keep":   "base",
			"scalar": "base",
			"array":  []any{json.Number("1"), json.Number("2")},
			"null":   json.Number("1"),
			"object": map[string]any{
				"kept":    "base",
				"scalar":  "base",
				"nested":  map[string]any{"a": "base", "b": "base"},
				"array":   []any{"base"},
				"replace": map[string]any{"x": "base"},
			},
		}
		overlay := map[string]any{
			"scalar": "overlay",
			"array":  []any{"replaced"},
			"null":   nil,
			"object": map[string]any{
				"scalar":  "overlay",
				"nested":  map[string]any{"b": "overlay", "c": "overlay"},
				"array":   []any{"overlay"},
				"replace": "now-a-scalar",
				"added":   true,
			},
			"new": "added",
		}

		mergeInto(base, overlay)

		if base["keep"] != "base" {
			t.Fatalf("keep = %v, want base", base["keep"])
		}
		if base["scalar"] != "overlay" {
			t.Fatalf("scalar = %v, want overlay", base["scalar"])
		}
		if got := base["array"].([]any); len(got) != 1 || got[0] != "replaced" {
			t.Fatalf("array = %#v, want [replaced]", base["array"])
		}
		if base["null"] != nil {
			t.Fatalf("null = %v, want nil", base["null"])
		}
		if base["new"] != "added" {
			t.Fatalf("new = %v, want added", base["new"])
		}

		object := base["object"].(map[string]any)
		if object["kept"] != "base" {
			t.Fatalf("object.kept = %v, want base", object["kept"])
		}
		if object["scalar"] != "overlay" {
			t.Fatalf("object.scalar = %v, want overlay", object["scalar"])
		}
		if object["replace"] != "now-a-scalar" {
			t.Fatalf("object.replace = %v, want now-a-scalar", object["replace"])
		}
		if object["added"] != true {
			t.Fatalf("object.added = %v, want true", object["added"])
		}
		nested := object["nested"].(map[string]any)
		if nested["a"] != "base" || nested["b"] != "overlay" || nested["c"] != "overlay" {
			t.Fatalf("object.nested = %#v, want a=base b=overlay c=overlay", nested)
		}
		if got := object["array"].([]any); len(got) != 1 || got[0] != "overlay" {
			t.Fatalf("object.array = %#v, want [overlay]", object["array"])
		}
	})

	t.Run("scalar base is replaced by overlay object", func(t *testing.T) {
		base := map[string]any{"key": "scalar"}
		mergeInto(base, map[string]any{"key": map[string]any{"a": "b"}})
		object, ok := base["key"].(map[string]any)
		if !ok || object["a"] != "b" {
			t.Fatalf("key = %#v, want object{a:b}", base["key"])
		}
	})
}
