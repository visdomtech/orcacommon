package litespaserver

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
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

// cspRule builds the Content-Security-Policy header value using the provided
// CSPConfig sources (falling back to defaults) and an optional per-request nonce.
// The nonce is appended per CSPConfig.NonceMode; it is never added to a
// directive the mode excludes, because a nonce makes 'unsafe-inline'
// ineffective in that directive (CSP3).
func cspRule(csp CSPConfig, nonce string) string {
	styleSrc := strings.Join(orDefault(csp.StyleSrcs, fallbackStyleSrcs), " ")
	scriptSrc := strings.Join(orDefault(csp.ScriptSrcs, fallbackScriptSrcs), " ")
	if nonce != "" {
		// The same nonce authorizes the inline style and script elements the
		// SPA shell uses to apply configuration before first paint.
		nonceSrc := " 'nonce-" + nonce + "'"
		if csp.NonceMode != NonceModeStyle && csp.NonceMode != NonceModeNone {
			scriptSrc += nonceSrc
		}
		if csp.NonceMode != NonceModeScript && csp.NonceMode != NonceModeNone {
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

const nonceAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// settingCSPConfigKey is the default litespa_settings row key for CSP settings.
const settingCSPConfigKey = "frontend.csp_config"

// cspConfigKey returns the litespa_settings row key for stored CSP settings.
func cspConfigKey(frontendName string) string {
	return scopedSettingKey(settingCSPConfigKey, frontendName)
}

// sourceLists returns one pointer per directive source list, so Normalize and
// Validate enumerate the fields in a single place.
func (c *CSPConfig) sourceLists() []*[]string {
	return []*[]string{
		&c.DefaultSrcs, &c.FontSrcs, &c.ScriptSrcs, &c.ConnectSrcs, &c.StyleSrcs,
		&c.ManifestSrcs, &c.ImgSrcs, &c.MediaSrcs, &c.ObjectSrcs, &c.FrameSrcs,
		&c.BaseURIs, &c.FormActions, &c.FrameAncestors,
	}
}

// Normalize replaces nil source slices with empty slices so JSON marshalling
// emits [] instead of null for each directive, and replaces the empty NonceMode
// with its explicit default so a persisted config states it.
func (c CSPConfig) Normalize() CSPConfig {
	for _, srcs := range c.sourceLists() {
		if *srcs == nil {
			*srcs = []string{}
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
	for _, srcs := range c.sourceLists() {
		for _, src := range *srcs {
			if src == "" {
				return fmt.Errorf("empty CSP source value")
			}
			if strings.ContainsAny(src, ";, \t\n\r\f\v") {
				return fmt.Errorf("invalid CSP source value: %q", src)
			}
		}
	}
	return nil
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
