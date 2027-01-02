package litespaserver

import (
	"strings"
	"testing"
)

func TestCSPRule_WithNonce(t *testing.T) {
	rule := cspRule(CSPConfig{}, "abc123")

	for _, want := range []string{
		"default-src 'self'",
		"script-src 'self' 'nonce-abc123'",
		"style-src 'self' 'nonce-abc123'",
		"connect-src 'self'",
	} {
		if !strings.Contains(rule, want) {
			t.Errorf("CSP rule missing %q\nfull: %q", want, rule)
		}
	}
}

func TestCSPRule_CustomSources(t *testing.T) {
	csp := CSPConfig{
		ScriptSrcs: []string{"'self'", "https://cdn.example.com"},
	}
	rule := cspRule(csp, "")
	if !strings.Contains(rule, "script-src 'self' https://cdn.example.com") {
		t.Errorf("custom script-src not applied, got: %q", rule)
	}
}

func TestCSPRule_NoNonce(t *testing.T) {
	rule := cspRule(CSPConfig{}, "")
	if strings.Contains(rule, "nonce-") {
		t.Errorf("did not expect a nonce, got: %q", rule)
	}
}

// TestCSPRule_FallbackDirectives pins the header a consumer gets from a
// zero-valued CSPConfig: the ten directives, the previously hardcoded ones
// included, no directive the config did not opt into, and nothing that belongs
// to a particular application.
func TestCSPRule_FallbackDirectives(t *testing.T) {
	rule := cspRule(CSPConfig{}, "abc123")
	for _, want := range []string{
		"default-src 'self'",
		"object-src 'none'",
		"media-src 'self'",
		"frame-src 'none'",
		"img-src 'self' blob: data:",
		"font-src 'self'",
		"manifest-src 'self'",
	} {
		if !strings.Contains(rule, want) {
			t.Errorf("fallback rule missing %q\nfull: %q", want, rule)
		}
	}
	for _, unwanted := range []string{"base-uri", "form-action", "frame-ancestors"} {
		if strings.Contains(rule, unwanted) {
			t.Errorf("unset %s must not be emitted, got: %q", unwanted, rule)
		}
	}
	if got := strings.Count(rule, "; ") + 1; got != 10 {
		t.Errorf("directive count = %d, want 10\nfull: %q", got, rule)
	}
	// The fallback must stay application neutral: no host, no shell-specific
	// hash, and no wide-open wildcard.
	for _, unwanted := range []string{"http://", "https://", "sha256-", "*"} {
		if strings.Contains(rule, unwanted) {
			t.Errorf("fallback rule carries %q\nfull: %q", unwanted, rule)
		}
	}
}

func TestCSPRule_NonceModes(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		mode                    NonceMode
		scriptNonce, styleNonce bool
	}{
		{"zero value", "", true, true},
		{"both", NonceModeBoth, true, true},
		{"script", NonceModeScript, true, false},
		{"style", NonceModeStyle, false, true},
		{"none", NonceModeNone, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rule := cspRule(CSPConfig{NonceMode: tc.mode}, "abc123")
			if got := strings.Contains(directiveValue(rule, "script-src"), "'nonce-abc123'"); got != tc.scriptNonce {
				t.Errorf("script-src nonce = %v, want %v\nfull: %q", got, tc.scriptNonce, rule)
			}
			if got := strings.Contains(directiveValue(rule, "style-src"), "'nonce-abc123'"); got != tc.styleNonce {
				t.Errorf("style-src nonce = %v, want %v\nfull: %q", got, tc.styleNonce, rule)
			}
		})
	}
}

// TestCSPRule_NonceNoneKeepsUnsafeInline covers the runtime CSS-in-JS case: a
// nonce would knock 'unsafe-inline' out of style-src, so with NonceModeNone the
// nonce must stay out of the header while the source list survives intact.
func TestCSPRule_NonceNoneKeepsUnsafeInline(t *testing.T) {
	csp := CSPConfig{
		NonceMode:  NonceModeNone,
		StyleSrcs:  []string{"'self'", "'unsafe-inline'"},
		ScriptSrcs: []string{"'self'"},
	}
	rule := cspRule(csp, "abc123")
	if got := directiveValue(rule, "style-src"); got != "style-src 'self' 'unsafe-inline'" {
		t.Errorf("style-src = %q, want %q", got, "style-src 'self' 'unsafe-inline'")
	}
	if strings.Contains(rule, "nonce-") {
		t.Errorf("did not expect a nonce, got: %q", rule)
	}
}

func TestCSPRule_OverrideDirectives(t *testing.T) {
	csp := CSPConfig{
		DefaultSrcs:    []string{"'none'"},
		ImgSrcs:        []string{"'self'", "data:"},
		MediaSrcs:      []string{"'self'"},
		ObjectSrcs:     []string{"'none'"},
		FrameSrcs:      []string{"'self'"},
		BaseURIs:       []string{"'self'"},
		FormActions:    []string{"'self'"},
		FrameAncestors: []string{"'self'"},
	}
	rule := cspRule(csp, "")
	for _, want := range []string{
		"default-src 'none'",
		"img-src 'self' data:",
		"media-src 'self'",
		"object-src 'none'",
		"frame-src 'self'",
		"base-uri 'self'",
		"form-action 'self'",
		"frame-ancestors 'self'",
	} {
		if !strings.Contains(rule, want) {
			t.Errorf("override missing %q\nfull: %q", want, rule)
		}
	}
}

// directiveValue returns the "name value" token of a built policy, or "".
func directiveValue(rule, name string) string {
	for _, d := range strings.Split(rule, "; ") {
		if strings.HasPrefix(d, name+" ") {
			return d
		}
	}
	return ""
}

// TestCSPConfigSanitizeDropsDirectiveBreakingSources pins the serve-path
// protection: a value carrying a separator cannot start a new directive, the rest
// of the list survives, the caller's slice is left alone, and every drop names the
// directive it came from.
func TestCSPConfigSanitizeDropsDirectiveBreakingSources(t *testing.T) {
	cfg := CSPConfig{ScriptSrcs: []string{"'self'", "'self'; script-src *", "", "a b"}}
	sanitized, dropped := cfg.sanitize()

	if len(dropped) != 3 {
		t.Errorf("dropped = %q, want 3 entries", dropped)
	}
	for _, d := range dropped {
		if !strings.HasPrefix(d, "script-src: ") {
			t.Errorf("dropped entry %q does not name its directive", d)
		}
	}
	if got := sanitized.ScriptSrcs; len(got) != 1 || got[0] != "'self'" {
		t.Errorf("ScriptSrcs = %q, want ['self']", got)
	}
	rule := cspRule(sanitized, "")
	if got := strings.Count(rule, "script-src"); got != 1 {
		t.Errorf("script-src appears %d times, want 1\nfull: %q", got, rule)
	}
	if len(cfg.ScriptSrcs) != 4 {
		t.Errorf("sanitize rewrote the caller's slice: %q", cfg.ScriptSrcs)
	}

	if _, dropped := (CSPConfig{ScriptSrcs: []string{"'self'"}}).sanitize(); len(dropped) != 0 {
		t.Errorf("dropped = %q on a clean config, want none", dropped)
	}
}

func TestGenerateNonce(t *testing.T) {
	n1, err := generateNonce(nonceLength)
	if err != nil {
		t.Fatalf("generateNonce: %v", err)
	}
	n2, err := generateNonce(nonceLength)
	if err != nil {
		t.Fatalf("generateNonce: %v", err)
	}

	if len(n1) != nonceLength {
		t.Errorf("nonce length = %d, want %d", len(n1), nonceLength)
	}
	for _, r := range n1 {
		if !strings.ContainsRune(nonceAlphabet, r) {
			t.Errorf("nonce contains out-of-alphabet rune %q", r)
		}
	}
	if n1 == n2 {
		t.Errorf("expected distinct nonces, both = %q", n1)
	}
}

func TestCSPConfigNormalizeAndValidate(t *testing.T) {
	n := (CSPConfig{}).Normalize()
	for name, srcs := range map[string][]string{
		"DefaultSrcs": n.DefaultSrcs, "FontSrcs": n.FontSrcs, "ScriptSrcs": n.ScriptSrcs,
		"ConnectSrcs": n.ConnectSrcs, "StyleSrcs": n.StyleSrcs, "ManifestSrcs": n.ManifestSrcs,
		"ImgSrcs": n.ImgSrcs, "MediaSrcs": n.MediaSrcs, "ObjectSrcs": n.ObjectSrcs,
		"FrameSrcs": n.FrameSrcs, "BaseURIs": n.BaseURIs, "FormActions": n.FormActions,
		"FrameAncestors": n.FrameAncestors,
	} {
		if srcs == nil {
			t.Errorf("Normalize must replace nil %s with an empty slice", name)
		}
	}
	if n.NonceMode != NonceModeBoth {
		t.Errorf("Normalize NonceMode = %q, want %q", n.NonceMode, NonceModeBoth)
	}
	if err := n.Validate(); err != nil {
		t.Fatalf("empty slices should validate: %v", err)
	}
	for _, mode := range []NonceMode{"", NonceModeBoth, NonceModeScript, NonceModeStyle, NonceModeNone} {
		if err := (CSPConfig{NonceMode: mode}).Validate(); err != nil {
			t.Errorf("Validate(NonceMode=%q) rejected a known mode: %v", mode, err)
		}
	}
	if err := (CSPConfig{NonceMode: "script-and-style"}).Validate(); err == nil {
		t.Error("Validate accepted an unknown nonce mode")
	}
	for _, bad := range []string{"", "a;b", "a,b", "a b", "a\nb"} {
		for name, csp := range map[string]CSPConfig{
			"ScriptSrcs":     {ScriptSrcs: []string{bad}},
			"DefaultSrcs":    {DefaultSrcs: []string{bad}},
			"ImgSrcs":        {ImgSrcs: []string{bad}},
			"FrameAncestors": {FrameAncestors: []string{bad}},
		} {
			if err := csp.Validate(); err == nil {
				t.Errorf("Validate(%s=%q) expected error", name, bad)
			}
		}
	}
	if err := (CSPConfig{ScriptSrcs: []string{"'self'", "https://cdn.example.com"}}).Validate(); err != nil {
		t.Errorf("valid sources rejected: %v", err)
	}
}
