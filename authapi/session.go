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

type SessionExchangeRequest struct {
	Token string `json:"token"`
	Host  string `json:"host"`
}

type SessionRenewRequest struct {
	RefreshToken string `json:"refreshToken"`
	Host         string `json:"host"`
}

type SessionLogoutRequest struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	Host         string `json:"host"`
}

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

type SessionExchangeResponse struct {
	AccessToken            string           `json:"accessToken"`
	AccessTokenValidUntil  time.Time        `json:"accessTokenValidUntil"`
	RefreshToken           string           `json:"refreshToken"`
	RefreshTokenValidUntil time.Time        `json:"refreshTokenValidUntil"`
	AppGoURL               string           `json:"appGoUrl"`
	UserInfo               *SessionUserInfo `json:"userInfo,omitempty"`
}

type SessionRenewResponse struct {
	AccessToken            string           `json:"accessToken"`
	AccessTokenValidUntil  time.Time        `json:"accessTokenValidUntil"`
	RefreshToken           string           `json:"refreshToken"`
	RefreshTokenValidUntil time.Time        `json:"refreshTokenValidUntil"`
	UserInfo               *SessionUserInfo `json:"userInfo,omitempty"`
}

type SessionLogoutResponse struct {
	Active           bool   `json:"active"`
	CentralLogoutURL string `json:"centralLogoutUrl,omitempty"`
}
