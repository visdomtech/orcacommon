# Using appconfig

`appconfig` loads layered JSON configuration for Visdom/Orca services. It
handles the file layout, substitution, merge, lookup, and resolver wiring so a
service does not have to assemble those pieces itself.

Import path:

```go
github.com/visdomtech/orcacommon/appconfig
```

## At a glance

| API | Purpose |
|---|---|
| `Load(fsys, Options)` | Read `app.default.json`, optionally merge `app.<environment>.json`, and return a `*Config`. |
| `NewReader(ctx, cfg)` | Wrap one `*Config` for typed startup reads with first-error handling. |
| `(*Config).Lookup(ctx, path)` | Return a scalar at a dot path as text. |
| `(*Config).LookupList(ctx, path)` | Return an array of strings at a dot path. |
| `(*Config).Close()` | Release the lazy Secret Manager client. Idempotent. |
| `ErrNotFound`, `ErrNull`, `ErrType`, `ErrClosed` | Sentinel errors for `errors.Is`. |

`Load` reads files and decodes JSON only. It does not read environment
variables or call Secret Manager. Those happen during lookup.

## Quick start

### 1. Add the JSON files

Use `app.default.json` for shared defaults and `app.<environment>.json` for
environment overrides. Both files must contain a JSON object at the root.

`config/app.default.json`:

```json
{
  "server": {
    "host": "localhost",
    "port": 8080
  },
  "database": {
    "host": "ENV:DB_HOST",
    "password": "GCPSECRET:db-password/latest"
  },
  "features": {
    "new_ui": false,
    "allowed_origins": ["https://app.example.com", "ENV:EXTRA_ORIGIN"]
  },
  "build": {
    "version": "${BUILD_VERSION}"
  }
}
```

`config/app.prod.json`:

```json
{
  "server": {
    "host": "api.example.com"
  },
  "features": {
    "new_ui": true
  },
  "logging": {
    "level": "info"
  }
}
```

When `Options.Environment` is `prod`, the merged result keeps
`server.port` and `build.version` from the default file, changes
`server.host` and `features.new_ui`, and adds `logging.level`.

### 2. Load it at startup

The example embeds the files and uses `fs.Sub` so the loader sees
`app.default.json` at its root.

```go
package main

import (
    "context"
    "embed"
    "errors"
    "fmt"
    "io/fs"
    "log/slog"
    "os"
    "time"

    "github.com/visdomtech/orcacommon/appconfig"
)

//go:embed config/*.json
var configFS embed.FS

func main() {
    if err := run(); err != nil {
        slog.Error("service failed", "error", err)
        os.Exit(1)
    }
}

func run() (err error) {
    sub, err := fs.Sub(configFS, "config")
    if err != nil {
        return fmt.Errorf("config filesystem: %w", err)
    }

    cfg, err := appconfig.Load(sub, appconfig.Options{
        Environment:   os.Getenv("ENV"),
        Substitutions: map[string]string{"BUILD_VERSION": "0.1.0"},
        GCPProjectID:  os.Getenv("GCP_PROJECT_ID"),
    })
    if err != nil {
        return fmt.Errorf("load config: %w", err)
    }
    defer func() {
        if cerr := cfg.Close(); cerr != nil {
            err = errors.Join(err, fmt.Errorf("close config: %w", cerr))
        }
    }()

    ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
    defer cancel()

    host, err := cfg.Lookup(ctx, "server.host")
    if err != nil {
        return fmt.Errorf("lookup server.host: %w", err)
    }
    fmt.Println(host)
    return nil
}
```

For files on disk, pass `os.DirFS` instead:

```go
cfg, err := appconfig.Load(os.DirFS("/etc/myapp"), appconfig.Options{
    Environment: os.Getenv("ENV"),
})
```

`GCPProjectID` can be empty when the service does not look up GCP references.
When a GCP reference is looked up with an empty project ID, the lookup fails
with a clear error.

### 3. Look up values

```go
host, err := cfg.Lookup(ctx, "server.host")       // "api.example.com"
port, err := cfg.Lookup(ctx, "server.port")       // "8080"
newUI, err := cfg.Lookup(ctx, "features.new_ui")  // "true"

origins, err := cfg.LookupList(ctx, "features.allowed_origins")
// ["https://app.example.com", <value of EXTRA_ORIGIN>]
```

Check every error. `Lookup` returns text for strings, numbers, and booleans.
Parse numbers with `strconv.Atoi` or `strconv.ParseInt`, and booleans with
`strconv.ParseBool`. `LookupList` returns a new `[]string`; changing the
returned slice does not change the configuration.

### 4. Materialize typed startup config

`NewReader` keeps the consumer's explicit struct literal while removing
repeated parse and first-error plumbing:

```go
func materialize(ctx context.Context, source *appconfig.Config) (*AppConfig, error) {
    r := appconfig.NewReader(ctx, source)
    cfg := &AppConfig{
        Host:       r.String("server.host"),
        Port:       r.Int("server.port"),
        Weight:     r.Float32("server.weight"),
        Timeout:    r.Float64("server.timeout"),
        Debug:      r.Bool("server.debug"),
        Allowed:    r.Strings("features.allowed_origins"),
        DBPassword: r.String("database.password"),
    }
    if err := r.Err(); err != nil {
        return nil, fmt.Errorf("materialize config: %w", err)
    }
    return cfg, nil
}
```

`Reader` stores the context and the source. It does not own the source, so the
caller still calls `Close`. Each value method returns `""`, `0`, `false`, or
`nil` after the first error, and later methods do not look up configuration or
call a resolver. `Int`, `Float32`, `Float64`, and `Bool` add the path to their
conversion errors. The `Reader` is for startup materialization and is not safe
for concurrent method calls; `Config` itself remains safe for concurrent
lookups.

`Float32` and `Float64` use `strconv.ParseFloat` grammar. That includes `NaN`,
`+Inf`, `-Inf`, and hexadecimal floating-point forms such as `0x1p4`. If a
setting must be finite, validate it at the consumer boundary after the
`Reader` returns.

## Files, environment, and merge

### Fixed file names

`Load` always reads `app.default.json` from the `fs.FS` root. If
`Options.Environment` is non-empty, it also reads
`app.<environment>.json`. The overlay is required; a missing overlay is an
error, not a silent fallback.

The environment is caller-supplied. `Load` does not read `ENV` itself, which
keeps process state out of the loader. Pass `os.Getenv("ENV")` or a value from
your service configuration. An empty environment reads only
`app.default.json`; the loader does not infer an environment or auto-detect an
overlay.

Environment names must be a single valid path element. Names containing `/`,
`\`, or control characters are rejected, as are `.` and `..`. Names such as
`prod`, `staging`, and `prod.us` are valid.

### Merge rules

| Base value | Overlay value | Result |
|---|---|---|
| object | object | Merge recursively, key by key. |
| any value | scalar, array, or null | Overlay value replaces the base value. |
| non-object | object | Overlay object replaces the base value. |
| any value | missing | Base value remains. |
| missing | any value | Overlay value is added. |

Arrays are replaced whole, not merged element by element. A `null` overlay
replaces the base value with null, so a later lookup at that path returns
`ErrNull`. There is no delete operation.

Both files must decode to a JSON object. An overlay of `{}` is valid and leaves
the default tree unchanged.

## Substitution

`${name}` substitution runs on the raw JSON text before decoding. This lets a
substitution supply a string, number, object, or array, not just a string
fragment.

`Options.Substitutions` maps names to raw JSON text. The loader inserts the
value verbatim; it does not JSON-escape it. The value must therefore be valid
JSON for the position where the reference appears:

```json
{
  "build": {
    "version": "${BUILD_VERSION}"
  },
  "server": {
    "port": ${PORT}
  },
  "limits": ${LIMITS}
}
```

With:

```go
appconfig.Options{
    Substitutions: map[string]string{
        "BUILD_VERSION": "0.1.0",
        "PORT":          "8080",
        "LIMITS":        `{"cpu":2,"memory":"1Gi"}`,
    },
}
```

the decoded values are a string `"0.1.0"`, a number `8080`, and an object. If a
reference stands alone as a JSON value, include the quotes or braces in the
substitution value. If it sits inside a JSON string, supply the string content
and escape quotes and backslashes as JSON requires.

Substitution is not recursive. A value containing `${OTHER}` is inserted as
literal text and is not scanned again. The same substitutions map is applied to
both the default and overlay files before they are merged.

Use `$${name}` for a literal `${name}`. The loader removes one leading dollar
sign. An escaped reference does not need a substitution entry:

```json
{
  "message": "Use $${PLACEHOLDER} in templates"
}
```

This decodes to `Use ${PLACEHOLDER} in templates`.

Substitution fails `Load` when a named parameter is undefined, a name is empty
or malformed, or a reference is unterminated. The error names the parameter and
the file.

## Lookup

`Lookup` takes a dot path. Path segments are case-sensitive and are split on
`.`:

- `database.host` reads the `host` field inside `database`.
- `spaced key` is valid; spaces inside a key are allowed.
- Array indexes are not supported. Use `LookupList` to read the whole array.
- Keys containing `.` cannot be addressed by a dot path. Treat `.` as a path
  separator and avoid it in key names.
- Empty paths and empty segments are invalid (`ErrNotFound`).

Scalar conversion:

| JSON value | `Lookup` result |
|---|---|
| string | the string |
| number | the original literal text, e.g. `1.2500` stays `1.2500` |
| boolean | `true` or `false` |
| null | `ErrNull` |
| object or array | `ErrType` |

`LookupList` requires an array whose elements are strings. It resolves each
element with the same resolver rules, returns a new slice, and reports the
failing index in the error. A non-array value or a non-string element is
`ErrType`; a null element is `ErrNull`; an empty array returns an empty,
non-nil slice.

### Sentinel errors

Use `errors.Is`; lookup errors wrap the sentinel with path and context.

```go
switch {
case errors.Is(err, appconfig.ErrNotFound):
    // Missing path, unset ENV variable with no fallback, or empty path/segment.
case errors.Is(err, appconfig.ErrNull):
    // The path or list element is JSON null.
case errors.Is(err, appconfig.ErrType):
    // The value has the wrong shape for this lookup.
case errors.Is(err, appconfig.ErrClosed):
    // Close has completed.
}
```

Malformed resolver references and invalid project IDs produce descriptive
errors that are not one of these sentinels. An `ENV` variable that is set to an
empty value returns `""`, not `ErrNotFound`.

## Value resolvers

String values with a recognized `PREFIX:reference` form resolve on every
lookup:

| Stored value | Resolves to |
|---|---|
| `ENV:DB_HOST` | The current value of `DB_HOST`. |
| `ENV:LOG_LEVEL=info` | The current value of `LOG_LEVEL`, or `info` when `LOG_LEVEL` is unset. |
| `GCPSECRET:db-password/latest` | The full payload of the secret version. |
| `GCPSECRETJSON:service-account/2/client_email` | One top-level scalar field from the JSON payload. |
| `https://example.com` | The stored string, unchanged. |
| `unknown:value` | The stored string, unchanged. |

Prefix matching is case-insensitive and spaces around the prefix and reference
are trimmed. A value without a colon, or with an unrecognized prefix, is
returned unchanged. Resolvers do not chain: the result of one resolver is not
resolved again.

### `ENV`

`ENV:NAME` reads the variable at lookup time. An unset variable reports
`ErrNotFound`; a variable set to an empty value returns `""`. Variable names
must be non-empty and must not contain whitespace.

`ENV:NAME=fallback` returns the fallback text when the variable is unset. A
set variable wins, even when it is set to an empty value. The fallback is
plain text and can contain more `=` characters, such as `--mode=fast`.
Spaces around the fallback are trimmed. An empty fallback, `ENV:NAME=`, is
valid and returns `""`. Only `ENV` references accept a fallback.

Substitution applies to the whole file before decoding. A `${name}` reference
inside a fallback resolves at load, or fails when the parameter is missing.

Use a fallback only for non-sensitive settings, such as ports, timeouts, and
feature flags. A fallback that looks like a real value can hide a broken
deployment. Do not give credentials, connection strings, or endpoints a
fallback.

### `GCPSECRET` and `GCPSECRETJSON`

`GCPSECRET:SECRET/VERSION` returns the payload as a string.
`GCPSECRETJSON:SECRET/VERSION/FIELD` parses the payload as a JSON object and
returns one top-level field. The field is a literal key, not a dot path; nested
JSON paths are not supported. The field must be a string, number, or boolean:
missing fields report `ErrNotFound`, null fields `ErrNull`, and object or array
fields `ErrType`.

Secret IDs may contain letters, digits, hyphens, and underscores. Versions may
be `latest`, a positive number such as `1` or `7`, or the `v1`/`V1` form used by
existing dfconfig files; the letter form is normalized to the numeric version.
`0`, `01`, and `LATEST` are invalid.

`GCPSECRET` and `GCPSECRETJSON` require `Options.GCPProjectID`. `Load` validates
a non-empty project ID when GCP resolution is enabled. The ID must be 6 to 30
characters, start with a lowercase letter, contain only lowercase letters,
digits, and hyphens, and end with a letter or digit. An empty project ID is
allowed until the first GCP lookup; that lookup then fails with a required-ID
error.

The Secret Manager client uses Application Default Credentials, including
`GOOGLE_APPLICATION_CREDENTIALS` when set. The calling identity needs permission
to access the secret version (the `secretmanager.versions.access` permission).

The client is created lazily and shared for the lifetime of the `Config`.
Concurrent first lookups share one startup attempt; a failed startup retries on
the next lookup. Every GCP lookup calls Secret Manager with the caller's
context. Payloads are not cached, so a rotated secret is visible on the next
lookup. Give the first lookup a context with enough lifetime for client startup,
and use a deadline for every lookup that may reach Secret Manager.

Set `Options.DisableGCPSecrets` to `true` to leave `GCPSECRET` and
`GCPSECRETJSON` values as raw strings and avoid creating a client. This is useful
for local tests and offline development.

Resolver and lookup errors may name configuration paths, secret IDs, versions,
and resource names. They never contain secret payloads. Do not log resolved
values or `Options.Substitutions`; the package itself writes no logs.

## Lifecycle and concurrency

- Treat `*Config` as a process-level singleton. It contains a mutex and must not
  be copied after first use.
- Concurrent lookups are safe.
- `Close` is idempotent. It waits for active lookups, closes an already-created
  Secret Manager client, and makes later lookups return `ErrClosed`. It does not
  create a client just to close it.
- If a client close fails, `Close` returns the error and leaves the `Config`
  open so the caller can retry.
- `Lookup` holds a read lock while it resolves, including while it waits on
  Secret Manager. Set a deadline on the lookup context, and do not call `Close`
  on a request path.

## Testing

Use a real in-memory filesystem; the package has no mocks, stubs, or test-only
seams.

```go
func TestConfig(t *testing.T) {
    fsys := fstest.MapFS{
        "app.default.json": &fstest.MapFile{
            Data: []byte(`{"host":"ENV:DB_HOST"}`),
        },
    }

    t.Setenv("DB_HOST", "localhost")

    cfg, err := appconfig.Load(fsys, appconfig.Options{})
    if err != nil {
        t.Fatal(err)
    }
    t.Cleanup(func() {
        if err := cfg.Close(); err != nil {
            t.Errorf("close config: %v", err)
        }
    })

    got, err := cfg.Lookup(context.Background(), "host")
    if err != nil {
        t.Fatal(err)
    }
    if got != "localhost" {
        t.Fatalf("host = %q, want localhost", got)
    }
}
```

If a fixture contains GCP references, set `DisableGCPSecrets: true` unless the
test is an intentional live-boundary test. Unit tests can cover file loading,
merge, substitution, paths, and `ENV`; Secret Manager access needs a real
environment and credentials.

## Differences from Java dfconfig

| Area | Java dfconfig | Go appconfig |
|---|---|---|
| Environment | Reads `ENV` internally. | Caller passes `Options.Environment`. |
| Missing or null value | Returns `null`. | Returns `ErrNotFound` or `ErrNull`. |
| Substitution | Leaves unresolved references in place. | Fails `Load` with the parameter and file. |
| Secret client | New client per resolution, closed per call. | One lazy client per `Config`, closed by `Close`. |
| List lookup | Casts to `List<String>`. | Requires string elements and returns a new slice. |
| Numbers | Jackson numeric types. | Text preserves the JSON number literal. |

See [`docs/adr/0002-adr-appconfig.md`](../adr/0002-adr-appconfig.md) for the rationale and
trade-offs behind these choices.

## Common startup errors

| Error fragment | Cause and fix |
|---|---|
| `read app.default.json` | The `fs.FS` root does not contain the default file. Check `fs.Sub` or `os.DirFS`. |
| `read app.prod.json` | `Environment` is set but the overlay file is missing. Add the file or leave `Environment` empty. |
| `substitution parameter "X" is not defined` | Add `X` to `Options.Substitutions`, or escape the reference with `$${X}`. |
| `root value must be a JSON object` | Wrap the file contents in a JSON object. |
| `trailing JSON value after root object` | Each file must contain exactly one JSON object. |
| `invalid GCPProjectID` | Fix the project ID shape, or set `DisableGCPSecrets` for offline use. |
| `GCPProjectID is required` | Set `Options.GCPProjectID` before looking up GCP references. |
| `config is closed` | A lookup ran after `Close`; finish lookups before shutdown. |
