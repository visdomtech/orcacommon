package appconfig

import (
	"errors"
	"testing"
	"testing/fstest"
)

func TestNormalizeEnvironment(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"prod", EnvProd}, {"PROD", EnvProd}, {"Dev", EnvDev}, {"dev", EnvDev},
		{"local", EnvLocal}, {"", EnvLocal}, {"staging", EnvLocal}, {" prod ", EnvLocal},
	}
	for _, tc := range cases {
		if got := NormalizeEnvironment(tc.raw); got != tc.want {
			t.Errorf("NormalizeEnvironment(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestLoadGCPProjectIDPath(t *testing.T) {
	t.Setenv("APP_TEST_GCP_PROJECT", "my-proj-123")

	t.Run("literal and env", func(t *testing.T) {
		for name, raw := range map[string]string{"literal": "visdomapp-1", "env": "ENV:APP_TEST_GCP_PROJECT"} {
			t.Run(name, func(t *testing.T) {
				cfg, err := Load(fstest.MapFS{
					"app.default.json": {Data: []byte(`{"gcp_project_id":"` + raw + `"}`)},
				}, Options{GCPProjectIDPath: "gcp_project_id"})
				if err != nil {
					t.Fatalf("Load() error = %v", err)
				}
				defer cfg.Close()
				want := "visdomapp-1"
				if name == "env" {
					want = "my-proj-123"
				}
				if cfg.gcpProjectID != want {
					t.Fatalf("gcpProjectID = %q, want %q", cfg.gcpProjectID, want)
				}
			})
		}
	})

	t.Run("empty env fallback allowed", func(t *testing.T) {
		cfg, err := Load(fstest.MapFS{
			"app.default.json": {Data: []byte(`{"gcp_project_id":"ENV:APP_TEST_MISSING_PROJECT="}`)},
		}, Options{GCPProjectIDPath: "gcp_project_id"})
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		defer cfg.Close()
		if cfg.gcpProjectID != "" {
			t.Fatalf("gcpProjectID = %q, want empty", cfg.gcpProjectID)
		}
	})

	t.Run("errors", func(t *testing.T) {
		cases := []struct {
			name, body string
			wantErr    error
		}{
			{"missing", `{}`, ErrNotFound},
			{"null", `{"gcp_project_id":null}`, ErrNull},
			{"object", `{"gcp_project_id":{}}`, ErrType},
			{"gcpsecret", `{"gcp_project_id":"GCPSECRET:proj/secret"}`, nil},
			{"invalid id", `{"gcp_project_id":"INVALID"}`, nil},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := Load(fstest.MapFS{"app.default.json": {Data: []byte(tc.body)}}, Options{GCPProjectIDPath: "gcp_project_id"})
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
					t.Fatalf("error = %v, want %v", err, tc.wantErr)
				}
			})
		}
	})
}
