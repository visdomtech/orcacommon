package authclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// ErrOAuth2CredentialGone indicates the user's stored credential is missing or
// revoked (auth-go returned 404 or 401). Callers should route users to the
// reconnect flow rather than treating this as a generic upstream failure.
// Use errors.Is to detect it; GetOAuth2Token wraps nothing around the sentinel
// so direct equality also works.
var ErrOAuth2CredentialGone = errors.New("authclient: oauth2 credential missing or revoked")

// OAuth2TokenResponse mirrors auth-go's /oauth2/token vault response.
type OAuth2TokenResponse struct {
	AccessToken  string          `json:"accessToken"`
	ExpiresIn    int64           `json:"expiresIn"`
	RefreshToken string          `json:"refreshToken"`
	Scopes       string          `json:"scopes"`
	Email        *string         `json:"email,omitempty"`
	Meta         json.RawMessage `json:"meta,omitempty"`
}

// OAuth2AuthorizeResponse mirrors auth-go's /oauth2/authorize JSON response.
type OAuth2AuthorizeResponse struct {
	AuthorizationURL string `json:"authorizationUrl"`
}

// oauth2Query builds the query string for OAuth2 vault/credential endpoints.
func oauth2Query(provider, usageType, keyID string) string {
	q := url.Values{}
	q.Set("service_provider", provider)
	q.Set("usage_type", usageType)
	q.Set("key_id", keyID)
	return q.Encode()
}

// GetOAuth2Token fetches (and lazily refreshes) a stored OAuth2 access token
// from auth-go's token vault.
// Proxies to auth-go GET /oauth2/token?service_provider=...&usage_type=...&key_id=...
//
// Returns ErrOAuth2CredentialGone when auth-go responds 404 or 401 — i.e. the
// credential is missing or revoked and the user needs to reconnect. Other
// transport / 5xx errors are wrapped in a descriptive error for upstream
// context.
func (c *Client) GetOAuth2Token(ctx context.Context, provider, usageType, keyID string) (*OAuth2TokenResponse, error) {
	path := "/oauth2/token?" + oauth2Query(provider, usageType, keyID)
	var resp OAuth2TokenResponse
	if err := c.do(ctx, http.MethodGet, path, nil, &resp); err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusNotFound || apiErr.StatusCode == http.StatusUnauthorized) {
			return nil, ErrOAuth2CredentialGone
		}
		return nil, fmt.Errorf("get oauth2 token: %w", err)
	}
	return &resp, nil
}

// CheckOAuth2Credential reports whether a valid credential exists.
// Returns (token, nil) when connected, (nil, nil) when not connected (404),
// or (nil, err) on other failures.
func (c *Client) CheckOAuth2Credential(ctx context.Context, provider, usageType, keyID string) (*OAuth2TokenResponse, error) {
	path := "/oauth2/token?" + oauth2Query(provider, usageType, keyID)
	var resp OAuth2TokenResponse
	if err := c.do(ctx, http.MethodGet, path, nil, &resp); err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			return nil, nil // no credential stored
		}
		return nil, fmt.Errorf("check oauth2 credential: %w", err)
	}
	return &resp, nil
}

// GetOAuth2AuthorizeURL calls auth-go GET /oauth2/authorize and returns
// the provider's authorization URL instead of following the redirect chain.
// The frontend opens this URL in a popup to start the OAuth2 flow.
func (c *Client) GetOAuth2AuthorizeURL(ctx context.Context, provider, usageType, keyID, successURL string) (*OAuth2AuthorizeResponse, error) {
	q := url.Values{}
	q.Set("service_provider", provider)
	q.Set("usage_type", usageType)
	q.Set("key_id", keyID)
	q.Set("success_url", successURL)

	var resp OAuth2AuthorizeResponse
	path := "/oauth2/authorize?" + q.Encode()
	if err := c.getJSON(ctx, path, &resp); err != nil {
		return nil, fmt.Errorf("get oauth2 authorize url: %w", err)
	}
	return &resp, nil
}

// DeleteOAuth2Credential removes a stored credential from auth-go.
// Proxies to auth-go DELETE /oauth2/credentials?service_provider=...&usage_type=...&key_id=...
func (c *Client) DeleteOAuth2Credential(ctx context.Context, provider, usageType, keyID string) error {
	path := "/oauth2/credentials?" + oauth2Query(provider, usageType, keyID)
	if err := c.do(ctx, http.MethodDelete, path, nil, nil); err != nil {
		return fmt.Errorf("delete oauth2 credential: %w", err)
	}
	return nil
}
