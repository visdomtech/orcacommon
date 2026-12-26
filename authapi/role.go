package authapi

// Role maps to the roles table.
type Role struct {
	RoleID      int64  `json:"roleId"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Builtin     bool   `json:"builtin"`
	WorkspaceID *int64 `json:"workspaceId"`
}

// RoleMember maps to the role_members table.
type RoleMember struct {
	RoleMemberID  int64  `json:"roleMemberId"`
	RoleID        int64  `json:"roleId"`
	RoleName      string `json:"roleName"`
	UserAccountID int64  `json:"userAccountId"`
	WorkspaceID   int64  `json:"workspaceId"`
	Email         string `json:"email,omitempty"`
}

// AddRoleRequest is the request body for adding a role to a user.
type AddRoleRequest struct {
	RoleID int64 `json:"roleId"`
}

// CreateRoleRequest is the request body for creating a custom role.
type CreateRoleRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	WorkspaceID *int64 `json:"workspaceId,omitempty"`
}
