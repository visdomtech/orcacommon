package authclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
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

func mustNew(t *testing.T, baseURL string) *Client {
	t.Helper()
	c, err := New(baseURL, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}
