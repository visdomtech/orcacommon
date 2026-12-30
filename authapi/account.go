package authapi

import "github.com/google/uuid"

// UpdateAccountInfoRequest is the request body for POST /useraccounts/update.
type UpdateAccountInfoRequest struct {
	GlobalID    uuid.UUID `json:"globalId"`
	Email       *string   `json:"email,omitempty"`
	Firstname   *string   `json:"firstname,omitempty"`
	Lastname    *string   `json:"lastname,omitempty"`
	State       *string   `json:"state,omitempty"`
	ScimManaged *bool     `json:"scimManaged,omitempty"`
}

// UpdatePasswordRequest is the request body for POST /useraccounts/setpassword.
type UpdatePasswordRequest struct {
	GlobalID uuid.UUID `json:"globalId"`
	Password string    `json:"password"`
}

// CustomerUpdateRequest is the request body for PATCH /console/customers/{customerId}.
type CustomerUpdateRequest struct {
	Name               *string        `json:"name,omitempty"`
	State              *CustomerState `json:"state,omitempty"`
	AppHost            *string        `json:"appHost,omitempty"`
	CentralAuthEnabled *bool          `json:"centralAuthEnabled,omitempty"`
}

// CreateAccountRequest is the request body for POST /console/useraccounts/create.
type CreateAccountRequest struct {
	Email       string  `json:"email"`
	Password    string  `json:"password"`
	Firstname   *string `json:"firstname,omitempty"`
	Lastname    *string `json:"lastname,omitempty"`
	CustomerID  int64   `json:"customerId"`
	WorkspaceID int64   `json:"workspaceId"`
}

// LoginAsResponse is the response for login-as endpoints.
type LoginAsResponse struct {
	AppRedirectURL string `json:"appRedirectUrl"`
}

// ConsoleLoginAsRequest is the request body for POST /console/useraccounts/{userId}/loginas.
type ConsoleLoginAsRequest struct {
	AssumedBy  string `json:"assumedBy"`
	CustomerID *int64 `json:"customerId,omitempty"`
}
