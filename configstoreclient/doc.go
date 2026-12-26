// Package configstoreclient is a typed Go client for the Visdom config store
// HTTP API.
//
// The client covers all 15 typed per-tenant routes under
// /configstore/v1/tenants/{tenantType}/{tenantID}/..., the typed-tenant SSE
// event stream, and all 3 tenant-type-wide scan routes under
// /configstore/v1/tenant-types/{tenantType}/.... It is meant
// for internal Visdom services that call the auth service over the private
// network.
//
// # Installation
//
//	import "github.com/visdomtech/orcacommon/configstoreclient"
//
// # Construction
//
// Use New with the auth service base URL and an optional caller-owned
// *http.Client:
//
//	httpClient := &http.Client{Timeout: 10 * time.Second}
//	client, err := configstoreclient.New("http://auth-service.internal:4568", httpClient)
//
// When httpClient is nil the client uses http.DefaultClient, which has no
// timeout. Callers should usually pass an HTTP client with a timeout that
// suits their workload. SubscribeEvents ignores the client-level timeout for
// its long-lived stream and uses the request context for lifetime control. It
// selects events named "config" and ignores other event names. New
// rejects base URLs that contain user info, query
// strings, or fragments. A client is safe for concurrent use by multiple
// goroutines after construction.
//
// # Network boundary
//
// These routes are unauthenticated and rely on the private network perimeter
// (VPN). The client never sends Authorization or X-API-Key headers. Do not
// expose the config store API to the public internet.
//
// # Tenants and validation
//
// Every per-tenant method takes a TenantRef with a TenantType and raw ID. The
// client URL-escapes each path segment but does not validate tenant types, IDs,
// batch sizes, TTL values, patterns, cursors, or page limits; the server owns
// those rules and reports violations as an *APIError.
//
// # Pagination
//
// List and export methods return one page per call. Pass the returned cursor
// through PageOptions unchanged to fetch the next page. Cursors are opaque
// signed values bound to the operation and the tenant identity, or to the
// tenant type for tenant-type-wide scans.
//
// # Errors
//
// Non-2xx responses and envelopes whose success field is false are returned as
// *APIError and can be inspected with errors.As. Transport, cancellation, and
// decoding failures are wrapped with the operation name. Context cancellation
// and deadlines propagate through the underlying HTTP request. SubscribeEvents
// wraps callback errors, returns an error wrapping io.EOF when the server
// closes the stream normally, and does not reconnect.
package configstoreclient
