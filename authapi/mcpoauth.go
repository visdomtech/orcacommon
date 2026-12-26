package authapi

import (
	"time"

	"github.com/google/uuid"
)

// MCPOAuthGrant is one MCP OAuth refresh-token family shown in the console.
// It represents a single authorization a user granted to an MCP client.
type MCPOAuthGrant struct {
	FamilyID    string     `json:"familyId"`
	ClientID    string     `json:"clientId"`
	ClientName  string     `json:"clientName"`
	Resource    string     `json:"resource"`
	Scope       string     `json:"scope"`
	AuthMethod  string     `json:"authMethod"`
	CustomerID  int64      `json:"customerId"`
	WorkspaceID int64      `json:"workspaceId"`
	SessionID   *uuid.UUID `json:"sessionId,omitempty"`
	Generation  int        `json:"generation"`
	Revoked     bool       `json:"revoked"`
	Active      bool       `json:"active"`
	IssuedAt    time.Time  `json:"issuedAt"`
	ExpiresAt   time.Time  `json:"expiresAt"`
}

// MCPOAuthGrantRevokeResult reports the outcome of revoking one grant.
type MCPOAuthGrantRevokeResult struct {
	FamilyID string `json:"familyId"`
	Revoked  bool   `json:"revoked"`
}
