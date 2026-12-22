// Package appconfig loads layered JSON configuration for Visdom/Orca
// services.
//
// # Load
//
// Load reads app.default.json from an `fs.FS`. If [Options].Environment is not
// empty, Load also reads app.<environment>.json. Load merges the second file
// over the first. Callers select the environment. A common choice is
// os.Getenv("ENV"):
//
//	//go:embed config/*.json
//	var configFS embed.FS
//
//	sub, err := fs.Sub(configFS, "config")
//	if err != nil {
//		return err
//	}
//
//	cfg, err := appconfig.Load(sub, appconfig.Options{
//		Environment:   os.Getenv("ENV"),
//		Substitutions: map[string]string{"BUILD": build},
//		GCPProjectID:  os.Getenv("GCP_PROJECT_ID"),
//	})
//	if err != nil {
//		return err
//	}
//	defer cfg.Close()
//
//	host, err := cfg.Lookup(ctx, "database.host")
//
// For files on disk, pass os.DirFS:
//
//	cfg, err := appconfig.Load(os.DirFS("/etc/myapp"), appconfig.Options{})
//
// # Substitution
//
// Load scans each source file for ${name} references before JSON decoding.
// Load replaces each reference with the value from [Options].Substitutions.
// Load inserts the value as raw text. The value must be valid JSON for its
// position. Use a quoted string inside a string value. Use a bare number after
// a colon. Substitution does not repeat on inserted values. Use `$${name}` for
// a literal `${name}`. Load removes one leading dollar sign. An escaped
// reference does not need a parameter.
//
// Load fails on these errors:
//   - an undefined parameter
//   - an empty or malformed name
//   - an unterminated reference
//
// The error names the parameter and the file.
//
// # Merge rules
//
// Nested JSON objects merge recursively. Arrays, scalars, and null values in
// the environment file replace the base value. Load adds keys that exist only
// in the environment file. The merged tree is private and immutable.
//
// # Lookup
//
// [Config.Lookup] takes a dot path. Empty paths and empty segments are
// invalid. Strings, numbers, and booleans convert to text. Number literals
// keep their original form. Objects and arrays report [ErrType].
//
// [Config.LookupList] requires an array of strings. It resolves each element
// with the same rules. It returns a new slice.
//
// Lookup errors are sentinels:
//   - [ErrNotFound] for a missing path or an unset environment variable with
//     no fallback
//   - [ErrNull] for a null value
//   - [ErrType] for an unusable shape
//   - [ErrClosed] after Close
//
// Use errors.Is to classify them.
//
// # Typed startup reads
//
// [NewReader] wraps one Config for startup materialization. It returns a
// [Reader] with typed reads and records the first error:
//
//	r := appconfig.NewReader(ctx, cfg)
//	app := AppConfig{
//		Host:     r.String("server.host"),
//		Port:     r.Int("server.port"),
//		Weight:   r.Float32("server.weight"),
//		Timeout:  r.Float64("server.timeout"),
//		Debug:    r.Bool("server.debug"),
//		Origins:  r.Strings("server.origins"),
//	}
//	if err := r.Err(); err != nil {
//		return nil, fmt.Errorf("materialize config: %w", err)
//	}
//
// The Reader does not own the Config. The caller keeps the Close
// responsibility. After the first error, every value method returns its zero
// value without another lookup or resolver call. Int, Float32, Float64, and
// Bool report a path with their conversion error. The Reader is for startup
// materialization and does not support concurrent method calls.
//
// # Value resolvers
//
// Values of the form PREFIX:reference resolve on every lookup:
//
//	ENV:NAME                              environment variable
//	ENV:NAME=fallback                     environment variable with a fallback
//	GCPSECRET:SECRET/VERSION              Secret Manager payload
//	GCPSECRETJSON:SECRET/VERSION/FIELD    scalar field of a JSON payload
//
// Prefix matching ignores case. Lookup trims spaces around the prefix and
// reference. Unknown prefixes return the stored string unchanged. This
// includes URLs such as https://...
//
// ENV reads the variable at lookup time. A variable with an empty value returns
// "". An unset variable reports [ErrNotFound], or returns the fallback when the
// reference has one. The fallback is plain text, can be empty, and can contain
// more "=" characters. Lookup trims spaces around the fallback. Only ENV
// references accept a fallback.
//
// Use a fallback only for non-sensitive settings, such as ports, timeouts, and
// feature flags. A fallback that looks like a real value can hide a broken
// deployment. Never give credentials, connection strings, or endpoints a
// fallback.
//
// GCP secret versions accept latest or a positive number. The `v1` or `V1`
// form in existing dfconfig files is accepted and normalized to 1. GCPSECRETJSON
// returns only a string, number, or boolean field. Other shapes report
// [ErrNotFound], [ErrNull], or [ErrType]. Malformed references fail with a
// descriptive error.
//
// If [Options].DisableGCPSecrets is true, every GCP reference returns the
// stored string. No Secret Manager client is created.
//
// # GCP Secret Manager
//
// [Options].GCPProjectID is required only when enabled GCP resolution first
// needs a client. Load validates a non-empty project ID when GCP is enabled.
// The ID must be 6 to 30 characters. It must start with a lowercase letter.
// It can contain lowercase letters, digits, and hyphens. The client starts
// lazily and serves the whole Config lifetime. `lazy.Lazy` guards startup.
// Concurrent first lookups share one startup attempt. Every lookup calls
// Secret Manager with the caller's context. Payloads are not cached. A rotated
// secret is visible on the next lookup. A failed client startup retries on the
// next lookup, as `lazy.Lazy` describes.
//
// `lazy.Lazy` uses the first caller's context for startup. Pass a context with
// enough lifetime for the first lookup. Do not pass a context that is
// cancelled immediately.
//
// Close is idempotent. It waits for active lookups. It closes only a client
// that already exists. Later lookups return [ErrClosed]. If a close fails, the
// Config stays open. The caller can retry Close.
//
// # Concurrency and logs
//
// Concurrent lookups are safe. The package writes no logs. It never prints the
// merged configuration or resolved values. Errors may name configuration
// paths, secret ids, versions, and resource names. Errors never contain
// payloads.
//
// Lookup holds a read lock while it resolves. Set a deadline on the lookup
// context. Close waits for active lookups. Do not call Close on a request path.
//
// # Differences from Java dfconfig
//
// This package differs from the Java library in several ways:
//   - The caller supplies the environment. Load does not read ENV.
//   - Lookups return sentinel errors. They do not return nullable strings.
//   - Substitution fails fast. Unresolved references do not remain in place.
//   - The caller owns Close. The package does not create a client per lookup.
//   - List lookups require string elements. They do not use unchecked casts.
//   - Numbers keep their literal form.
//   - The merged configuration is never logged.
//
// See docs/adr/0002-adr-appconfig.md for the full decision record.
package appconfig
