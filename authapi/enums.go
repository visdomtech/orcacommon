// Package authapi defines canonical auth-go console wire DTOs shared by
// auth-go (via internal/model type aliases) and SDK clients such as
// orcacommon/authclient. Struct names and JSON tags match auth-go's console
// wire contract exactly so schema names stay stable across packages.
package authapi

// UserState represents the state of a user account or user-customer relationship.
type UserState string

const (
	UserStateActive   UserState = "ACTIVE"
	UserStateDisabled UserState = "DISABLED"
)

// CustomerState represents the state of a customer.
type CustomerState string

const (
	CustomerStateActive        CustomerState = "ACTIVE"
	CustomerStateDisabled      CustomerState = "DISABLED"
	CustomerStateOnboarding    CustomerState = "ONBOARDING"
	CustomerStatePendingReview CustomerState = "PENDING_REVIEW"
)
