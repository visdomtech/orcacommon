// Package appconfig loads layered JSON configuration for Visdom/Orca
// services.
//
// # Loading
//
// Load reads app.default.json from an `fs.FS` and, when [Options].Environment
// is non-empty, merges app.<environment>.json over the base file. Callers
// select the environment explicitly, typically from ENV:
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
// Every source file is scanned for ${name} references before JSON decoding.
// Values from [Options].Substitutions are inserted verbatim, so they must be
// valid JSON text for the position where they appear (for example a quoted
// string inside a string value, or a bare number after a colon). Substitution
// is not recursive.
//
// An undefined parameter, an empty or malformed name, or an unterminated
// reference fails Load with an error naming the parameter and the file.
//
// # Merge rules
//
// Nested JSON objects merge recursively. Arrays, scalars, and null values in
// the environment file replace the base value. Keys that exist only in the
// environment file are added. The merged tree is private and immutable.
//
// # Lookup
//
// [Config.Lookup] takes a dot path. Empty paths and empty segments are
// invalid. Strings, numbers, and booleans convert to text; number literals
// keep their original form. Objects and arrays report [ErrType].
//
// [Config.LookupList] requires an array of strings, resolves every element
// under the same rules, and returns a new slice.
//
// Lookup errors are sentinels: [ErrNotFound] for a missing path or unset
// environment variable, [ErrNull] for null, [ErrType] for an unusable shape,
// and [ErrClosed] after Close. Use errors.Is to classify them.
//
// # Value resolvers
//
// Values of the form PREFIX:reference are resolved on every lookup:
//
//	ENV:NAME                              environment variable
//	GCPSECRET:SECRET/VERSION              Secret Manager payload
//	GCPSECRETJSON:SECRET/VERSION/FIELD    scalar field of a JSON payload
//
// Prefix matching is case-insensitive. Surrounding spaces around the prefix
// and reference are trimmed. Unknown prefixes, including URLs such as
// https://..., return the stored string unchanged.
//
// ENV reads the variable at lookup time. An unset variable reports
// [ErrNotFound]; a variable set to the empty string returns "".
//
// GCP secret versions accept latest or a positive number. The v1 form used by
// existing dfconfig files is accepted and normalized to 1. GCPSECRETJSON
// returns only a string, number, or boolean field; other shapes report
// [ErrNotFound], [ErrNull], or [ErrType]. Malformed references fail with a
// descriptive error.
//
// When [Options].DisableGCPSecrets is true, every GCPSECRET and GCPSECRETJSON
// reference returns the stored string unchanged and no Secret Manager client
// is created.
//
// # GCP Secret Manager
//
// [Options].GCPProjectID is required only when enabled GCP resolution first
// needs a client. The client is created lazily, reused for the Config
// lifetime, and guarded by `lazy.Lazy`, so concurrent first lookups share one
// startup attempt. Every lookup calls Secret Manager with the caller's
// context; payloads are not cached, so rotated secrets are visible on the next
// lookup. Failed client startup is retried on the next lookup, as described by
// `lazy.Lazy`.
//
// Because `lazy.Lazy` deduplicates concurrent initialization with the first
// caller's context, pass a context with enough lifetime for the first lookup
// (a startup or request context with a deadline, not a context that is
// cancelled immediately).
//
// Close is idempotent, waits for active lookups, and closes only an already
// created client. Later lookups return [ErrClosed].
//
// # Concurrency and logging
//
// Concurrent lookups are safe. The package writes no logs: it never prints the
// merged configuration or resolved values. Errors may name configuration
// paths, secret ids, versions, and resource names, but never payloads.
//
// # Differences from Java dfconfig
//
// This package intentionally differs from the Java library in several ways:
// the environment is supplied explicitly instead of read inside Load;
// lookups return sentinel errors instead of nullable strings; substitution
// fails fast instead of leaving unresolved references in place; the caller
// owns an explicit Close instead of creating a client per lookup; list lookups
// require string elements instead of unchecked casts; numbers keep their
// literal form; and the merged configuration is never logged. See
// docs/adr-appconfig.md for the full decision record.
package appconfig
