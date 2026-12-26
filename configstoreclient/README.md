# configstoreclient

Public Go client for the Visdom config store typed HTTP API. It covers all 15
typed per-tenant routes, the typed-tenant SSE event stream, and all 3
tenant-type-wide scan routes. It uses only the Go standard library and sends
unauthenticated requests for the private network (VPN) perimeter.

The 15 API-key-authenticated base routes, the Redis-compatible RESP interface,
and console administration are out of scope.

For a scriptable command-line client over the 18 request/response SDK methods,
see the [Config Store CLI Guide](../docs/guide/0003-configstore-cli.md).

## Installation

```sh
go get github.com/visdomtech/orcacommon
```

```go
import "github.com/visdomtech/orcacommon/configstoreclient"
```

## Construction

```go
httpClient := &http.Client{Timeout: 10 * time.Second}
client, err := configstoreclient.New("http://auth-service.internal:4568", httpClient)
if err != nil {
    // Invalid base URL.
}
```

`New` requires an absolute `http` or `https` URL with a host and no user info,
query, or fragment. An optional base path is preserved (for example
`http://gateway.internal/auth-service`), and trailing slashes are removed.
When `httpClient` is nil the client uses `http.DefaultClient`, which has no
timeout; passing a caller-configured `*http.Client` with a timeout is
recommended. A client is safe for concurrent use by multiple goroutines after
construction.

## Tenant identity

Every per-tenant method takes a `TenantRef`:

```go
tenant := configstoreclient.TenantRef{
    Type: configstoreclient.TenantTypeWorkspace,
    ID:   "42",
}
```

Available tenant types are `TenantTypeWorkspace`, `TenantTypeUser`,
`TenantTypeCustomer`, `TenantTypeInstance`, `TenantTypeService`, and
`TenantTypeApp`. The client escapes the type and ID as separate URL path
segments but does not validate them; the server enforces its identity rules
(positive integers for `workspace` and `customer`, lowercase UUIDs for `user`,
opaque IDs for the other types) and reports violations as `*APIError` with
status 400.

## Tenant operations

```go
ctx := context.Background()

values := map[string]string{"greeting": "hello"}
written, err := client.SetStrings(ctx, tenant, values, nil)
if err != nil {
    return err
}

stored, err := client.GetStrings(ctx, tenant, "greeting")
if err != nil {
    return err
}
_ = stored["greeting"] // "hello"; missing keys are omitted from the map

created, err := client.SetHashFields(ctx, tenant, "session:1", map[string]string{
    "user": "42",
}, nil)
if err != nil {
    return err
}

value, found, err := client.GetHashField(ctx, tenant, "session:1", "user")
if err != nil {
    return err
}
_, _ = value, found

removed, err := client.DeleteKeys(ctx, tenant, "greeting")
if err != nil {
    return err
}
_ = written + created + removed
```

The per-tenant methods mirror the route table in order: `GetStrings`,
`SetStrings`, `GetHash`, `GetHashField`, `SetHashFields`, `DeleteHashFields`,
`DeleteKeys`, `ExpireKey`, `KeyTTL`, `PersistKey`, `Exists`, `KeyType`,
`ListKeys`, `ExportStrings`, and `ExportHashes`.

## Change events

`SubscribeEvents` opens `GET /configstore/v1/tenants/{tenantType}/{tenantID}/events`
and consumes server-sent events until the context ends, the callback returns an
error, or the stream fails.

```go
ctx, cancel := context.WithCancel(context.Background())
defer cancel()

err := client.SubscribeEvents(ctx, tenant, []string{"frontend.version"},
    func(ev configstoreclient.Event) error {
        log.Printf("config event op=%s key=%s", ev.Op, ev.Key)
        return nil
    })
```

- The `keys` slice filters events by exact key on the server. Pass `nil`, an
  empty slice, or no filter to receive every event for the tenant; use a filter
  when callers do not want unrelated tenant traffic.
- Each event has `Op`, `Key`, and optional `Fields`. The payload never contains
  stored values.
- The method blocks and calls the callback for each matching event. A callback
  error stops the stream and returns the wrapped error.
- `SubscribeEvents` ignores `http.Client.Timeout` for this long-lived request.
  Use the context for cancellation and deadlines.
- The stream is ephemeral. The server keeps no event history. After a
  disconnect, read current values again before you resubscribe.
- A successful response must have a `text/event-stream` content type.
  Non-2xx responses return `*APIError`.
- The client selects events named `config` and ignores other SSE event names.
- Server heartbeats use SSE comment lines. The client ignores them.
- System keys (`system.*`) are reserved for console/admin features. Every
  key-taking method, including `SubscribeEvents` filters, rejects `system.*`
  keys before sending a request with an error wrapping the exported
  `configstoreclient.ErrSystemKey` (use `errors.Is`). The typed HTTP routes
  likewise reject them with `403`, and streams omit `system.*` events.

## TTL semantics

```go
ttlSeconds := int64(600)
_, err = client.SetStrings(ctx, tenant, map[string]string{"greeting": "hello"}, &ttlSeconds)

// ExpireKey takes a plain int64 and always sends ttl_seconds.
expired, err := client.ExpireKey(ctx, tenant, "greeting", 300)
if err != nil {
    return err
}
_ = expired

ttl, err := client.KeyTTL(ctx, tenant, "greeting")
if err != nil {
    return err
}
if ttl.Found && ttl.TTLSeconds != nil {
    _ = *ttl.TTLSeconds // remaining seconds, rounded up; nil for persistent or absent keys
}

persisted, err := client.PersistKey(ctx, tenant, "greeting")
if err != nil {
    return err
}
_ = persisted
```

- `SetStrings` and `SetHashFields` take `*int64`: `nil` omits `ttl_seconds`
  (clearing the expiration for `SetStrings`, preserving any existing
  expiration for `SetHashFields`).
- `ExpireKey` takes a required `int64` and always emits `ttl_seconds`.
- The server rejects zero or negative TTL values; the client does not validate
  them.

## Tenant-type scans and pagination

```go
page, err := client.ListTypeKeys(ctx, configstoreclient.TenantTypeWorkspace, "app:*",
    configstoreclient.PageOptions{Limit: 100})
if err != nil {
    return err
}
for page.Truncated {
    page, err = client.ListTypeKeys(ctx, configstoreclient.TenantTypeWorkspace, "app:*",
        configstoreclient.PageOptions{Limit: 100, Cursor: page.NextCursor})
    if err != nil {
        return err
    }
}
_ = page.Entries // each entry carries its source TenantID and Key
```

`ListTypeKeys`, `ExportTypeStrings`, and `ExportTypeHashes` return entries for
active tenants of one type. `ExportStrings` and `ExportHashes` return entries
for one tenant. Each call returns one page: `Truncated` reports whether more
entries exist and `NextCursor` is an opaque signed value bound to the
operation and the tenant identity (or the tenant type for tenant-type-wide
scans). Pass it back unchanged; the client never interprets or generates
cursors. `PageOptions.Limit` zero uses the server default of 1000 and is
capped at 10000. Automatic pagination is intentionally not provided.

## Errors

```go
var apiErr *configstoreclient.APIError
if errors.As(err, &apiErr) {
    switch apiErr.StatusCode {
    case 400, 403, 404, 409:
        log.Printf("config store rejected the request: %s", apiErr.Message)
    }
}
```

- Non-2xx responses and envelopes whose `success` field is false are returned
  as `*APIError` with `StatusCode` and `Message`.
- `Message` comes from the server `{"error":"..."}` body when present. A non-2xx
  response without a usable message uses the HTTP status text or the numeric
  status code. A false-success envelope without a usable message uses
  `config store request was not successful`. Error bodies are read up to 1 MiB
  and never included raw in errors.
- Transport failures, context cancellation, malformed payloads, and stream
  errors are wrapped errors with the operation name; `errors.Is(err, context.Canceled)`
  and `errors.Is(err, context.DeadlineExceeded)` work. A normal server stream
  close returns an error that wraps `io.EOF`.
- The client does not retry. Large or repeated failures should be handled by
  the caller.

## Server limits and validation

The client forwards values unchanged and leaves validation to the server. The
server limits worth knowing:

- Request bodies are capped at 1 MiB (HTTP 413 above that).
- Batch requests accept at most 1000 keys, fields, or entries (HTTP 400 above
  that).
- A full hash read (`GetHash`) returns at most 1000 fields; read large hashes
  field by field with `GetHashField`.
- A wrong-type key operation returns HTTP 409; an invalid or unknown tenant
  returns HTTP 400, 404, or 403 (suspended); an invalid cursor returns HTTP
  400.
- `SubscribeEvents` sends one `key` query parameter per filter key. The server
  rejects more than 1000 filter keys with HTTP 400.

## Network boundary

These routes rely on the private network (VPN) perimeter. The client never
adds `Authorization` or `X-API-Key` headers. Do not expose the config store
API to the public internet.