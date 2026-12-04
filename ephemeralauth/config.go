package ephemeralauth

import (
	"log/slog"
	"time"
)

// Config holds all configuration for the ephemeralauth package.
// The consuming service populates it, typically from its appconfig tree.
// Field names are prefix-free so the parent configuration can apply its own
// naming scheme (for example EPHEMERAL_SIGNING_KEY).
type Config struct {
	// SigningKey is the HMAC-SHA256 key used for JWT signing and guest
	// cookie HMAC. Required. Any non-empty value is accepted; it is
	// normalised to 32 bytes via SHA-256 (DeriveKey).
	// Config key: SIGNING_KEY.
	SigningKey string

	// TokenTTLSeconds is the token lifetime in seconds. Clamped to [60, 180].
	// Consumers normally set 120. Config key: TOKEN_TTL_SECONDS.
	TokenTTLSeconds int

	// TurnstileSecret is the Cloudflare Turnstile secret for the default
	// BotVerifier implementation. If empty, the consumer must supply a
	// BotVerifier. Config key: TURNSTILE_SECRET.
	TurnstileSecret string

	// TurnstileSitekey is the Cloudflare Turnstile sitekey for the
	// frontend widget. This is a public key (not secret) that the
	// frontend uses to render the challenge. Config key: TURNSTILE_SITEKEY.
	TurnstileSitekey string

	// TrustProxy enables reading X-Forwarded-For for client IP extraction.
	// Default: false (use r.RemoteAddr). Config key: TRUST_PROXY.
	TrustProxy bool

	// Scopes is the default scope list issued to new tokens.
	// Consumers normally set ["public:read"]. Config key: SCOPES.
	Scopes []string

	// RequiredScopes is the list of scopes that must be present in a token
	// for the protection middleware to allow the request through. When empty,
	// any valid token is accepted. Config key: REQUIRED_SCOPES.
	RequiredScopes []string
}

// TTL returns the configured TTL as a time.Duration, clamped to [60s, 180s].
func (c Config) TTL() time.Duration {
	return clampTTL(time.Duration(c.TokenTTLSeconds) * time.Second)
}

// Issuer creates an Issuer from this config.
func (c Config) Issuer() *Issuer {
	return NewIssuer([]byte(c.SigningKey), c.TTL())
}

// LogValue implements slog.LogValuer, redacting the signing key and
// Turnstile secret.
func (c Config) LogValue() slog.Value {
	signing := "[REDACTED]"
	if c.SigningKey == "" {
		signing = ""
	}
	turnstile := "[REDACTED]"
	if c.TurnstileSecret == "" {
		turnstile = ""
	}
	return slog.GroupValue(
		slog.String("signing_key", signing),
		slog.Int("token_ttl_seconds", c.TokenTTLSeconds),
		slog.String("turnstile_secret", turnstile),
		slog.String("turnstile_sitekey", c.TurnstileSitekey), // public key, not redacted
		slog.Bool("trust_proxy", c.TrustProxy),
		slog.Any("scopes", c.Scopes),
		slog.Any("required_scopes", c.RequiredScopes),
	)
}
