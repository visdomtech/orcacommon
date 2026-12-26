package authclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/visdomtech/orcacommon/authapi"
)

// mockAuthServer creates a test server mimicking auth-go's /console/* endpoints.
// It returns bare JSON for success and {"error":"..."} for errors.
func mockAuthServer(t *testing.T, failAll bool) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()

	writeJSON := func(w http.ResponseWriter, status int, data any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(data)
	}
	writeError := func(w http.ResponseWriter, status int, msg string) {
		writeJSON(w, status, map[string]string{"error": msg})
	}
	checkFail := func(w http.ResponseWriter) bool {
		if failAll {
			writeError(w, http.StatusInternalServerError, "mock error")
			return true
		}
		return false
	}

	// POST /console/useraccounts/search
	mux.HandleFunc("POST /console/useraccounts/search", func(w http.ResponseWriter, r *http.Request) {
		if checkFail(w) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"items": []map[string]any{
				{"userAccountId": float64(1), "customerId": float64(10), "state": "ACTIVE", "userAccount": map[string]any{"email": "a@b.com"}},
			},
			"pageKey": "",
		})
	})

	// GET /console/useraccounts
	mux.HandleFunc("GET /console/useraccounts", func(w http.ResponseWriter, r *http.Request) {
		if checkFail(w) {
			return
		}
		writeJSON(w, http.StatusOK, []UserCustomer{
			{UserAccountID: 1, CustomerID: 10, State: UserStateActive, UserAccount: &UserAccount{Email: "a@b.com"}},
		})
	})

	// GET /console/useraccounts/{userId}
	mux.HandleFunc("GET /console/useraccounts/", func(w http.ResponseWriter, r *http.Request) {
		if checkFail(w) {
			return
		}
		path := r.URL.Path
		if strings.HasSuffix(path, "/hastotpconfig") {
			writeJSON(w, http.StatusOK, true)
			return
		}
		if strings.HasSuffix(path, "/sessions") {
			writeJSON(w, http.StatusOK, []map[string]any{
				{"sessionId": "550e8400-e29b-41d4-a716-446655440000", "userAccountId": float64(1), "email": "a@b.com"},
			})
			return
		}
		writeJSON(w, http.StatusOK, UserAccountWithMFA{
			UserAccount:    UserAccount{UserAccountID: 1, Email: "a@b.com"},
			MFATOTPEnabled: true,
		})
	})

	// POST /console/useraccounts/create
	mux.HandleFunc("POST /console/useraccounts/create", func(w http.ResponseWriter, r *http.Request) {
		if checkFail(w) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"globalId": "550e8400-e29b-41d4-a716-446655440000"})
	})

	// POST /console/useraccounts/update
	mux.HandleFunc("POST /console/useraccounts/update", func(w http.ResponseWriter, r *http.Request) {
		if checkFail(w) {
			return
		}
		writeJSON(w, http.StatusOK, 1)
	})

	// POST /console/useraccounts/setpassword
	mux.HandleFunc("POST /console/useraccounts/setpassword", func(w http.ResponseWriter, r *http.Request) {
		if checkFail(w) {
			return
		}
		writeJSON(w, http.StatusOK, struct{}{})
	})

	// DELETE /console/useraccounts/{userId}/topt
	mux.HandleFunc("DELETE /console/useraccounts/", func(w http.ResponseWriter, r *http.Request) {
		if checkFail(w) {
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	// POST /console/useraccounts/{userId}/loginas
	mux.HandleFunc("POST /console/useraccounts/", func(w http.ResponseWriter, r *http.Request) {
		if checkFail(w) {
			return
		}
		writeJSON(w, http.StatusOK, LoginAsResponse{AppRedirectURL: "https://app.example.com/auth/goapp?token=abc"})
	})

	// GET /console/roles
	mux.HandleFunc("GET /console/roles", func(w http.ResponseWriter, r *http.Request) {
		if checkFail(w) {
			return
		}
		writeJSON(w, http.StatusOK, []Role{
			{RoleID: 1, Name: "SYSTEM_ADMIN", Builtin: true},
			{RoleID: 2, Name: "CUSTOMER_ADMIN", Builtin: true},
		})
	})

	// GET /console/workspaces (exact path — list all workspaces).
	mux.HandleFunc("GET /console/workspaces", func(w http.ResponseWriter, r *http.Request) {
		if checkFail(w) {
			return
		}
		writeJSON(w, http.StatusOK, []map[string]any{
			{"workspaceId": float64(10), "customerId": float64(1), "name": "ws-alpha", "enabled": true},
			{"workspaceId": float64(20), "customerId": float64(2), "name": "ws-beta", "enabled": false},
		})
	})

	// GET /console/customers (exact path — list all customers).
	mux.HandleFunc("GET /console/customers", func(w http.ResponseWriter, r *http.Request) {
		if checkFail(w) {
			return
		}
		writeJSON(w, http.StatusOK, []map[string]any{
			{"customerId": float64(1), "name": "cust-alpha", "appHost": "app.example.com", "state": "ONBOARDING"},
			{"customerId": float64(2), "name": "cust-beta", "appHost": "beta.example.com", "state": "ACTIVE"},
		})
	})

	// GET /console/workspaces/{workspaceId}/rolemembers
	mux.HandleFunc("GET /console/workspaces/", func(w http.ResponseWriter, r *http.Request) {
		if checkFail(w) {
			return
		}
		writeJSON(w, http.StatusOK, []RoleMember{
			{RoleMemberID: 1, RoleID: 2, RoleName: "CUSTOMER_ADMIN", UserAccountID: 5, WorkspaceID: 10},
		})
	})

	// POST /console/workspaces/{workspaceId}/users/{userId}/roles (AddRole)
	mux.HandleFunc("POST /console/workspaces/", func(w http.ResponseWriter, r *http.Request) {
		if checkFail(w) {
			return
		}
		writeJSON(w, http.StatusOK, RoleMember{RoleMemberID: 1, RoleID: 2, RoleName: "CUSTOMER_ADMIN", UserAccountID: 5, WorkspaceID: 10})
	})

	// DELETE /console/workspaces/{workspaceId}/users/{userId}/roles/{roleId} (RemoveRole)
	mux.HandleFunc("DELETE /console/workspaces/", func(w http.ResponseWriter, r *http.Request) {
		if checkFail(w) {
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	// GET /console/sessions
	mux.HandleFunc("GET /console/sessions", func(w http.ResponseWriter, r *http.Request) {
		if checkFail(w) {
			return
		}
		writeJSON(w, http.StatusOK, []map[string]any{
			{"sessionId": "550e8400-e29b-41d4-a716-446655440000", "userAccountId": float64(1), "email": "a@b.com"},
		})
	})

	// GET /console/customers/{customerId}/sessions  OR  GET /console/customers/{customerId}
	mux.HandleFunc("GET /console/customers/", func(w http.ResponseWriter, r *http.Request) {
		if checkFail(w) {
			return
		}
		if strings.HasSuffix(r.URL.Path, "/sessions") {
			writeJSON(w, http.StatusOK, []map[string]any{
				{"sessionId": "550e8400-e29b-41d4-a716-446655440000", "userAccountId": float64(1), "email": "a@b.com"},
			})
			return
		}
		// Single customer by ID.
		writeJSON(w, http.StatusOK, map[string]any{
			"customerId": float64(1), "name": "cust-alpha", "appHost": "app.example.com", "state": "ONBOARDING",
		})
	})

	// PATCH /console/customers/{customerId}
	mux.HandleFunc("PATCH /console/customers/", func(w http.ResponseWriter, r *http.Request) {
		if checkFail(w) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"customerId": float64(1), "name": "cust-alpha", "appHost": "app.example.com", "state": "ACTIVE",
		})
	})

	return httptest.NewServer(mux)
}

func testClient(t *testing.T, failAll bool) (*Client, func()) {
	t.Helper()
	srv := mockAuthServer(t, failAll)
	c, err := New(srv.URL, nil)
	if err != nil {
		srv.Close()
		t.Fatalf("New: %v", err)
	}
	return c, srv.Close
}

// --- User CRUD tests ---

func TestListUsers(t *testing.T) {
	c, cleanup := testClient(t, false)
	defer cleanup()
	users, err := c.ListUsers(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(users) != 1 {
		t.Fatalf("got %d users, want 1", len(users))
	}
	if users[0].UserAccount.Email != "a@b.com" {
		t.Errorf("email = %q, want a@b.com", users[0].UserAccount.Email)
	}
}

func TestListUsers_Error(t *testing.T) {
	c, cleanup := testClient(t, true)
	defer cleanup()
	_, err := c.ListUsers(context.Background())
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestGetUser(t *testing.T) {
	c, cleanup := testClient(t, false)
	defer cleanup()
	user, err := c.GetUser(context.Background(), 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if user.Email != "a@b.com" {
		t.Errorf("email = %q, want a@b.com", user.Email)
	}
	if !user.MFATOTPEnabled {
		t.Error("MFATOTPEnabled = false, want true")
	}
}

func TestGetUser_Error(t *testing.T) {
	c, cleanup := testClient(t, true)
	defer cleanup()
	_, err := c.GetUser(context.Background(), 1)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestCreateUser(t *testing.T) {
	c, cleanup := testClient(t, false)
	defer cleanup()
	gid, err := c.CreateUser(context.Background(), CreateUserRequest{Email: "new@b.com", Password: "secret"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gid == "" {
		t.Error("globalId = empty, want non-empty")
	}
}

func TestCreateUser_Error(t *testing.T) {
	c, cleanup := testClient(t, true)
	defer cleanup()
	_, err := c.CreateUser(context.Background(), CreateUserRequest{Email: "new@b.com", Password: "secret"})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestUpdateUser(t *testing.T) {
	c, cleanup := testClient(t, false)
	defer cleanup()
	uid := uuid.New()
	err := c.UpdateUser(context.Background(), UpdateUserRequest{GlobalID: uid, Email: strPtr("updated@b.com")})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestUpdateUser_Error(t *testing.T) {
	c, cleanup := testClient(t, true)
	defer cleanup()
	uid := uuid.New()
	err := c.UpdateUser(context.Background(), UpdateUserRequest{GlobalID: uid})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestSetPassword(t *testing.T) {
	c, cleanup := testClient(t, false)
	defer cleanup()
	uid := uuid.New()
	err := c.SetPassword(context.Background(), SetPasswordRequest{GlobalID: uid, Password: "newpass"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestSetPassword_Error(t *testing.T) {
	c, cleanup := testClient(t, true)
	defer cleanup()
	uid := uuid.New()
	err := c.SetPassword(context.Background(), SetPasswordRequest{GlobalID: uid, Password: "newpass"})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

// --- MFA tests ---

func TestHasTOTP(t *testing.T) {
	c, cleanup := testClient(t, false)
	defer cleanup()
	has, err := c.HasTOTP(context.Background(), 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !has {
		t.Error("has = false, want true")
	}
}

func TestHasTOTP_Error(t *testing.T) {
	c, cleanup := testClient(t, true)
	defer cleanup()
	_, err := c.HasTOTP(context.Background(), 1)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestRemoveTOTP(t *testing.T) {
	c, cleanup := testClient(t, false)
	defer cleanup()
	err := c.RemoveTOTP(context.Background(), 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRemoveTOTP_Error(t *testing.T) {
	c, cleanup := testClient(t, true)
	defer cleanup()
	err := c.RemoveTOTP(context.Background(), 1)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

// --- LoginAs tests ---

func TestLoginAs(t *testing.T) {
	c, cleanup := testClient(t, false)
	defer cleanup()
	resp, err := c.LoginAs(context.Background(), 1, LoginAsRequest{AssumedBy: "admin@b.com"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.AppRedirectURL == "" {
		t.Error("AppRedirectURL = empty, want non-empty")
	}
}

func TestLoginAs_Error(t *testing.T) {
	c, cleanup := testClient(t, true)
	defer cleanup()
	_, err := c.LoginAs(context.Background(), 1, LoginAsRequest{AssumedBy: "admin@b.com"})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

// --- Role tests ---

func TestListRoles(t *testing.T) {
	c, cleanup := testClient(t, false)
	defer cleanup()
	roles, err := c.ListRoles(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(roles) != 2 {
		t.Fatalf("got %d roles, want 2", len(roles))
	}
	if roles[0].Name != "SYSTEM_ADMIN" {
		t.Errorf("role name = %q, want SYSTEM_ADMIN", roles[0].Name)
	}
}

func TestListRoles_Error(t *testing.T) {
	c, cleanup := testClient(t, true)
	defer cleanup()
	_, err := c.ListRoles(context.Background())
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestListRoleMembers(t *testing.T) {
	c, cleanup := testClient(t, false)
	defer cleanup()
	members, err := c.ListRoleMembers(context.Background(), 10)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(members) != 1 {
		t.Fatalf("got %d members, want 1", len(members))
	}
	if members[0].RoleName != "CUSTOMER_ADMIN" {
		t.Errorf("role name = %q, want CUSTOMER_ADMIN", members[0].RoleName)
	}
}

func TestListRoleMembers_Error(t *testing.T) {
	c, cleanup := testClient(t, true)
	defer cleanup()
	_, err := c.ListRoleMembers(context.Background(), 10)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestAddRole(t *testing.T) {
	c, cleanup := testClient(t, false)
	defer cleanup()
	rm, err := c.AddRole(context.Background(), 10, 5, AddRoleRequest{RoleID: 2})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rm.RoleName != "CUSTOMER_ADMIN" {
		t.Errorf("role name = %q, want CUSTOMER_ADMIN", rm.RoleName)
	}
}

func TestAddRole_Error(t *testing.T) {
	c, cleanup := testClient(t, true)
	defer cleanup()
	_, err := c.AddRole(context.Background(), 10, 5, AddRoleRequest{RoleID: 2})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestRemoveRole(t *testing.T) {
	c, cleanup := testClient(t, false)
	defer cleanup()
	err := c.RemoveRole(context.Background(), 10, 5, 2)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRemoveRole_Error(t *testing.T) {
	c, cleanup := testClient(t, true)
	defer cleanup()
	err := c.RemoveRole(context.Background(), 10, 5, 2)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func strPtr(s string) *string { return &s }

// --- Session tests ---

func TestListSessions(t *testing.T) {
	c, cleanup := testClient(t, false)
	defer cleanup()
	sessions, err := c.ListSessions(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(sessions) != 1 {
		t.Fatalf("got %d sessions, want 1", len(sessions))
	}
}

func TestListSessions_Error(t *testing.T) {
	c, cleanup := testClient(t, true)
	defer cleanup()
	_, err := c.ListSessions(context.Background())
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestListSessionsByUser(t *testing.T) {
	c, cleanup := testClient(t, false)
	defer cleanup()
	sessions, err := c.ListSessionsByUser(context.Background(), 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(sessions) != 1 {
		t.Fatalf("got %d sessions, want 1", len(sessions))
	}
}

func TestListSessionsByUser_Error(t *testing.T) {
	c, cleanup := testClient(t, true)
	defer cleanup()
	_, err := c.ListSessionsByUser(context.Background(), 1)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestListSessionsByCustomer(t *testing.T) {
	c, cleanup := testClient(t, false)
	defer cleanup()
	sessions, err := c.ListSessionsByCustomer(context.Background(), 10)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(sessions) != 1 {
		t.Fatalf("got %d sessions, want 1", len(sessions))
	}
}

func TestListSessionsByCustomer_Error(t *testing.T) {
	c, cleanup := testClient(t, true)
	defer cleanup()
	_, err := c.ListSessionsByCustomer(context.Background(), 10)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

// --- SearchUsers tests ---

func TestSearchUsers(t *testing.T) {
	c, cleanup := testClient(t, false)
	defer cleanup()
	resp, err := c.SearchUsers(context.Background(), SearchUsersRequest{
		Filters: []SearchFilter{{Key: "search", Value: "a@b"}},
		Size:    10,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resp.Items) != 1 {
		t.Fatalf("got %d items, want 1", len(resp.Items))
	}
}

func TestSearchUsers_Error(t *testing.T) {
	c, cleanup := testClient(t, true)
	defer cleanup()
	_, err := c.SearchUsers(context.Background(), SearchUsersRequest{
		Filters: []SearchFilter{{Key: "search", Value: "a@b"}},
		Size:    10,
	})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

// --- ListWorkspaces tests ---

func TestListWorkspaces(t *testing.T) {
	c, cleanup := testClient(t, false)
	defer cleanup()
	workspaces, err := c.ListWorkspaces(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(workspaces) != 2 {
		t.Fatalf("got %d workspaces, want 2", len(workspaces))
	}
	if workspaces[0].Name != "ws-alpha" {
		t.Errorf("name = %q, want ws-alpha", workspaces[0].Name)
	}
	if workspaces[0].CustomerID != 1 {
		t.Errorf("customerId = %d, want 1", workspaces[0].CustomerID)
	}
}

func TestListWorkspaces_Error(t *testing.T) {
	c, cleanup := testClient(t, true)
	defer cleanup()
	_, err := c.ListWorkspaces(context.Background())
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

// --- ListCustomers tests ---

func TestListCustomers(t *testing.T) {
	c, cleanup := testClient(t, false)
	defer cleanup()
	customers, err := c.ListCustomers(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(customers) != 2 {
		t.Fatalf("got %d customers, want 2", len(customers))
	}
	if customers[0].AppHost != "app.example.com" {
		t.Errorf("appHost = %q, want app.example.com", customers[0].AppHost)
	}
	if customers[0].State != CustomerStateOnboarding {
		t.Errorf("state = %q, want ONBOARDING", customers[0].State)
	}
	if customers[1].AppHost != "beta.example.com" {
		t.Errorf("appHost = %q, want beta.example.com", customers[1].AppHost)
	}
	if customers[1].State != CustomerStateActive {
		t.Errorf("state = %q, want ACTIVE", customers[1].State)
	}
}

func TestListCustomers_Error(t *testing.T) {
	c, cleanup := testClient(t, true)
	defer cleanup()
	_, err := c.ListCustomers(context.Background())
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

// --- GetCustomer tests ---

func TestGetCustomer(t *testing.T) {
	c, cleanup := testClient(t, false)
	defer cleanup()
	customer, err := c.GetCustomer(context.Background(), 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if customer.CustomerID != 1 {
		t.Errorf("customerId = %d, want 1", customer.CustomerID)
	}
	if customer.Name != "cust-alpha" {
		t.Errorf("name = %q, want cust-alpha", customer.Name)
	}
	if customer.State != CustomerStateOnboarding {
		t.Errorf("state = %q, want ONBOARDING", customer.State)
	}
}

func TestGetCustomer_Error(t *testing.T) {
	c, cleanup := testClient(t, true)
	defer cleanup()
	_, err := c.GetCustomer(context.Background(), 1)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

// --- UpdateCustomer tests ---

func TestUpdateCustomer(t *testing.T) {
	c, cleanup := testClient(t, false)
	defer cleanup()
	state := CustomerStateActive
	customer, err := c.UpdateCustomer(context.Background(), 1, UpdateCustomerRequest{State: &state})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if customer.State != CustomerStateActive {
		t.Errorf("state = %q, want ACTIVE", customer.State)
	}
}

func TestUpdateCustomer_Error(t *testing.T) {
	c, cleanup := testClient(t, true)
	defer cleanup()
	state := CustomerStateActive
	_, err := c.UpdateCustomer(context.Background(), 1, UpdateCustomerRequest{State: &state})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestListUsersWithSystem(t *testing.T) {
	var gotInclude, gotWS string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotInclude = r.URL.Query().Get("includeSystem")
		gotWS = r.URL.Query().Get("workspaceId")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"userAccountId":1,"customerId":2,"state":"ACTIVE","userAccount":{"userAccountId":1,"system":true}}]`))
	}))
	defer srv.Close()

	wsID := int64(2)
	users, err := mustNew(t, srv.URL).ListUsersWithSystem(context.Background(), &wsID, true)
	if err != nil {
		t.Fatalf("ListUsersWithSystem: %v", err)
	}
	if gotInclude != "true" || gotWS != "2" {
		t.Fatalf("query includeSystem=%q workspaceId=%q, want true and 2", gotInclude, gotWS)
	}
	if len(users) != 1 || users[0].UserAccount == nil || !users[0].UserAccount.System {
		t.Fatalf("unexpected users: %+v", users)
	}
}

func TestUserMCPOAuthGrants(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/console/useraccounts/5/mcpoauth-grants":
			_, _ = w.Write([]byte(`[{"familyId":"fam/1","clientId":"c1","clientName":"cli","revoked":false,"active":true}]`))
		case r.Method == http.MethodDelete && r.URL.EscapedPath() == "/console/useraccounts/5/mcpoauth-grants/fam%2F1":
			_, _ = w.Write([]byte(`{"familyId":"fam/1","revoked":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found"}`))
		}
	}))
	defer srv.Close()
	c := mustNew(t, srv.URL)

	grants, err := c.ListUserMCPOAuthGrants(context.Background(), 5)
	if err != nil || len(grants) != 1 || grants[0].FamilyID != "fam/1" {
		t.Fatalf("ListUserMCPOAuthGrants = %+v, %v", grants, err)
	}
	res, err := c.RevokeUserMCPOAuthGrant(context.Background(), 5, "fam/1")
	if err != nil || !res.Revoked || res.FamilyID != "fam/1" {
		t.Fatalf("RevokeUserMCPOAuthGrant = %+v, %v", res, err)
	}
}

func TestInvitations(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/console/invitations":
			if r.URL.Query().Get("status") != "PENDING" || r.URL.Query().Get("email") != "a@b.com" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid status filter"}`))
				return
			}
			_, _ = w.Write([]byte(`[{"invitationId":7,"email":"a@b.com","status":"PENDING","source":"CONSOLE"}]`))
		case r.Method == http.MethodPost && r.URL.Path == "/console/invitations":
			var req map[string]any
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req["email"] != "a@b.com" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"invitation":{"invitationId":7,"email":"a@b.com","status":"PENDING"},"emailSent":true}`))
		case r.Method == http.MethodGet && r.URL.Path == "/console/invitations/7":
			_, _ = w.Write([]byte(`{"invitationId":7,"email":"a@b.com","status":"PENDING"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/console/invitations/7/resend":
			_, _ = w.Write([]byte(`{"invitation":{"invitationId":7,"email":"a@b.com","status":"PENDING"},"emailSent":true}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/console/invitations/7":
			_, _ = w.Write([]byte(`{"invitationId":7,"email":"a@b.com","status":"REVOKED"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := mustNew(t, srv.URL)
	ctx := context.Background()

	list, err := c.ListInvitations(ctx, InvitationListFilter{Status: authapi.InvitationStatusPending, Email: "a@b.com"})
	if err != nil || len(list) != 1 || list[0].InvitationID != 7 {
		t.Fatalf("ListInvitations = %+v, %v", list, err)
	}
	created, err := c.CreateInvitation(ctx, authapi.InvitationCreateRequest{Email: "a@b.com"})
	if err != nil || !created.EmailSent || created.Invitation == nil || created.Invitation.InvitationID != 7 {
		t.Fatalf("CreateInvitation = %+v, %v", created, err)
	}
	got, err := c.GetInvitation(ctx, 7)
	if err != nil || got.Email != "a@b.com" {
		t.Fatalf("GetInvitation = %+v, %v", got, err)
	}
	resent, err := c.ResendInvitation(ctx, 7)
	if err != nil || !resent.EmailSent {
		t.Fatalf("ResendInvitation = %+v, %v", resent, err)
	}
	revoked, err := c.RevokeInvitation(ctx, 7)
	if err != nil || revoked.Status != authapi.InvitationStatusRevoked {
		t.Fatalf("RevokeInvitation = %+v, %v", revoked, err)
	}
}

func mustNew(t *testing.T, baseURL string) *Client {
	t.Helper()
	c, err := New(baseURL, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func TestNewAPIErrorUTF8SafeTruncation(t *testing.T) {
	body := strings.Repeat("a", maxErrorMsgLen-1) + "ééé"
	apiErr := newAPIError(http.StatusBadRequest, []byte(body))
	if !utf8.ValidString(apiErr.Message) {
		t.Fatalf("truncated APIError message is not valid UTF-8")
	}
	if !strings.HasSuffix(apiErr.Message, "...") {
		t.Fatalf("expected ellipsis suffix on truncated message")
	}
}

func TestClientErrorResponseSizeCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(strings.Repeat("e", maxErrorBytes+1024)))
	}))
	defer srv.Close()
	c, err := New(srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = c.getJSON(context.Background(), "/ping", nil)
	if err == nil || !strings.Contains(err.Error(), "size limit") {
		t.Fatalf("expected size-limit APIError message, got %v", err)
	}
}
