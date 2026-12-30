package authclient

import "github.com/visdomtech/orcacommon/authapi"

// UserState represents the state of a user account or user-customer relationship.
type UserState = authapi.UserState

const (
	UserStateActive   = authapi.UserStateActive
	UserStateDisabled = authapi.UserStateDisabled
)

// CustomerState represents the state of a customer (canonical in authapi).
type CustomerState = authapi.CustomerState

const (
	CustomerStateActive        = authapi.CustomerStateActive
	CustomerStateDisabled      = authapi.CustomerStateDisabled
	CustomerStateOnboarding    = authapi.CustomerStateOnboarding
	CustomerStatePendingReview = authapi.CustomerStatePendingReview
)

// Customer is a response projection of auth-go's customers table carrying the
// fields used by authclient consumers. Unknown extra JSON fields are ignored.
type Customer struct {
	CustomerID         int64         `json:"customerId"`
	InstanceID         int64         `json:"instanceId"`
	Name               string        `json:"name"`
	AppHost            string        `json:"appHost"`
	State              CustomerState `json:"state"`
	CentralAuthEnabled bool          `json:"centralAuthEnabled"`
}

// Internal VPC session-bridge wire aliases.
type (
	SessionExchangeRequest  = authapi.SessionExchangeRequest
	SessionRenewRequest     = authapi.SessionRenewRequest
	SessionLogoutRequest    = authapi.SessionLogoutRequest
	SessionUserInfoRequest  = authapi.SessionUserInfoRequest
	SessionUserInfo         = authapi.SessionUserInfo
	SessionExchangeResponse = authapi.SessionExchangeResponse
	SessionRenewResponse    = authapi.SessionRenewResponse
	SessionLogoutResponse   = authapi.SessionLogoutResponse
)

// UserAccount is the canonical wire DTO from authapi (includes System).
// Password and LastPasswordResetJTI carry json:"-" and never serialize.
type UserAccount = authapi.UserAccount

// UserAccountWithMFA extends UserAccount with MFA status.
type UserAccountWithMFA = authapi.UserAccountWithMFA

// UserCustomer is a response projection of auth-go's user_customers join rows.
type UserCustomer struct {
	UserAccountID int64        `json:"userAccountId"`
	CustomerID    int64        `json:"customerId"`
	State         UserState    `json:"state"`
	UserAccount   *UserAccount `json:"userAccount,omitempty"`
	Customer      *Customer    `json:"customer,omitempty"`
}

// Role is the canonical wire DTO from authapi (includes WorkspaceID).
type Role = authapi.Role

// RoleMember maps to auth-go's role_members table.
type RoleMember = authapi.RoleMember

// AddRoleRequest is the body for POST /console/workspaces/{ws}/users/{u}/roles.
type AddRoleRequest = authapi.AddRoleRequest

// Canonical request aliases for SDK callers (single-sourced in authapi).
type (
	// Deprecated: use authapi.CustomerUpdateRequest.
	UpdateCustomerRequest = authapi.CustomerUpdateRequest
	// Deprecated: use authapi.CreateAccountRequest.
	CreateUserRequest = authapi.CreateAccountRequest
	// Deprecated: use authapi.UpdateAccountInfoRequest.
	UpdateUserRequest = authapi.UpdateAccountInfoRequest
	// Deprecated: use authapi.UpdatePasswordRequest.
	SetPasswordRequest = authapi.UpdatePasswordRequest
	// Deprecated: use authapi.CreateRoleRequest.
	CreateRoleRequest = authapi.CreateRoleRequest
	// Deprecated: use authapi.ConsoleLoginAsRequest.
	LoginAsRequest = authapi.ConsoleLoginAsRequest
	// Deprecated: use authapi.SearchAccountsRequest (adds IncludeSystem).
	SearchUsersRequest = authapi.SearchAccountsRequest
)

// LoginAsResponse is the response from the login-as endpoint.
type LoginAsResponse = authapi.LoginAsResponse

// SessionInfo is a read-only DTO returned by auth-go's session listing endpoints.
type SessionInfo = authapi.SessionInfo

// SearchFilter defines a single filter for the search endpoint.
type SearchFilter = authapi.SearchFilter

// SearchUsersResponse mirrors the paginated list response shape.
type SearchUsersResponse struct {
	Items   []UserCustomer `json:"items"`
	PageKey string         `json:"pageKey,omitempty"`
}

// Workspace maps to auth-go's workspaces table.
type Workspace = authapi.Workspace

// WorkspaceUsersLastUpdated is the response DTO from auth-go's
// GET /console/workspaces/users-last-updated endpoint.
type WorkspaceUsersLastUpdated = authapi.WorkspaceUsersLastUpdated

// APIKeyInfo maps to auth-go's api_keys table (console representation).
type APIKeyInfo struct {
	Name       string `json:"name"`
	Digest     string `json:"digest"`
	UserID     int64  `json:"userId"`
	CustomerID int64  `json:"customerId"`
}
