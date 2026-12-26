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
