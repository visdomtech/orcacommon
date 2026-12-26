# Auth Client — `authclient`

A typed HTTP client for auth-go's `/console/*` management routes and OAuth2 vault endpoints. Owns its own DTO mirror so callers incur **no runtime dependency** on auth-go (moved from `orcaagents/service/authclient`).

---

## Responsibility

- Provide a `Client` that calls auth-go's existing `/console/*` management endpoints
- Mirror auth-go's `internal/model` DTO types locally (no `auth-go/internal` import)
- Handle the **bare-JSON** response format used by console endpoints (NOT the
  `{"success":...}` wrapper used by `/auth/*` endpoints)
- Turn non-2xx responses into `*APIError{StatusCode, Message}` (`errors.As`-friendly; formats `status %d: %s` or `status %d`)
- Bound response reads (`16 MiB` 2xx payloads, `1 MiB` error bodies) and drain/close bodies via `utils`

---

## `Client` Struct

```go
type Client struct {
    baseURL    string
    httpClient *http.Client
}

func New(baseURL string, httpClient *http.Client) (*Client, error)
```

- `New` validates `baseURL` via `utils.ValidateBaseURL` (error prefixed `authclient:`) and uses `httpClient` or a default client with a 30s HTTP timeout when nil.
- Safe for concurrent use (the underlying `*http.Client` is goroutine-safe).

---

## Method → Route Mapping

| Method | HTTP | auth-go Route |
|--------|------|---------------|
| `ListUsers(ctx)` | GET | `/console/useraccounts` |
| `ListUsersByWorkspace(ctx, workspaceID)` | GET | `/console/useraccounts?workspaceId={id}` |
| `SearchUsers(ctx, req)` | POST | `/console/useraccounts/search` |
| `GetUser(ctx, userID)` | GET | `/console/useraccounts/{userId}` |
| `CreateUser(ctx, req)` | POST | `/console/useraccounts/create` |
| `UpdateUser(ctx, req)` | POST | `/console/useraccounts/update` |
| `SetPassword(ctx, req)` | POST | `/console/useraccounts/setpassword` |
| `HasTOTP(ctx, userID)` | GET | `/console/useraccounts/{userId}/hastotpconfig` |
| `RemoveTOTP(ctx, userID)` | DELETE | `/console/useraccounts/{userId}/topt` |
| `LoginAs(ctx, userID, req)` | POST | `/console/useraccounts/{userId}/loginas` |
| `ListSessions(ctx)` | GET | `/console/sessions` |
| `ListSessionsByUser(ctx, userID)` | GET | `/console/useraccounts/{userId}/sessions` |
| `ListSessionsByCustomer(ctx, customerID)` | GET | `/console/customers/{customerId}/sessions` |
| `ListSessionsByWorkspace(ctx, workspaceID)` | GET | `/console/workspaces/{workspaceId}/sessions` |
| `ResolveCustomerID(ctx, workspaceID)` | GET | `/console/workspaces/{workspaceId}` |
| `GetWorkspacesUsersLastUpdated(ctx)` | GET | `/console/workspaces/users-last-updated` |
| `ListWorkspaces(ctx)` | GET | `/console/workspaces` |
| `ListCustomers(ctx)` | GET | `/console/customers` |
| `GetCustomer(ctx, customerID)` | GET | `/console/customers/{customerId}` |
| `UpdateCustomer(ctx, customerID, req)` | PATCH | `/console/customers/{customerId}` |
| `ListRoles(ctx)` | GET | `/console/roles` |
| `CreateRole(ctx, req)` | POST | `/console/roles` |
| `DeleteRole(ctx, roleID)` | DELETE | `/console/roles/{roleId}` |
| `ListRoleMembers(ctx, workspaceID)` | GET | `/console/workspaces/{workspaceId}/rolemembers` |
| `ListMembersForRole(ctx, roleID, workspaceID)` | GET | `/console/roles/{roleId}/members?workspaceId={id}` |
| `ListRolesForUser(ctx, workspaceID, userID)` | GET | `/console/workspaces/{workspaceId}/users/{userId}/roles` |
| `AddRole(ctx, workspaceID, userID, req)` | POST | `/console/workspaces/{workspaceId}/users/{userId}/roles` |
| `RemoveRole(ctx, workspaceID, userID, roleID)` | DELETE | `/console/workspaces/{workspaceId}/users/{userId}/roles/{roleId}` |

---

## DTO Mirror

All types in `types.go` mirror auth-go's `internal/model` JSON tags **exactly**.
Field name drift between this mirror and auth-go's actual response will cause
silent zero-value decoding — the e2e tests under `tests/e2e/crud/access_*_test.go` are
the primary guard against this.

Key types: `SessionInfo`, `UserAccount`, `UserAccountWithMFA`, `UserCustomer`, `Customer`
(carries `appHost`), `Workspace`, `WorkspaceUsersLastUpdated`, `Role`, `RoleMember`,
`UserState`, request types (`CreateUserRequest`, etc.).

The `Password` field (`json:"-"` in auth-go) is intentionally omitted from the mirror.

---

## Package Layout

| File | Purpose |
|------|---------|
| `client.go` | `Client` struct, `New()`, `APIError`, typed methods, `do`/`postJSON`/`getJSON` helpers |
| `types.go` | DTO mirror (21 types matching auth-go's `internal/model`) |
| `client_test.go` | Unit tests against mock httptest server (40 tests: 20 methods × happy + error) |

---

## Boundaries

**Never:**
- Import `github.com/visdomtech/auth-go/internal/...` — Go's `internal/` rule
  blocks it. The runtime dependency on auth-go must stay `//go:build local` only
  (the devserver import in `cmd/localdev/local.go`).
- Assume the `{"success":...}` wrapper — console endpoints return **bare JSON**.
  If auth-go ever switches console responses to the wrapper, this client must change.
- Add auth-go as a runtime dependency — `authclient` imports only stdlib, `orcacommon/utils`, and `github.com/google/uuid`.
- Duplicate identity state in orcaagents — auth-go is the single source of truth;
  orcaagents' `service/db.Authorize` stays read-only.

**Always:**
- Keep DTO JSON tags in sync with auth-go's `internal/model`.
- Wrap errors with `fmt.Errorf("verb noun: %w", err)`.
- Run `go test -race ./authclient/...` before commits.
