package authapi

import "time"

// Workspace maps to the workspaces table.
type Workspace struct {
	WorkspaceID int64     `json:"workspaceId"`
	CustomerID  int64     `json:"customerId"`
	Name        string    `json:"name"`
	Enabled     bool      `json:"enabled"`
	Created     time.Time `json:"created"`
	Updated     time.Time `json:"updated"`
}

// WorkspaceUsersLastUpdated is the response DTO for the workspace-level
// user-activity endpoint. It reports the MAX(user_accounts.updated) per
// workspace so that downstream systems can decide whether a sync is needed.
type WorkspaceUsersLastUpdated struct {
	WorkspaceID string    `json:"workspaceId"`
	LastUpdated time.Time `json:"lastUpdated"`
}
