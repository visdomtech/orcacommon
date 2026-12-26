package humax

import (
	"testing"
)

func TestNormalizeSpecPath(t *testing.T) {
	cases := []struct{ in, want string }{
		{"/orcaagents/things/{id:[0-9]+}", "/orcaagents/things/{id}"},
		{"/a/{x}/{y:.*}/z", "/a/{x}/{y}/z"},
		{"/plain", "/plain"},
		{"/broken/{id:[0-9]+", "/broken/{id:[0-9]+"},
	}
	for _, tc := range cases {
		if got := NormalizeSpecPath(tc.in); got != tc.want {
			t.Errorf("NormalizeSpecPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig(APIConfig{Title: "OrcaAgents", Version: "1.0.0", BasePathPrefix: "/orcaagents"})
	if cfg.OpenAPIPath != "/orcaagents/openapi" || cfg.DocsPath != "" || cfg.SchemasPath != "" {
		t.Fatalf("unexpected paths: %+v", cfg)
	}
	if cfg.Formats["application/json"].Marshal == nil || cfg.Formats["application/problem+json"].Marshal == nil {
		t.Fatal("expected json and problem+json formats")
	}
}
