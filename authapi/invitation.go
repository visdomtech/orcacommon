package authapi

import (
	"time"

	"github.com/google/uuid"
)

// InvitationStatus represents the state of an email invitation.
type InvitationStatus string

const (
	InvitationStatusPending    InvitationStatus = "PENDING"
	InvitationStatusRegistered InvitationStatus = "REGISTERED"
	InvitationStatusRevoked    InvitationStatus = "REVOKED"
)

// InvitationSource indicates how the invitation was created.
type InvitationSource string

const (
	// InvitationSourceSelfServe marks an invitation the applicant requested
	// themselves. It only proves mailbox possession, so completing it does not
	// grant session eligibility.
	InvitationSourceSelfServe InvitationSource = "SELF_SERVE"
	// InvitationSourceConsole marks an invitation sent by an administrator.
	// It carries approval and grants session eligibility on completion.
	InvitationSourceConsole InvitationSource = "CONSOLE"
)

// EmailInvitation is the console-facing DTO for an email invitation record.
type EmailInvitation struct {
	InvitationID       int64               `json:"invitationId"`
	Email              string              `json:"email"`
	Status             InvitationStatus    `json:"status"`
	Source             InvitationSource    `json:"source"`
	InvitedBy          *string             `json:"invitedBy,omitempty"`
	SendCount          int                 `json:"sendCount"`
	LastSentAt         *time.Time          `json:"lastSentAt,omitempty"`
	ExpiresAt          time.Time           `json:"expiresAt"`
	RegisteredAt       *time.Time          `json:"registeredAt,omitempty"`
	RevokedAt          *time.Time          `json:"revokedAt,omitempty"`
	Created            time.Time           `json:"created"`
	Updated            time.Time           `json:"updated"`
	RegisteredUser     *InvitationUser     `json:"registeredUser,omitempty"`
	RegisteredCustomer *InvitationCustomer `json:"registeredCustomer,omitempty"`
}

// InvitationUser holds the registered user details for an invitation.
type InvitationUser struct {
	UserAccountID int64     `json:"-"`
	GlobalID      uuid.UUID `json:"globalId"`
	Email         string    `json:"email"`
}

// InvitationCustomer holds the created customer details for an invitation.
type InvitationCustomer struct {
	CustomerID int64         `json:"customerId"`
	Name       string        `json:"name"`
	State      CustomerState `json:"state"`
}

// InvitationCreateRequest is the request body for POST /console/invitations.
type InvitationCreateRequest struct {
	Email string `json:"email"`
}

// InvitationSendResponse is the response body for POST /console/invitations
// and POST /console/invitations/{invitationId}/resend.
type InvitationSendResponse struct {
	Invitation *EmailInvitation `json:"invitation"`
	EmailSent  bool             `json:"emailSent"`
}
