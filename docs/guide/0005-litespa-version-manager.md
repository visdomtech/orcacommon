# litespaserver Custom Version Manager Guide

This guide shows how to replace the default version manager in `litespaserver`.
For the design rationale, see the
[version manager ADR](../adr/0005-adr-litespa-version-manager.md).

## What the feature does

`litespaserver.Server` reads the live frontend version through a
`VersionManager`. By default, `NewServer` builds the built-in `Manager`. That
manager uses a static version or the `litespa_settings` table.

Set `Config.VersionManager` to supply an application implementation.
`NewServer` then uses that implementation and skips the built-in `Manager`.

## At a glance

| Method | Purpose |
|---|---|
| `Version(ctx) string` | Return the current version. The server calls it on each request. |
| `ForceRefresh(ctx)` | Reload the version from its backing source. `Server.RefreshVersion` calls it. |
| `SetVersion(ctx, candidate) bool` | Validate and persist a candidate. Return `true` when accepted. |
| `OnChange(fn func())` | Register a callback. The manager runs it after a successful `SetVersion`. |

## Quick start

### 1. Implement the interface

Implementations must be safe for concurrent use. `Version` runs on every
request. Keep it cheap and cache the current value.

```go
type storeManager struct {
    mu        sync.RWMutex
    version   string
    listeners []func()
}

func (m *storeManager) Version(context.Context) string {
    m.mu.RLock()
    defer m.mu.RUnlock()
    return m.version
}

func (m *storeManager) ForceRefresh(ctx context.Context) {
    // Reload from the application store and update the cached value.
    v, err := loadVersion(ctx)
    if err != nil {
        slog.WarnContext(ctx, "version refresh failed", "err", err)
        return
    }
    m.mu.Lock()
    m.version = v
    m.mu.Unlock()
}

func (m *storeManager) SetVersion(ctx context.Context, candidate string) bool {
    if !isPublished(candidate) {
        return false
    }
    if err := saveVersion(ctx, candidate); err != nil {
        return false
    }
    m.mu.Lock()
    m.version = candidate
    listeners := append([]func(){}, m.listeners...)
    m.mu.Unlock()
    for _, fn := range listeners {
        fn()
    }
    return true
}

func (m *storeManager) OnChange(fn func()) {
    m.mu.Lock()
    m.listeners = append(m.listeners, fn)
    m.mu.Unlock()
}

var _ litespaserver.VersionManager = (*storeManager)(nil)
```

Replace `loadVersion`, `isPublished`, and `saveVersion` with calls into the
application store.

### 2. Pass the manager to NewServer

`pool` can be `nil` when `VersionManager` is set. `NewServer` does not build the
built-in `Manager` in that case.

```go
manager := &storeManager{version: initialVersion}
server := litespaserver.NewServer(ctx, nil, litespaserver.Config{
    CDNPrefix:      cdnPrefix,
    StaticPaths:    []string{"/unsubscribed.html", "/assets/**"},
    VersionManager: manager,
})

// Clear cached index.html when a version change commits.
server.Manager().OnChange(server.FlushCache)

// Mount the SPA and an application refresh endpoint.
mux.HandleFunc("/", server.ServeRoot)
mux.HandleFunc("/fever/refresh", func(w http.ResponseWriter, r *http.Request) {
    if !server.Manager().SetVersion(r.Context(), r.URL.Query().Get("version")) {
        http.Error(w, "invalid version", http.StatusUnprocessableEntity)
        return
    }
    w.WriteHeader(http.StatusOK)
})
```

### 3. Refresh and invalidate caches

Call `server.RefreshVersion(ctx)` to reload from the backing source.
`ForceRefresh` does not call `OnChange`. Call `server.FlushCache()` after a
refresh that can change the version.

```go
server.RefreshVersion(ctx)
server.FlushCache()
```

## Behavior and precedence

When `Config.VersionManager` is non-nil, the server uses it for all version
reads. These fields do not configure version resolution: `CDNVersion`,
`DefaultVersion`, `FrontendName`, and `pool`.

When `Config.VersionManager` is nil, the default behavior is unchanged:

1. `EmbeddedContent` non-nil → version locked to `"embedded"`.
2. `CDNVersion` non-empty → fixed version.
3. Otherwise → DB-backed manager with `DefaultVersion` seeding and
   `litespa_settings`.

## Database requirement

Set `Config.VersionManager` to use a custom manager without the
`litespa_settings` table. The built-in DB-backed manager still requires the
table.

## Contract details

- `Version` must return a non-empty version. The server uses the value in CDN
  URLs and the `X-app-version` response header.
- `Version` can run from many goroutines. Protect shared state.
- `SetVersion` owns validation and persistence. Return `false` for a rejected
  candidate.
- Run `OnChange` callbacks after the new version is visible. The built-in
  manager recovers listener panics. Consider the same guard for custom
  listeners.
- `OnChange` callers normally pass `server.FlushCache`. The server caches
  `index.html` per version.
- `ForceRefresh` has no error return. Log the error and keep the last good value
  on failure.

## Use with EmbeddedContent

`Config.VersionManager` takes precedence over the embedded static provider.
`EmbeddedContent` still serves `index.html` and static files from the `fs.FS`.
The version comes from the custom manager.

## Testing

Use a real implementation of `VersionManager` in tests. Do not use mocks. A
small in-memory manager with the real `Server` covers version headers and cache
flush behavior. Pass a `nil` pool to prove the built-in DB manager is not used.

## References

- [ADR: Pluggable Lite SPA Version Manager](../adr/0005-adr-litespa-version-manager.md)
- [litespaserver module notes](../../litespaserver/AGENTS.md)
- Implementation: `litespaserver/version.go`, `litespaserver/serve.go`,
  `litespaserver/litespaserver.go`