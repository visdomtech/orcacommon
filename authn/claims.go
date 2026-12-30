package authn

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	IssuerDoublefin = "Doublefin"
	AudienceAPI     = "API"
	ScopeMCPAccess  = "mcp:access"

	SessionCookieName   = "s"
	RefreshCookieName   = "r"
	VerifyCookieName    = "v"
	MFAExpiryCookieName = "mfa_expiry"

	ClaimKeyID      = "k"
	ClaimUserType   = "userType"
	ClaimAuthMethod = "am"
	ClaimSessionID  = "s"
	ClaimInstanceID = "inst"
	// ClaimShardID is the deprecated compatibility alias for ClaimInstanceID.
	ClaimShardID     = "sh"
	ClaimWorkspaceID = "ws"
	ClaimEmail       = "email"
	ClaimRefreshID   = "r"
	ClaimAssumedBy   = "ab"
	ClaimRoleName    = "rl"
	ClaimClientID    = "client_id"
	ClaimScope       = "scope"

	RoleSystemAdmin   = "SYSTEM_ADMIN"
	RoleCustomerAdmin = "CUSTOMER_ADMIN"
	RoleUser          = "USER"
)

// ErrInvalidToken and ErrExpiredToken are returned by ParseUnverifiedClaims.
// The "auth: " prefix is retained for wire compatibility with existing 401
// bodies that serialize err.Error().
var (
	ErrInvalidToken = errors.New("auth: invalid token")
	ErrExpiredToken = errors.New("auth: token expired")
)

// AudienceStrings unmarshals both RFC 7519 scalar ("API") and array
// (["API", "https://orca.doublefin.com/orcaagents/mcp"]) "aud" claims.
type AudienceStrings []string

func (a *AudienceStrings) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*a = nil
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		*a = []string{s}
		return nil
	}
	var list []string
	if err := json.Unmarshal(trimmed, &list); err != nil {
		return err
	}
	*a = list
	return nil
}

// Claims represents validated JWT payload claims shared across services.
type Claims struct {
	Issuer      string          `json:"iss,omitempty"`
	Audiences   AudienceStrings `json:"aud,omitempty"`
	Subject     string          `json:"sub"`
	ExpiresAt   int64           `json:"exp"`
	IssuedAt    int64           `json:"iat,omitempty"`
	KeyID       string          `json:"k,omitempty"`
	UserType    string          `json:"userType,omitempty"`
	AuthMethod  string          `json:"am,omitempty"`
	SessionID   string          `json:"s"`
	InstanceID  string          `json:"inst,omitempty"`
	ShardID     string          `json:"sh"`
	WorkspaceID string          `json:"ws"`
	AssumedBy   string          `json:"ab,omitempty"`
	Email       string          `json:"email"`
	RoleNames   []string        `json:"rl,omitempty"`
	JTI         string          `json:"jti,omitempty"`
	ClientID    string          `json:"client_id,omitempty"`
	Scope       string          `json:"scope,omitempty"`
}

// IsAdmin reports whether the claims carry an admin role (SYSTEM_ADMIN or
// CUSTOMER_ADMIN). Returns false for empty or unknown role names (safe default).
func (c *Claims) IsAdmin() bool {
	return c.HasRole(RoleSystemAdmin) || c.HasRole(RoleCustomerAdmin)
}

// HasRole reports whether the claims carry the specified role.
func (c *Claims) HasRole(name string) bool {
	return slices.Contains(c.RoleNames, name)
}

// HasAudience reports whether target appears in the aud claim.
func (c *Claims) HasAudience(target string) bool {
	return slices.Contains(c.Audiences, target)
}

// HasScope reports whether the space-delimited scope string contains scope.
func (c *Claims) HasScope(scope string) bool {
	if scope == "" {
		return false
	}
	return slices.Contains(strings.Fields(c.Scope), scope)
}

type contextKey int

const claimsContextKey contextKey = 0

// ClaimsFromContext retrieves *Claims stored by ContextWithClaims.
func ClaimsFromContext(ctx context.Context) (*Claims, bool) {
	claims, ok := ctx.Value(claimsContextKey).(*Claims)
	return claims, ok
}

// ContextWithClaims returns a copy of ctx with claims attached.
func ContextWithClaims(ctx context.Context, claims *Claims) context.Context {
	return context.WithValue(ctx, claimsContextKey, claims)
}

// ExtractBearerToken returns the token from an Authorization: Bearer header,
// matching the scheme case-insensitively.
func ExtractBearerToken(r *http.Request) string {
	header := r.Header.Get("Authorization")
	const bearerPrefix = "Bearer "
	if len(header) > len(bearerPrefix) && strings.EqualFold(header[:len(bearerPrefix)], bearerPrefix) {
		return strings.TrimSpace(header[len(bearerPrefix):])
	}
	return ""
}

// ExtractSessionToken returns the exact-named cookie value from the request,
// or "" when the cookie is absent.
func ExtractSessionToken(r *http.Request, cookieName string) string {
	if cookieName == "" {
		return ""
	}
	c, err := r.Cookie(cookieName)
	if err != nil {
		return ""
	}
	return c.Value
}

// ExtractCookieValue extracts an exact cookie name from a raw Cookie header
// string using net/http's RFC 6265 cookie parser (never matches "xs=" for "s").
func ExtractCookieValue(rawCookieHeader, cookieName string) string {
	if rawCookieHeader == "" || cookieName == "" {
		return ""
	}
	req := &http.Request{Header: http.Header{"Cookie": []string{rawCookieHeader}}}
	c, err := req.Cookie(cookieName)
	if err != nil {
		return ""
	}
	return c.Value
}

// ParseUnverifiedClaims decodes and validates structure, mandatory fields
// (ws, sub, email), and expiry (requires exp > 0) WITHOUT verifying a signature.
// Callers must only use this behind a signature-verifying gateway/LB.
// For backward compatibility, a Cookie header containing "s=<jwt>" is also
// accepted and unwrapped by exact cookie name.
func ParseUnverifiedClaims(token string) (*Claims, error) {
	token = strings.TrimSpace(token)
	if cookieVal := ExtractCookieValue(token, SessionCookieName); cookieVal != "" {
		token = cookieVal
	}

	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("%w: JWT must contain exactly 3 parts", ErrInvalidToken)
	}
	if _, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[0], "=")); err != nil {
		return nil, fmt.Errorf("%w: invalid header encoding", ErrInvalidToken)
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		payload, err = base64.URLEncoding.DecodeString(parts[1])
		if err != nil {
			return nil, fmt.Errorf("%w: invalid payload encoding", ErrInvalidToken)
		}
	}

	var claims Claims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, fmt.Errorf("%w: invalid JSON payload: %v", ErrInvalidToken, err)
	}
	if claims.ExpiresAt <= 0 {
		return nil, fmt.Errorf("%w: missing or invalid exp claim", ErrInvalidToken)
	}
	if time.Now().Unix() > claims.ExpiresAt {
		return nil, ErrExpiredToken
	}
	if claims.WorkspaceID == "" {
		return nil, fmt.Errorf("%w: missing workspace ID (ws)", ErrInvalidToken)
	}
	if claims.Subject == "" {
		return nil, fmt.Errorf("%w: missing subject / user ID (sub)", ErrInvalidToken)
	}
	if claims.Email == "" {
		return nil, fmt.Errorf("%w: missing email (email)", ErrInvalidToken)
	}
	if claims.InstanceID == "" {
		claims.InstanceID = claims.ShardID
	}
	if claims.ShardID == "" {
		claims.ShardID = claims.InstanceID
	}
	return &claims, nil
}
