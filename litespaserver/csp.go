package litespaserver

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// cspSelf is the only source this module assumes. Any other origin — a CDN, an
// identity provider, an API host — is the consuming application's to declare
// through CSPConfig, so a policy built from the fallbacks stays application
// neutral.
const cspSelf = "'self'"

var (
	ScriptSrcAll   = []string{"*", "'unsafe-inline'", "'unsafe-eval'", "data:", "blob:"}
	StyleSrcAll    = []string{"*", "'unsafe-inline'", "data:", "blob:"}
	ConnectSrcAll  = []string{"*", "data:", "blob:"}
	FontSrcAll     = []string{"*", "data:", "blob:"}
	ManifestSrcAll = []string{"*", "data:", "blob:"}
)

// The fallbacks below apply only where the caller supplied no list. None of
// them names another origin, an inline allowance, a shell-specific hash or a
// wildcard: those are facts about an application, and a consumer that has them
// declares them through CSPConfig.
var (
	// fallbackDefaultSrcs is the fallback default-src allow-list.
	fallbackDefaultSrcs = []string{cspSelf}
	// fallbackFontSrcs is the fallback font-src allow-list: a font CDN must be
	// declared.
	fallbackFontSrcs = []string{cspSelf}
	// fallbackManifestSrcs is the fallback manifest-src allow-list.
	fallbackManifestSrcs = []string{cspSelf}
	// fallbackScriptSrcs is the fallback script-src allow-list, plus the
	// per-request nonce when NonceMode covers scripts: a script CDN or
	// third-party script must be declared.
	fallbackScriptSrcs = []string{cspSelf}
	// fallbackConnectSrcs is the fallback connect-src allow-list: every API,
	// storage or identity-provider endpoint must be declared.
	fallbackConnectSrcs = []string{cspSelf}
	// fallbackStyleSrcs is the fallback style-src allow-list: a shell that
	// injects <style> text must declare 'unsafe-inline' (with a NonceMode that
	// keeps the nonce out of style-src) or carry the nonce placeholder.
	fallbackStyleSrcs = []string{cspSelf}
	// fallbackImgSrcs is the fallback img-src allow-list: own origin, plus the
	// blob: and data: origins the page's own script can mint for thumbnails,
	// canvas exports and PDF previews.
	fallbackImgSrcs = []string{cspSelf, "blob:", "data:"}
	// fallbackMediaSrcs is the fallback media-src allow-list: own origin, so a
	// shell can play media it serves itself. A media CDN must be declared.
	fallbackMediaSrcs = []string{cspSelf}
	// fallbackObjectSrcs is the fallback object-src allow-list.
	fallbackObjectSrcs = []string{"'none'"}
	// fallbackFrameSrcs is the fallback frame-src allow-list; an SPA that
	// embeds frames must declare them.
	fallbackFrameSrcs = []string{"'none'"}
)

// usesNonce reports whether the policy carries the per-request nonce in any
// directive, so one predicate defines what the two per-directive ones imply. An
// unrecognised mode counts as one that does.
func (c CSPConfig) usesNonce() bool { return c.nonceOnScripts() || c.nonceOnStyles() }

// nonceOnScripts reports whether script-src receives the nonce.
func (c CSPConfig) nonceOnScripts() bool {
	return c.NonceMode != NonceModeNone && c.NonceMode != NonceModeStyle
}

// nonceOnStyles reports whether style-src receives the nonce.
func (c CSPConfig) nonceOnStyles() bool {
	return c.NonceMode != NonceModeNone && c.NonceMode != NonceModeScript
}

// nonceCovers reports whether the policy authorises the element named elem with
// the per-request nonce, so only such an element may carry it in the markup. A
// <link> borrows style-src: that is the directive a nonce'd stylesheet lives in.
func (c CSPConfig) nonceCovers(elem string) bool {
	switch elem {
	case "script":
		return c.nonceOnScripts()
	case "style", "link":
		return c.nonceOnStyles()
	default:
		return false
	}
}

// cspRule builds the Content-Security-Policy header value using the provided
// CSPConfig sources (falling back to defaults) and an optional per-request nonce.
// The nonce is appended per CSPConfig.NonceMode; it is never added to a
// directive the mode excludes, because a nonce makes 'unsafe-inline'
// ineffective in that directive (CSP3). injectNonce asks nonceCovers for the same
// decision, so the header and the markup cannot disagree.
func cspRule(csp CSPConfig, nonce string) string {
	styleSrc := strings.Join(orDefault(csp.StyleSrcs, fallbackStyleSrcs), " ")
	scriptSrc := strings.Join(orDefault(csp.ScriptSrcs, fallbackScriptSrcs), " ")
	if nonce != "" {
		// The same nonce authorizes the inline style and script elements the
		// SPA shell uses to apply configuration before first paint.
		nonceSrc := " 'nonce-" + nonce + "'"
		if csp.nonceOnScripts() {
			scriptSrc += nonceSrc
		}
		if csp.nonceOnStyles() {
			styleSrc += nonceSrc
		}
	}

	directives := []string{
		"default-src " + strings.Join(orDefault(csp.DefaultSrcs, fallbackDefaultSrcs), " "),
		"object-src " + strings.Join(orDefault(csp.ObjectSrcs, fallbackObjectSrcs), " "),
		"font-src " + strings.Join(orDefault(csp.FontSrcs, fallbackFontSrcs), " "),
		"manifest-src " + strings.Join(orDefault(csp.ManifestSrcs, fallbackManifestSrcs), " "),
		"script-src " + scriptSrc,
		"media-src " + strings.Join(orDefault(csp.MediaSrcs, fallbackMediaSrcs), " "),
		"connect-src " + strings.Join(orDefault(csp.ConnectSrcs, fallbackConnectSrcs), " "),
		"frame-src " + strings.Join(orDefault(csp.FrameSrcs, fallbackFrameSrcs), " "),
		"img-src " + strings.Join(orDefault(csp.ImgSrcs, fallbackImgSrcs), " "),
		"style-src " + styleSrc,
	}
	for _, d := range []struct {
		name string
		srcs []string
	}{
		{"base-uri", csp.BaseURIs},
		{"form-action", csp.FormActions},
		{"frame-ancestors", csp.FrameAncestors},
	} {
		if len(d.srcs) > 0 {
			directives = append(directives, d.name+" "+strings.Join(d.srcs, " "))
		}
	}
	return strings.Join(directives, "; ")
}

// orDefault returns v when non-empty, otherwise def.
func orDefault(v, def []string) []string {
	if len(v) > 0 {
		return v
	}
	return def
}

// cspSourceSeparators are the characters that would end the directive a source is
// space-joined into, or split it into two sources.
const cspSourceSeparators = ";, \t\n\r\f\v"

// validCSPSource reports whether src is safe to space-join into a directive.
func validCSPSource(src string) bool {
	return src != "" && !strings.ContainsAny(src, cspSourceSeparators)
}

const nonceAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// settingCSPConfigKey is the default litespa_settings row key for CSP settings.
const settingCSPConfigKey = "frontend.csp_config"

// cspConfigKey returns the litespa_settings row key for stored CSP settings.
func cspConfigKey(frontendName string) string {
	return scopedSettingKey(settingCSPConfigKey, frontendName)
}

// cspSourceList names one directive's source list, so Normalize, Validate and
// sanitize enumerate the fields in a single place and can report which directive
// a value belongs to.
type cspSourceList struct {
	name string
	srcs *[]string
}

// sourceLists returns one entry per directive source list.
func (c *CSPConfig) sourceLists() []cspSourceList {
	return []cspSourceList{
		{"default-src", &c.DefaultSrcs},
		{"font-src", &c.FontSrcs},
		{"script-src", &c.ScriptSrcs},
		{"connect-src", &c.ConnectSrcs},
		{"style-src", &c.StyleSrcs},
		{"manifest-src", &c.ManifestSrcs},
		{"img-src", &c.ImgSrcs},
		{"media-src", &c.MediaSrcs},
		{"object-src", &c.ObjectSrcs},
		{"frame-src", &c.FrameSrcs},
		{"base-uri", &c.BaseURIs},
		{"form-action", &c.FormActions},
		{"frame-ancestors", &c.FrameAncestors},
	}
}

// Normalize replaces nil source slices with empty slices so JSON marshalling
// emits [] instead of null for each directive, and replaces the empty NonceMode
// with its explicit default so a persisted config states it.
func (c CSPConfig) Normalize() CSPConfig {
	for _, list := range c.sourceLists() {
		if *list.srcs == nil {
			*list.srcs = []string{}
		}
	}
	if c.NonceMode == "" {
		c.NonceMode = NonceModeBoth
	}
	return c
}

// Validate checks that the nonce mode is known and that CSP source values do not
// contain characters that could break out of a directive (semicolon, comma,
// whitespace, control separators) or be empty. Spaces are rejected because
// sources are space-joined.
func (c CSPConfig) Validate() error {
	switch c.NonceMode {
	case "", NonceModeBoth, NonceModeScript, NonceModeStyle, NonceModeNone:
	default:
		return fmt.Errorf("invalid CSP nonce mode: %q", c.NonceMode)
	}
	for _, list := range c.sourceLists() {
		for _, src := range *list.srcs {
			if src == "" {
				return fmt.Errorf("empty CSP source value in %s", list.name)
			}
			if !validCSPSource(src) {
				return fmt.Errorf("invalid CSP source value in %s: %q", list.name, src)
			}
		}
	}
	return nil
}

// sanitize returns c with every source value that could break out of its
// directive removed, plus one "<directive>: <value>" entry per dropped value so a
// caller can log what narrowed the policy. The serve path applies it to
// Config.CSP and SetCSP so a malformed list can never add directives to the
// header, while the policy is still served: Validate rejects the whole config,
// which on the serve path would be a harder failure than narrowing it. A nil
// source is treated as empty, so callers may sanitize before normalizing.
func (c CSPConfig) sanitize() (CSPConfig, []string) {
	var dropped []string
	for _, list := range c.sourceLists() {
		kept := make([]string, 0, len(*list.srcs))
		for _, src := range *list.srcs {
			if validCSPSource(src) {
				kept = append(kept, src)
				continue
			}
			dropped = append(dropped, list.name+": "+strconv.Quote(src))
		}
		if len(kept) != len(*list.srcs) {
			*list.srcs = kept
		}
	}
	return c, dropped
}

// LoadCSPConfig reads stored CSP settings for frontendName from litespa_settings.
// It returns normalized defaults when pool is nil, no row exists, or the row
// cannot be read or decoded. Non-empty frontendName selects the key
// "frontend.csp_config.<frontendName>"; empty selects "frontend.csp_config".
func LoadCSPConfig(ctx context.Context, pool *pgxpool.Pool, frontendName string) CSPConfig {
	fallback := (CSPConfig{}).Normalize()
	if pool == nil {
		return fallback
	}
	key := cspConfigKey(frontendName)
	var raw string
	err := pool.QueryRow(ctx, `SELECT value FROM litespa_settings WHERE id = $1`, key).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return fallback
	}
	if err != nil {
		slog.ErrorContext(ctx, "litespaserver: load CSP config from DB failed", "key", key, "err", err)
		return fallback
	}
	var cfg CSPConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		slog.ErrorContext(ctx, "litespaserver: stored CSP config JSON is corrupt", "key", key, "err", err)
		return fallback
	}
	return cfg.Normalize()
}

// SaveCSPConfig persists normalized CSP settings for frontendName into
// litespa_settings. Callers should Validate before saving if user-supplied.
func SaveCSPConfig(ctx context.Context, pool *pgxpool.Pool, frontendName string, cfg CSPConfig) error {
	key := cspConfigKey(frontendName)
	if pool == nil {
		return fmt.Errorf("SaveCSPConfig(%q): postgres pool is nil", key)
	}
	raw, err := json.Marshal(cfg.Normalize())
	if err != nil {
		return fmt.Errorf("SaveCSPConfig(%q): marshal: %w", key, err)
	}
	_, err = pool.Exec(ctx,
		`INSERT INTO litespa_settings(id, value, updated_on)
		 VALUES ($1, $2, CURRENT_TIMESTAMP)
		 ON CONFLICT (id)
		 DO UPDATE SET value = EXCLUDED.value, updated_on = CURRENT_TIMESTAMP`,
		key, string(raw),
	)
	if err != nil {
		return fmt.Errorf("SaveCSPConfig(%q): %w", key, err)
	}
	return nil
}

// generateNonce returns a random alphanumeric string of length n. It uses
// crypto/rand and returns an error if entropy is unavailable — callers must
// not serve a page with a predictable nonce, as that defeats CSP isolation.
func generateNonce(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	for i, b := range buf {
		buf[i] = nonceAlphabet[int(b)%len(nonceAlphabet)]
	}
	return string(buf), nil
}
