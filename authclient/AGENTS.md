# Auth Client — `authclient`

A typed HTTP client for auth-go's `/console/*` management routes, `/apikeys/all`, and OAuth2 vault endpoints. Shares canonical wire DTOs from `orcacommon/authapi` so callers incur **no runtime dependency** on auth-go (moved from `orcaagents/service/authclient`).

---

## Responsibility

- Provide a `Client` that calls auth-go's existing `/console/*` management endpoints, `/apikeys/all`, and OAuth2 vault routes
- Use canonical wire DTOs from `orcacommon/authapi` (type aliases in `types.go`) plus local response projections, with no `auth-go` import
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

## Route Families

Exact method-to-route wiring lives in `client.go` (console, API keys, MCP OAuth grants, invitations) and `oauth2.go` (OAuth2 vault); consult those files rather than maintaining a duplicate table here. Families:

- `/console/useraccounts` — list (`workspaceId` / `includeSystem` query), `/search`, `/create`, `/update`, `/setpassword`, `/{id}` get, `/{id}/hastotpconfig` (GET) and `/{id}/topt` (DELETE) for TOTP, `/{id}/loginas` (POST), `/{id}/sessions`, `/{id}/roles` (list/add/remove role via role ID in path), `/{id}/mcpoauth-grants` (list) and `/{id}/mcpoauth-grants/{familyId}` (DELETE).
- `/console/sessions`, `/console/workspaces/{id}/sessions`, `/console/customers/{id}/sessions` — session listings.
- `/console/workspaces` — list, `/{id}` resolve customer, `/users-last-updated`, `/{id}/rolemembers`.
- `/console/customers` — list, `/{id}` get and PATCH update.
- `/console/roles` — list, POST create, `DELETE /{id}`, `/{id}/members?workspaceId=`.
- `/console/invitations` — GET list (`status`, `email` filters), GET `/{id}`, POST create (201), POST `/{id}/resend`, DELETE `/{id}`.
- `/apikeys/all` — `GET` returning `map[string]APIKeyInfo` (`ListAllAPIKeys`); note it sits outside `/console/*` but uses the same bare-JSON convention.
- OAuth2 vault (outside `/console/*`, `oauth2.go`): `GET /oauth2/token` (fetch token or check credential; 404 maps to nil result), `GET /oauth2/authorize` (builds authorize URL with `successURL` query), `DELETE /oauth2/credentials` (revoke by provider/key query params).

---

## DTO Types

Canonical wire structs and enums in `types.go` are **type aliases** to `orcacommon/authapi`,
which is also the source of `auth-go/internal/model` aliases. Because struct names and
JSON tags are identical, wire compatibility holds on both sides without duplicating definitions.
Renamed request types keep `Deprecated` alias names (`CreateUserRequest`, `UpdateCustomerRequest`, etc.).

`Customer`, `UserCustomer`, and `SearchUsersResponse` remain local response projections with the
fields `authclient` consumers read. Extra JSON fields from auth-go are ignored on decode. `Password`
and `LastPasswordResetJTI` carry `json:"-"` in `authapi.UserAccount` and never serialize.

---

## Package Layout

| File | Purpose |
|------|---------|
| `client.go` | `Client` struct, `New()`, `APIError`, console/API-key/grant/invitation methods, `do`/`postJSON`/`getJSON` helpers |
| `oauth2.go` | OAuth2 vault token/authorize/credential methods and query helpers |
| `types.go` | Aliases to `authapi` canonical DTOs, deprecated request aliases, and local response projections |
| `client_test.go` | HTTP tests against real httptest servers |

---

## Boundaries

**Never:**
- Import `github.com/visdomtech/auth-go/internal/...` — Go's `internal/` rule
  blocks it. The runtime dependency on auth-go must stay `//go:build local` only
  (the devserver import in `cmd/localdev/local.go`).
- Assume the `{"success":...}` wrapper — console endpoints return **bare JSON**.
  If auth-go ever switches console responses to the wrapper, this client must change.
- Add auth-go as a runtime dependency — `authclient` imports only stdlib, `orcacommon/authapi`, `orcacommon/utils`, and `github.com/google/uuid`.
- Duplicate identity state in orcaagents — auth-go is the single source of truth;
  orcaagents' `service/db.Authorize` stays read-only.

**Always:**
- Keep DTO JSON tags in sync with auth-go's `internal/model`.
- Wrap errors with `fmt.Errorf("verb noun: %w", err)`.
- Run `go test -race ./authclient/...` before commits.
