package appconfig

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/visdomtech/orcacommon/lazy"
)

func TestParseGCPReference(t *testing.T) {
	valid := []struct {
		name      string
		kind      resolverKind
		reference string
		wantID    string
		wantVer   string
		wantField string
	}{
		{name: "secret", kind: resolverGCPSecret, reference: "my-secret/v1", wantID: "my-secret", wantVer: "1"},
		{name: "secret with numeric version", kind: resolverGCPSecret, reference: "my-secret/7", wantID: "my-secret", wantVer: "7"},
		{name: "secret with uppercase v version", kind: resolverGCPSecret, reference: "my-secret/V2", wantID: "my-secret", wantVer: "2"},
		{name: "secret with spaces", kind: resolverGCPSecret, reference: " my-secret / latest ", wantID: "my-secret", wantVer: "latest"},
		{name: "json secret", kind: resolverGCPSecretJSON, reference: "my-secret/2/clientId", wantID: "my-secret", wantVer: "2", wantField: "clientId"},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			id, version, field, err := parseGCPReference(tc.kind, tc.reference)
			if err != nil {
				t.Fatalf("parseGCPReference() error = %v", err)
			}
			if id != tc.wantID || version != tc.wantVer || field != tc.wantField {
				t.Fatalf("parseGCPReference() = (%q, %q, %q), want (%q, %q, %q)",
					id, version, field, tc.wantID, tc.wantVer, tc.wantField)
			}
		})
	}

	invalid := []struct {
		name      string
		kind      resolverKind
		reference string
		fragment  string
	}{
		{name: "secret missing version", kind: resolverGCPSecret, reference: "only", fragment: "want secret/version"},
		{name: "secret extra part", kind: resolverGCPSecret, reference: "a/b/c", fragment: "want secret/version"},
		{name: "json missing field", kind: resolverGCPSecretJSON, reference: "a/v1", fragment: "want secret/version/field"},
		{name: "empty version", kind: resolverGCPSecret, reference: "a/", fragment: "empty path element"},
		{name: "empty secret", kind: resolverGCPSecret, reference: "/v1", fragment: "empty path element"},
		{name: "invalid id characters", kind: resolverGCPSecret, reference: "../v1", fragment: "invalid GCP secret id"},
		{name: "id with space", kind: resolverGCPSecret, reference: "bad secret/v1", fragment: "invalid GCP secret id"},
		{name: "zero version", kind: resolverGCPSecret, reference: "a/0", fragment: "invalid GCP secret version"},
		{name: "leading zero version", kind: resolverGCPSecret, reference: "a/01", fragment: "invalid GCP secret version"},
		{name: "negative version", kind: resolverGCPSecret, reference: "a/-1", fragment: "invalid GCP secret version"},
		{name: "uppercase latest", kind: resolverGCPSecret, reference: "a/LATEST", fragment: "invalid GCP secret version"},
		{name: "empty field", kind: resolverGCPSecretJSON, reference: "a/v1/", fragment: "empty path element"},
		{name: "field with control character", kind: resolverGCPSecretJSON, reference: "a/v1/bad\x01field", fragment: "control characters"}}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, err := parseGCPReference(tc.kind, tc.reference)
			if err == nil {
				t.Fatalf("parseGCPReference() error = nil, want error")
			}
			if !strings.Contains(err.Error(), tc.fragment) {
				t.Fatalf("parseGCPReference() error = %q, want fragment %q", err, tc.fragment)
			}
		})
	}
}

func TestValidateGCPProjectID(t *testing.T) {
	valid := []string{
		"project",
		"visdomapp-1",
		"abc123",
		"abc-123",
		strings.Repeat("a", gcpProjectIDMaxLen),
	}
	for _, projectID := range valid {
		t.Run("valid "+projectID, func(t *testing.T) {
			if err := validateGCPProjectID(projectID); err != nil {
				t.Fatalf("validateGCPProjectID(%q) error = %v", projectID, err)
			}
		})
	}

	invalid := []struct {
		name      string
		projectID string
		fragment  string
	}{
		{name: "empty", projectID: "", fragment: "required"},
		{name: "too short", projectID: "short", fragment: "6 to 30"},
		{name: "too long", projectID: strings.Repeat("a", gcpProjectIDMaxLen+1), fragment: "6 to 30"},
		{name: "uppercase", projectID: "Project", fragment: "lowercase letter"},
		{name: "leading digit", projectID: "1project", fragment: "lowercase letter"},
		{name: "trailing hyphen", projectID: "project-", fragment: "end with a letter or digit"},
		{name: "space", projectID: "pro ject", fragment: "lowercase letters"},
		{name: "slash", projectID: "pro/ject", fragment: "lowercase letters"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			err := validateGCPProjectID(tc.projectID)
			if err == nil {
				t.Fatalf("validateGCPProjectID(%q) error = nil, want error", tc.projectID)
			}
			if !strings.Contains(err.Error(), tc.fragment) {
				t.Fatalf("validateGCPProjectID(%q) error = %q, want fragment %q", tc.projectID, err, tc.fragment)
			}
		})
	}
}

func TestJSONSecretField(t *testing.T) {
	resource := "projects/p/secrets/s/versions/1"
	payload := []byte(`{"text":"value","number":1.2500,"yes":true,"null":null,"object":{"a":"b"},"array":["a"]}`)

	valid := []struct {
		field string
		want  string
	}{
		{field: "text", want: "value"},
		{field: "number", want: "1.2500"},
		{field: "yes", want: "true"},
	}
	for _, tc := range valid {
		t.Run(tc.field, func(t *testing.T) {
			got, err := jsonSecretField(payload, tc.field, resource)
			if err != nil {
				t.Fatalf("jsonSecretField() error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("jsonSecretField() = %q, want %q", got, tc.want)
			}
		})
	}

	errorCases := []struct {
		name     string
		field    string
		wantSent error
	}{
		{name: "missing", field: "missing", wantSent: ErrNotFound},
		{name: "null", field: "null", wantSent: ErrNull},
		{name: "object", field: "object", wantSent: ErrType},
		{name: "array", field: "array", wantSent: ErrType},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := jsonSecretField(payload, tc.field, resource)
			if err == nil {
				t.Fatalf("jsonSecretField() error = nil, want %v", tc.wantSent)
			}
			if !errors.Is(err, tc.wantSent) {
				t.Fatalf("jsonSecretField() error = %v, want errors.Is(_, %v)", err, tc.wantSent)
			}
		})
	}

	malformed := []struct {
		name    string
		payload []byte
		leak    string
	}{
		{name: "non-object root", payload: []byte(`["secret-value"]`), leak: "secret-value"},
		{name: "trailing value", payload: []byte(`{"text":"secret-value"} {"x":1}`), leak: "secret-value"},
		{name: "broken JSON", payload: []byte(`{"text":"secret-value"`), leak: "secret-value"},
		{name: "bare text", payload: []byte(`zzzz-secret-value`), leak: "zzzz"},
	}
	for _, tc := range malformed {
		t.Run(tc.name, func(t *testing.T) {
			_, err := jsonSecretField(tc.payload, "text", resource)
			if err == nil {
				t.Fatalf("jsonSecretField() error = nil, want error")
			}
			if !errors.Is(err, ErrType) {
				t.Fatalf("jsonSecretField() error = %v, want errors.Is(_, ErrType)", err)
			}
			if !strings.Contains(err.Error(), "invalid JSON") {
				t.Fatalf("jsonSecretField() error = %q, want invalid JSON context", err)
			}
			if strings.Contains(err.Error(), tc.leak) {
				t.Fatalf("jsonSecretField() error leaked payload: %q", err)
			}
		})
	}
}

func TestDisabledGCPReturnsRaw(t *testing.T) {
	cfg := &Config{
		root: map[string]any{
			"secret":     "GCPSECRET:my-secret/v1",
			"secretJSON": "GCPSECRETJSON:my-secret/v1/field",
		},
		disableGCPSecrets: true,
	}

	for _, path := range []string{"secret", "secretJSON"} {
		got, err := cfg.Lookup(context.Background(), path)
		if err != nil {
			t.Fatalf("Lookup(%q) error = %v", path, err)
		}
		if got != cfg.root[path] {
			t.Fatalf("Lookup(%q) = %q, want raw %q", path, got, cfg.root[path])
		}
	}
}

func TestGCPRequiresProjectBeforeClient(t *testing.T) {
	cfg := &Config{root: map[string]any{"secret": "GCPSECRET:my-secret/v1"}}
	cfg.secretClient = lazy.New(cfg.newSecretManagerClient)

	if _, err := cfg.Lookup(context.Background(), "secret"); err == nil {
		t.Fatalf("Lookup() error = nil, want GCPProjectID error")
	} else if !strings.Contains(err.Error(), "GCPProjectID") {
		t.Fatalf("Lookup() error = %q, want GCPProjectID context", err)
	}
	if cfg.secretClient.Loaded() {
		t.Fatalf("Lookup() initialized a Secret Manager client without a project id")
	}
}

func TestGCPMalformedReferenceBeforeClient(t *testing.T) {
	cfg := &Config{
		root:         map[string]any{"secret": "GCPSECRET:invalid"},
		gcpProjectID: "project",
	}
	cfg.secretClient = lazy.New(cfg.newSecretManagerClient)

	if _, err := cfg.Lookup(context.Background(), "secret"); err == nil {
		t.Fatalf("Lookup() error = nil, want malformed reference error")
	} else if !strings.Contains(err.Error(), "invalid GCPSECRET reference") {
		t.Fatalf("Lookup() error = %q, want malformed reference context", err)
	}
	if cfg.secretClient.Loaded() {
		t.Fatalf("Lookup() initialized a Secret Manager client for a malformed reference")
	}
}

func TestCloseDoesNotInitializeClient(t *testing.T) {
	cfg := &Config{root: map[string]any{"a": "b"}}
	cfg.secretClient = lazy.New(cfg.newSecretManagerClient)

	if err := cfg.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if cfg.secretClient.Loaded() {
		t.Fatalf("Close() initialized a Secret Manager client")
	}
}

func TestConcurrentLookupsAndClose(t *testing.T) {
	cfg := &Config{root: map[string]any{"value": "text"}, disableGCPSecrets: true}

	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := cfg.Lookup(context.Background(), "value")
			if err == nil && got != "text" {
				t.Errorf("Lookup() = %q, want text", got)
			}
			if err != nil && !errors.Is(err, ErrClosed) {
				t.Errorf("Lookup() error = %v, want nil or ErrClosed", err)
			}
		}()
	}
	if err := cfg.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	wg.Wait()
}
