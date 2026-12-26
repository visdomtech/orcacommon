package authclient

import (
	"time"

	"github.com/google/uuid"
)

// UserState represents the state of a user account or user-customer relationship.
type UserState string

const (
	UserStateActive   UserState = "ACTIVE"
	UserStateDisabled UserState = "DISABLED"
)

// CustomerState represents the state of a customer (mirrors auth-go's CustomerState enum).
// ONBOARDING is a customer-only state introduced for email-invitation and Google self-signup flows;
// auth-go prevents session creation for ONBOARDING customers until they are promoted to ACTIVE.
type CustomerState string

const (
	CustomerStateActive        CustomerState = "ACTIVE"
	CustomerStateDisabled      CustomerState = "DISABLED"
	CustomerStateOnboarding    CustomerState = "ONBOARDING"
	CustomerStatePendingReview CustomerState = "PENDING_REVIEW"
)

// Customer maps to auth-go's customers table.
type Customer struct {
	CustomerID int64         `json:"customerId"`
	Name       string        `json:"name"`
	AppHost    string        `json:"appHost"`
	State      CustomerState `json:"state"`
}

// UserAccount maps to auth-go's user_accounts table.
// The Password field (json:"-") is intentionally omitted from this mirror.
type UserAccount struct {
	UserAccountID         int64     `json:"userAccountId"`
	Email                 string    `json:"email"`
	GlobalID              uuid.UUID `json:"globalId"`
	State                 UserState `json:"state"`
	Firstname             *string   `json:"firstname,omitempty"`
	Lastname              *string   `json:"lastname,omitempty"`
	Created               time.Time `json:"created"`
	Updated               time.Time `json:"updated"`
	RequirePasswordChange bool      `json:"requirePasswordChange"`
	ScimManaged           bool      `json:"scimManaged"`
}

// UserAccountWithMFA extends UserAccount with MFA status.
type UserAccountWithMFA struct {
	UserAccount
	MFATOTPEnabled bool `json:"mfaTotpEnabled"`
}

// UserCustomer maps to auth-go's user_customers join table.
type UserCustomer struct {
	UserAccountID int64        `json:"userAccountId"`
	CustomerID    int64        `json:"customerId"`
	State         UserState    `json:"state"`
	UserAccount   *UserAccount `json:"userAccount,omitempty"`
	Customer      *Customer    `json:"customer,omitempty"`
}

// Role maps to auth-go's roles table.
type Role struct {
	RoleID      int64  `json:"roleId"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Builtin     bool   `json:"builtin"`
}

// RoleMember maps to auth-go's role_members table.
type RoleMember struct {
	RoleMemberID  int64  `json:"roleMemberId"`
	RoleID        int64  `json:"roleId"`
	RoleName      string `json:"roleName"`
	UserAccountID int64  `json:"userAccountId"`
	WorkspaceID   int64  `json:"workspaceId"`
	Email         string `json:"email,omitempty"`
}

// --- Request types ---

// UpdateCustomerRequest is the body for PATCH /console/customers/{customerId}.
// Mirrors auth-go's model.CustomerUpdateRequest JSON tags exactly.
type UpdateCustomerRequest struct {
	Name    *string        `json:"name,omitempty"`
	State   *CustomerState `json:"state,omitempty"`
	AppHost *string        `json:"appHost,omitempty"`
}

// CreateUserRequest is the body for POST /console/useraccounts/create.
type CreateUserRequest struct {
	Email       string  `json:"email"`
	Password    string  `json:"password"`
	Firstname   *string `json:"firstname,omitempty"`
	Lastname    *string `json:"lastname,omitempty"`
	CustomerID  int64   `json:"customerId,omitempty"`
	WorkspaceID int64   `json:"workspaceId,omitempty"`
}

// UpdateUserRequest is the body for POST /console/useraccounts/update.
type UpdateUserRequest struct {
	GlobalID    uuid.UUID `json:"globalId"`
	Email       *string   `json:"email,omitempty"`
	Firstname   *string   `json:"firstname,omitempty"`
	Lastname    *string   `json:"lastname,omitempty"`
	State       *string   `json:"state,omitempty"`
	ScimManaged *bool     `json:"scimManaged,omitempty"`
}

// SetPasswordRequest is the body for POST /console/useraccounts/setpassword.
type SetPasswordRequest struct {
	GlobalID uuid.UUID `json:"globalId"`
	Password string    `json:"password"`
}

// AddRoleRequest is the body for POST /console/workspaces/{ws}/users/{u}/roles.
type AddRoleRequest struct {
	RoleID int64 `json:"roleId"`
}

// CreateRoleRequest is the body for POST /console/roles.
type CreateRoleRequest struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	WorkspaceID int64  `json:"workspaceId,omitempty"`
}

// LoginAsRequest is the body for POST /console/useraccounts/{userId}/loginas.
type LoginAsRequest struct {
	AssumedBy  string `json:"assumedBy"`
	CustomerID *int64 `json:"customerId,omitempty"`
}

// LoginAsResponse is the response from the login-as endpoint.
type LoginAsResponse struct {
	AppRedirectURL string `json:"appRedirectUrl"`
}

// SessionInfo is a read-only DTO returned by auth-go's session listing endpoints.
// It is produced by joining sessions with user_accounts, customers, and shards.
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

// SearchUsersRequest is the body for POST /console/useraccounts/search.
type SearchUsersRequest struct {
	Filters []SearchFilter `json:"filters"`
	Size    int            `json:"size,omitempty"`
	PageKey string         `json:"pageKey,omitempty"`
}

// SearchFilter defines a single filter for the search endpoint.
type SearchFilter struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// SearchUsersResponse mirrors the paginated list response shape.
type SearchUsersResponse struct {
	Items   []UserCustomer `json:"items"`
	PageKey string         `json:"pageKey,omitempty"`
}

// Workspace maps to auth-go's workspaces table.
type Workspace struct {
	WorkspaceID int64     `json:"workspaceId"`
	CustomerID  int64     `json:"customerId"`
	Name        string    `json:"name"`
	Enabled     bool      `json:"enabled"`
	Created     time.Time `json:"created"`
	Updated     time.Time `json:"updated"`
}

// WorkspaceUsersLastUpdated is the response DTO from auth-go's
// GET /console/workspaces/users-last-updated endpoint.
type WorkspaceUsersLastUpdated struct {
	WorkspaceID string    `json:"workspaceId"`
	LastUpdated time.Time `json:"lastUpdated"`
}

// APIKeyInfo maps to auth-go's api_keys table (console representation).
type APIKeyInfo struct {
	Name       string `json:"name"`
	Digest     string `json:"digest"`
	UserID     int64  `json:"userId"`
	CustomerID int64  `json:"customerId"`
}
