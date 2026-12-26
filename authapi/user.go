package authapi

import (
	"time"

	"github.com/google/uuid"
)

// UserAccount maps to the user_accounts table.
type UserAccount struct {
	UserAccountID         int64     `json:"userAccountId"`
	Email                 string    `json:"email"`
	Password              string    `json:"-"`
	GlobalID              uuid.UUID `json:"globalId"`
	State                 UserState `json:"state"`
	Firstname             *string   `json:"firstname,omitempty"`
	Lastname              *string   `json:"lastname,omitempty"`
	Created               time.Time `json:"created"`
	Updated               time.Time `json:"updated"`
	RequirePasswordChange bool      `json:"requirePasswordChange"`
	ScimManaged           bool      `json:"scimManaged"`
	System                bool      `json:"system"`
	LastPasswordResetJTI  *string   `json:"-"`
}

// UserAccountWithMFA extends UserAccount with MFA status from LEFT JOIN.
type UserAccountWithMFA struct {
	UserAccount
	MFATOTPEnabled bool `json:"mfaTotpEnabled"`
}
