package authclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/visdomtech/orcacommon/authapi"
	"github.com/visdomtech/orcacommon/utils"
)

const (
	defaultTimeout  = 30 * time.Second
	maxSuccessBytes = 16 << 20 // 16 MiB — paginated user/session lists
	maxErrorBytes   = 1 << 20  // 1 MiB — non-2xx error bodies
	maxErrorMsgLen  = 4096     // snippet length included in non-2xx APIError
)

// Client calls auth-go's console management API. It is safe for concurrent use.
type Client struct {
	baseURL    string
	httpClient *http.Client
}

// APIError is a non-2xx response returned by auth-go's console API.
type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("status %d: %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("status %d", e.StatusCode)
}

// New constructs a Client for baseURL validated by utils.ValidateBaseURL.
// When httpClient is nil, a client with a 30-second timeout is used.
func New(baseURL string, httpClient *http.Client) (*Client, error) {
	normalized, err := utils.ValidateBaseURL(baseURL)
	if err != nil {
		return nil, fmt.Errorf("authclient: %w", err)
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultTimeout}
	}
	return &Client{
		baseURL:    normalized,
		httpClient: httpClient,
	}, nil
}

// --- User CRUD ---

// ListUsers calls GET /console/useraccounts.
func (c *Client) ListUsers(ctx context.Context) ([]UserCustomer, error) {
	var users []UserCustomer
	if err := c.getJSON(ctx, "/console/useraccounts", &users); err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	return users, nil
}

// ListUsersByWorkspace calls GET /console/useraccounts?workspaceId={workspaceID}.
func (c *Client) ListUsersByWorkspace(ctx context.Context, workspaceID int64) ([]UserCustomer, error) {
	var users []UserCustomer
	path := fmt.Sprintf("/console/useraccounts?workspaceId=%d", workspaceID)
	if err := c.getJSON(ctx, path, &users); err != nil {
		return nil, fmt.Errorf("list users by workspace %d: %w", workspaceID, err)
	}
	return users, nil
}

// ListUsersWithSystem lists user accounts across customers or a workspace,
// passing includeSystem=true so system/service accounts are included.
func (c *Client) ListUsersWithSystem(ctx context.Context, workspaceID *int64, includeSystem bool) ([]UserCustomer, error) {
	q := url.Values{}
	if workspaceID != nil {
		q.Set("workspaceId", strconv.FormatInt(*workspaceID, 10))
	}
	if includeSystem {
		q.Set("includeSystem", "true")
	}
	path := "/console/useraccounts"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var users []UserCustomer
	if err := c.getJSON(ctx, path, &users); err != nil {
		return nil, fmt.Errorf("list users with system: %w", err)
	}
	return users, nil
}

// SearchUsers calls POST /console/useraccounts/search.
// Returns paginated results with an optional pageKey for the next page.
func (c *Client) SearchUsers(ctx context.Context, req authapi.SearchAccountsRequest) (*SearchUsersResponse, error) {
	var resp SearchUsersResponse
	if err := c.postJSON(ctx, "/console/useraccounts/search", req, &resp); err != nil {
		return nil, fmt.Errorf("search users: %w", err)
	}
	return &resp, nil
}

// GetUser calls GET /console/useraccounts/{userId}.
func (c *Client) GetUser(ctx context.Context, userID int64) (*UserAccountWithMFA, error) {
	var user UserAccountWithMFA
	path := fmt.Sprintf("/console/useraccounts/%d", userID)
	if err := c.getJSON(ctx, path, &user); err != nil {
		return nil, fmt.Errorf("get user %d: %w", userID, err)
	}
	return &user, nil
}

// CreateUser calls POST /console/useraccounts/create.
// Returns the new user's global ID.
func (c *Client) CreateUser(ctx context.Context, req authapi.CreateAccountRequest) (string, error) {
	var resp struct {
		GlobalID string `json:"globalId"`
	}
	if err := c.postJSON(ctx, "/console/useraccounts/create", req, &resp); err != nil {
		return "", fmt.Errorf("create user: %w", err)
	}
	return resp.GlobalID, nil
}

// UpdateUser calls POST /console/useraccounts/update.
func (c *Client) UpdateUser(ctx context.Context, req authapi.UpdateAccountInfoRequest) error {
	if err := c.postJSON(ctx, "/console/useraccounts/update", req, nil); err != nil {
		return fmt.Errorf("update user: %w", err)
	}
	return nil
}

// SetPassword calls POST /console/useraccounts/setpassword.
func (c *Client) SetPassword(ctx context.Context, req authapi.UpdatePasswordRequest) error {
	if err := c.postJSON(ctx, "/console/useraccounts/setpassword", req, nil); err != nil {
		return fmt.Errorf("set password: %w", err)
	}
	return nil
}

// --- MFA ---

// HasTOTP calls GET /console/useraccounts/{userId}/hastotpconfig.
func (c *Client) HasTOTP(ctx context.Context, userID int64) (bool, error) {
	var hasTOTP bool
	path := fmt.Sprintf("/console/useraccounts/%d/hastotpconfig", userID)
	if err := c.getJSON(ctx, path, &hasTOTP); err != nil {
		return false, fmt.Errorf("has totp %d: %w", userID, err)
	}
	return hasTOTP, nil
}

// RemoveTOTP calls DELETE /console/useraccounts/{userId}/topt.
func (c *Client) RemoveTOTP(ctx context.Context, userID int64) error {
	path := fmt.Sprintf("/console/useraccounts/%d/topt", userID)
	if err := c.do(ctx, http.MethodDelete, path, nil, nil); err != nil {
		return fmt.Errorf("remove totp %d: %w", userID, err)
	}
	return nil
}

// --- Impersonation ---

// LoginAs calls POST /console/useraccounts/{userId}/loginas.
func (c *Client) LoginAs(ctx context.Context, userID int64, req authapi.ConsoleLoginAsRequest) (*LoginAsResponse, error) {
	var resp LoginAsResponse
	path := fmt.Sprintf("/console/useraccounts/%d/loginas", userID)
	if err := c.postJSON(ctx, path, req, &resp); err != nil {
		return nil, fmt.Errorf("login as %d: %w", userID, err)
	}
	return &resp, nil
}

// --- Roles ---

// ListRoles calls GET /console/roles.
func (c *Client) ListRoles(ctx context.Context) ([]Role, error) {
	var roles []Role
	if err := c.getJSON(ctx, "/console/roles", &roles); err != nil {
		return nil, fmt.Errorf("list roles: %w", err)
	}
	return roles, nil
}

// CreateRole calls POST /console/roles.
func (c *Client) CreateRole(ctx context.Context, req authapi.CreateRoleRequest) (*Role, error) {
	var role Role
	if err := c.postJSON(ctx, "/console/roles", req, &role); err != nil {
		return nil, fmt.Errorf("create role: %w", err)
	}
	return &role, nil
}

// DeleteRole calls DELETE /console/roles/{roleId}.
func (c *Client) DeleteRole(ctx context.Context, roleID int64) error {
	path := fmt.Sprintf("/console/roles/%d", roleID)
	if err := c.do(ctx, http.MethodDelete, path, nil, nil); err != nil {
		return fmt.Errorf("delete role %d: %w", roleID, err)
	}
	return nil
}

// ListRoleMembers calls GET /console/workspaces/{workspaceId}/rolemembers.
func (c *Client) ListRoleMembers(ctx context.Context, workspaceID int64) ([]RoleMember, error) {
	var members []RoleMember
	path := fmt.Sprintf("/console/workspaces/%d/rolemembers", workspaceID)
	if err := c.getJSON(ctx, path, &members); err != nil {
		return nil, fmt.Errorf("list role members %d: %w", workspaceID, err)
	}
	return members, nil
}

// ListMembersForRole calls GET /console/roles/{roleId}/members?workspaceId={workspaceId}.
func (c *Client) ListMembersForRole(ctx context.Context, roleID, workspaceID int64) ([]RoleMember, error) {
	var members []RoleMember
	path := fmt.Sprintf("/console/roles/%d/members?workspaceId=%d", roleID, workspaceID)
	if err := c.getJSON(ctx, path, &members); err != nil {
		return nil, fmt.Errorf("list members for role %d: %w", roleID, err)
	}
	return members, nil
}

// ListRolesForUser calls GET /console/workspaces/{workspaceId}/users/{userId}/roles.
func (c *Client) ListRolesForUser(ctx context.Context, workspaceID, userID int64) ([]RoleMember, error) {
	var members []RoleMember
	path := fmt.Sprintf("/console/workspaces/%d/users/%d/roles", workspaceID, userID)
	if err := c.getJSON(ctx, path, &members); err != nil {
		return nil, fmt.Errorf("list roles for user %d/%d: %w", workspaceID, userID, err)
	}
	return members, nil
}

// AddRole calls POST /console/workspaces/{workspaceId}/users/{userId}/roles.
func (c *Client) AddRole(ctx context.Context, workspaceID, userID int64, req authapi.AddRoleRequest) (*RoleMember, error) {
	var rm RoleMember
	path := fmt.Sprintf("/console/workspaces/%d/users/%d/roles", workspaceID, userID)
	if err := c.postJSON(ctx, path, req, &rm); err != nil {
		return nil, fmt.Errorf("add role %d/%d: %w", workspaceID, userID, err)
	}
	return &rm, nil
}

// RemoveRole calls DELETE /console/workspaces/{workspaceId}/users/{userId}/roles/{roleId}.
func (c *Client) RemoveRole(ctx context.Context, workspaceID, userID, roleID int64) error {
	path := fmt.Sprintf("/console/workspaces/%d/users/%d/roles/%d", workspaceID, userID, roleID)
	if err := c.do(ctx, http.MethodDelete, path, nil, nil); err != nil {
		return fmt.Errorf("remove role %d/%d/%d: %w", workspaceID, userID, roleID, err)
	}
	return nil
}

// --- Sessions ---

// ListSessions calls GET /console/sessions.
func (c *Client) ListSessions(ctx context.Context) ([]SessionInfo, error) {
	var sessions []SessionInfo
	if err := c.getJSON(ctx, "/console/sessions", &sessions); err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	return sessions, nil
}

// ListSessionsByUser calls GET /console/useraccounts/{userId}/sessions.
func (c *Client) ListSessionsByUser(ctx context.Context, userID int64) ([]SessionInfo, error) {
	var sessions []SessionInfo
	path := fmt.Sprintf("/console/useraccounts/%d/sessions", userID)
	if err := c.getJSON(ctx, path, &sessions); err != nil {
		return nil, fmt.Errorf("list sessions by user %d: %w", userID, err)
	}
	return sessions, nil
}

// ListSessionsByCustomer calls GET /console/customers/{customerId}/sessions.
func (c *Client) ListSessionsByCustomer(ctx context.Context, customerID int64) ([]SessionInfo, error) {
	var sessions []SessionInfo
	path := fmt.Sprintf("/console/customers/%d/sessions", customerID)
	if err := c.getJSON(ctx, path, &sessions); err != nil {
		return nil, fmt.Errorf("list sessions by customer %d: %w", customerID, err)
	}
	return sessions, nil
}

// ListSessionsByWorkspace calls GET /console/workspaces/{workspaceID}/sessions.
func (c *Client) ListSessionsByWorkspace(ctx context.Context, workspaceID int64) ([]SessionInfo, error) {
	var sessions []SessionInfo
	path := fmt.Sprintf("/console/workspaces/%d/sessions", workspaceID)
	if err := c.getJSON(ctx, path, &sessions); err != nil {
		return nil, fmt.Errorf("list sessions by workspace %d: %w", workspaceID, err)
	}
	return sessions, nil
}

// ResolveCustomerID calls GET /console/workspaces/{workspaceID} and returns
// the customer_id for the given workspace. Returns an error if the workspace
// is not found.
func (c *Client) ResolveCustomerID(ctx context.Context, workspaceID int64) (int64, error) {
	var ws Workspace
	path := fmt.Sprintf("/console/workspaces/%d", workspaceID)
	if err := c.getJSON(ctx, path, &ws); err != nil {
		return 0, fmt.Errorf("resolve customer for workspace %d: %w", workspaceID, err)
	}
	return ws.CustomerID, nil
}

// GetWorkspacesUsersLastUpdated calls GET /console/workspaces/users-last-updated.
// Returns MAX(user_accounts.updated) per workspace, keyed by workspace ID string.
func (c *Client) GetWorkspacesUsersLastUpdated(ctx context.Context) ([]WorkspaceUsersLastUpdated, error) {
	var items []WorkspaceUsersLastUpdated
	if err := c.getJSON(ctx, "/console/workspaces/users-last-updated", &items); err != nil {
		return nil, fmt.Errorf("get workspaces users-last-updated: %w", err)
	}
	return items, nil
}

// ListWorkspaces calls GET /console/workspaces.
// Assumes < 1000 workspaces; fetches the full collection in one request.
func (c *Client) ListWorkspaces(ctx context.Context) ([]Workspace, error) {
	var workspaces []Workspace
	if err := c.getJSON(ctx, "/console/workspaces", &workspaces); err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}
	return workspaces, nil
}

// ListCustomers calls GET /console/customers.
// Assumes < 1000 customers; fetches the full collection in one request.
func (c *Client) ListCustomers(ctx context.Context) ([]Customer, error) {
	var customers []Customer
	if err := c.getJSON(ctx, "/console/customers", &customers); err != nil {
		return nil, fmt.Errorf("list customers: %w", err)
	}
	return customers, nil
}

// GetCustomer calls GET /console/customers/{customerId}.
func (c *Client) GetCustomer(ctx context.Context, customerID int64) (*Customer, error) {
	var customer Customer
	path := fmt.Sprintf("/console/customers/%d", customerID)
	if err := c.getJSON(ctx, path, &customer); err != nil {
		return nil, fmt.Errorf("get customer %d: %w", customerID, err)
	}
	return &customer, nil
}

// UpdateCustomer calls PATCH /console/customers/{customerId}.
// Returns the updated customer.
func (c *Client) UpdateCustomer(ctx context.Context, customerID int64, req authapi.CustomerUpdateRequest) (*Customer, error) {
	var customer Customer
	path := fmt.Sprintf("/console/customers/%d", customerID)
	if err := c.do(ctx, http.MethodPatch, path, req, &customer); err != nil {
		return nil, fmt.Errorf("update customer %d: %w", customerID, err)
	}
	return &customer, nil
}

// ListAllAPIKeys calls GET /apikeys/all.
// Returns a map of digest → APIKeyInfo for every API key known to auth-go
// (local database merged with any remote key provider).
func (c *Client) ListAllAPIKeys(ctx context.Context) (map[string]APIKeyInfo, error) {
	var keys map[string]APIKeyInfo
	if err := c.getJSON(ctx, "/apikeys/all", &keys); err != nil {
		return nil, fmt.Errorf("list all api keys: %w", err)
	}
	return keys, nil
}

// --- Internal session bridge ---

// ExchangeSession calls POST /sessions/exchange on the internal auth-go API.
func (c *Client) ExchangeSession(ctx context.Context, token, host string) (*SessionExchangeResponse, error) {
	var resp SessionExchangeResponse
	err := c.postJSON(ctx, "/sessions/exchange", SessionExchangeRequest{Token: token, Host: host}, &resp)
	if err != nil {
		return nil, fmt.Errorf("exchange session: %w", err)
	}
	return &resp, nil
}

// RenewSession calls POST /sessions/renew on the internal auth-go API.
func (c *Client) RenewSession(ctx context.Context, refreshToken, host string) (*SessionRenewResponse, error) {
	var resp SessionRenewResponse
	err := c.postJSON(ctx, "/sessions/renew", SessionRenewRequest{RefreshToken: refreshToken, Host: host}, &resp)
	if err != nil {
		return nil, fmt.Errorf("renew session: %w", err)
	}
	return &resp, nil
}

// LogoutSession calls POST /sessions/logout on the internal auth-go API.
func (c *Client) LogoutSession(ctx context.Context, accessToken, refreshToken, host string) (*SessionLogoutResponse, error) {
	var resp SessionLogoutResponse
	err := c.postJSON(ctx, "/sessions/logout", SessionLogoutRequest{AccessToken: accessToken, RefreshToken: refreshToken, Host: host}, &resp)
	if err != nil {
		return nil, fmt.Errorf("logout session: %w", err)
	}
	return &resp, nil
}

// GetSessionUserInfo calls POST /sessions/userinfo on the internal auth-go API.
func (c *Client) GetSessionUserInfo(ctx context.Context, accessToken, refreshToken string) (*SessionUserInfo, error) {
	var resp SessionUserInfo
	err := c.postJSON(ctx, "/sessions/userinfo", SessionUserInfoRequest{AccessToken: accessToken, RefreshToken: refreshToken}, &resp)
	if err != nil {
		return nil, fmt.Errorf("get session user info: %w", err)
	}
	return &resp, nil
}

// --- MCP OAuth grants ---

// ListUserMCPOAuthGrants lists a user's MCP OAuth refresh-token grants via
// GET /console/useraccounts/{userId}/mcpoauth-grants.
func (c *Client) ListUserMCPOAuthGrants(ctx context.Context, userID int64) ([]authapi.MCPOAuthGrant, error) {
	var grants []authapi.MCPOAuthGrant
	path := fmt.Sprintf("/console/useraccounts/%d/mcpoauth-grants", userID)
	if err := c.getJSON(ctx, path, &grants); err != nil {
		return nil, fmt.Errorf("list user mcp oauth grants: %w", err)
	}
	return grants, nil
}

// RevokeUserMCPOAuthGrant revokes one MCP OAuth grant family via
// DELETE /console/useraccounts/{userId}/mcpoauth-grants/{familyId}.
func (c *Client) RevokeUserMCPOAuthGrant(ctx context.Context, userID int64, familyID string) (*authapi.MCPOAuthGrantRevokeResult, error) {
	var res authapi.MCPOAuthGrantRevokeResult
	path := fmt.Sprintf("/console/useraccounts/%d/mcpoauth-grants/%s", userID, url.PathEscape(familyID))
	if err := c.do(ctx, http.MethodDelete, path, nil, &res); err != nil {
		return nil, fmt.Errorf("revoke user mcp oauth grant: %w", err)
	}
	return &res, nil
}

// --- Invitations ---

// InvitationListFilter holds optional query filters for ListInvitations.
// Status must be one of PENDING, REGISTERED, or REVOKED when non-empty.
type InvitationListFilter struct {
	Status authapi.InvitationStatus
	Email  string
}

// ListInvitations lists email invitations via GET /console/invitations.
func (c *Client) ListInvitations(ctx context.Context, filter InvitationListFilter) ([]authapi.EmailInvitation, error) {
	q := url.Values{}
	if filter.Status != "" {
		q.Set("status", string(filter.Status))
	}
	if filter.Email != "" {
		q.Set("email", filter.Email)
	}
	path := "/console/invitations"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var invs []authapi.EmailInvitation
	if err := c.getJSON(ctx, path, &invs); err != nil {
		return nil, fmt.Errorf("list invitations: %w", err)
	}
	return invs, nil
}

// GetInvitation fetches an invitation via GET /console/invitations/{invitationId}.
func (c *Client) GetInvitation(ctx context.Context, invitationID int64) (*authapi.EmailInvitation, error) {
	var inv authapi.EmailInvitation
	path := fmt.Sprintf("/console/invitations/%d", invitationID)
	if err := c.getJSON(ctx, path, &inv); err != nil {
		return nil, fmt.Errorf("get invitation: %w", err)
	}
	return &inv, nil
}

// CreateInvitation creates and sends an invitation via POST /console/invitations.
// auth-go returns HTTP 201 with InvitationSendResponse.
func (c *Client) CreateInvitation(ctx context.Context, req authapi.InvitationCreateRequest) (*authapi.InvitationSendResponse, error) {
	var resp authapi.InvitationSendResponse
	if err := c.postJSON(ctx, "/console/invitations", req, &resp); err != nil {
		return nil, fmt.Errorf("create invitation: %w", err)
	}
	return &resp, nil
}

// ResendInvitation rotates the token and resends an invitation via
// POST /console/invitations/{invitationId}/resend.
func (c *Client) ResendInvitation(ctx context.Context, invitationID int64) (*authapi.InvitationSendResponse, error) {
	var resp authapi.InvitationSendResponse
	path := fmt.Sprintf("/console/invitations/%d/resend", invitationID)
	if err := c.do(ctx, http.MethodPost, path, nil, &resp); err != nil {
		return nil, fmt.Errorf("resend invitation: %w", err)
	}
	return &resp, nil
}

// RevokeInvitation revokes a pending invitation via
// DELETE /console/invitations/{invitationId}.
func (c *Client) RevokeInvitation(ctx context.Context, invitationID int64) (*authapi.EmailInvitation, error) {
	var inv authapi.EmailInvitation
	path := fmt.Sprintf("/console/invitations/%d", invitationID)
	if err := c.do(ctx, http.MethodDelete, path, nil, &inv); err != nil {
		return nil, fmt.Errorf("revoke invitation: %w", err)
	}
	return &inv, nil
}

// --- HTTP helpers ---

// do builds and sends an HTTP request, checks the status, and decodes the
// bare-JSON response into out (if non-nil). Non-2xx responses are decoded
// as {"error":"..."} and returned as *APIError. Response bodies are bounded.
func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	var bodyReader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal body: %w", err)
		}
		bodyReader = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("do request: %w", err)
	}
	defer utils.DrainAndClose(resp.Body)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, err := utils.ReadBounded(resp.Body, maxErrorBytes)
		if err != nil {
			if errors.Is(err, utils.ErrResponseTooLarge) {
				return &APIError{StatusCode: resp.StatusCode, Message: "read error response failed: body exceeds size limit"}
			}
			return &APIError{StatusCode: resp.StatusCode, Message: "read error response failed: body read failed"}
		}
		return newAPIError(resp.StatusCode, respBody)
	}

	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return nil
	}
	respBody, err := utils.ReadBounded(resp.Body, maxSuccessBytes)
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if len(respBody) == 0 {
		return nil
	}
	if err := json.Unmarshal(respBody, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

func newAPIError(status int, body []byte) *APIError {
	var errResp struct {
		Error string `json:"error"`
	}
	msg := ""
	if json.Unmarshal(body, &errResp) == nil && errResp.Error != "" {
		msg = errResp.Error
	} else {
		msg = strings.TrimSpace(string(body))
	}
	if len(msg) > maxErrorMsgLen {
		msg = strings.ToValidUTF8(msg[:maxErrorMsgLen], "") + "..."
	}
	return &APIError{StatusCode: status, Message: msg}
}

func (c *Client) getJSON(ctx context.Context, path string, out any) error {
	return c.do(ctx, http.MethodGet, path, nil, out)
}

func (c *Client) postJSON(ctx context.Context, path string, body, out any) error {
	return c.do(ctx, http.MethodPost, path, body, out)
}
