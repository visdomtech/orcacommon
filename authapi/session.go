package authapi

import (
	"time"

	"github.com/google/uuid"
)

// SessionInfo is a read-only DTO produced by joining sessions with
// user_accounts, customers, and shards.
type SessionInfo struct {
	SessionID     uuid.UUID  `json:"sessionId"`
	UserAccountID int64      `json:"userAccountId"`
	ClientOrigin  string     `json:"clientOrigin"`
	CreatedAt     time.Time  `json:"createdAt"`
	DestroyedAt   *time.Time `json:"destroyedAt,omitempty"`
	Email         string     `json:"email"`
	Customer      string     `json:"customer"`
	AppID         string     `json:"appId"`
}

// IsActive returns true if the session has not been destroyed.
func (s *SessionInfo) IsActive() bool {
	return s.DestroyedAt == nil
}

// Session bridge wire contracts for internal VPC POST /sessions/* endpoints.

// SessionExchangeRequest asks auth-go to exchange a one-time auth_redirect token
// for a session bound to Host. Served only on VPC-internal /sessions/exchange.
type SessionExchangeRequest struct {
	Token string `json:"token"`
	Host  string `json:"host"`
}

// SessionRenewRequest rotates a refresh token for Host via internal
// VPC-only /sessions/renew.
type SessionRenewRequest struct {
	RefreshToken string `json:"refreshToken"`
	Host         string `json:"host"`
}

// SessionLogoutRequest destroys a session identified by its token pair for Host
// via internal VPC-only /sessions/logout.
type SessionLogoutRequest struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	Host         string `json:"host"`
}

// SessionUserInfoRequest looks up session validity by token pair via internal
// VPC-only /sessions/userinfo.
type SessionUserInfoRequest struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
}

// SessionUserInfo mirrors auth-go's AuthUserInfoResponse JSON payload.
type SessionUserInfo struct {
	Active            bool       `json:"active"`
	ValidUntil        *time.Time `json:"validUntil,omitempty"`
	RefreshValidUntil *time.Time `json:"refreshValidUntil,omitempty"`
	CookieDomain      *string    `json:"cookieDomain,omitempty"`
	AppID             *string    `json:"appId,omitempty"`
	CustomerName      *string    `json:"customerName,omitempty"`
	SessionID         *uuid.UUID `json:"sessionId,omitempty"`
	AccountID         *int64     `json:"accountId,omitempty"`
	Email             *string    `json:"email,omitempty"`
	AppRedirectURL    string     `json:"appRedirectUrl,omitempty"`
	LegacyLoginURL    string     `json:"legacyLoginUrl,omitempty"`
}

// SessionExchangeResponse carries the session tokens minted for an exchanged
// auth_redirect token plus the app landing URL and user info.
type SessionExchangeResponse struct {
	AccessToken            string           `json:"accessToken"`
	AccessTokenValidUntil  time.Time        `json:"accessTokenValidUntil"`
	RefreshToken           string           `json:"refreshToken"`
	RefreshTokenValidUntil time.Time        `json:"refreshTokenValidUntil"`
	AppGoURL               string           `json:"appGoUrl"`
	UserInfo               *SessionUserInfo `json:"userInfo,omitempty"`
}

// SessionRenewResponse carries the rotated token pair and refreshed user info.
type SessionRenewResponse struct {
	AccessToken            string           `json:"accessToken"`
	AccessTokenValidUntil  time.Time        `json:"accessTokenValidUntil"`
	RefreshToken           string           `json:"refreshToken"`
	RefreshTokenValidUntil time.Time        `json:"refreshTokenValidUntil"`
	UserInfo               *SessionUserInfo `json:"userInfo,omitempty"`
}

// SessionLogoutResponse reports whether the session was destroyed and provides
// the central logout URL for browsers leaving an app domain.
type SessionLogoutResponse struct {
	Active           bool   `json:"active"`
	CentralLogoutURL string `json:"centralLogoutUrl,omitempty"`
}
