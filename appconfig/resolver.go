package appconfig

import (
	"context"
	"fmt"
	"os"
	"strings"
)

// resolverKind identifies a recognized value resolver.
type resolverKind uint8

const (
	resolverRaw resolverKind = iota
	resolverEnv
	resolverGCPSecret
	resolverGCPSecretJSON
)

// reference is a parsed PREFIX:reference value. fallback applies only to an
// ENV reference that uses the NAME=fallback form.
type reference struct {
	kind        resolverKind
	path        string
	fallback    string
	hasFallback bool
}

// resolve applies the standard value resolvers to a stored string.
// Unknown prefixes return the raw string unchanged.
func (c *Config) resolve(ctx context.Context, raw string) (string, error) {
	ref := parseReference(raw)
	switch ref.kind {
	case resolverEnv:
		return resolveEnv(ref)
	case resolverGCPSecret, resolverGCPSecretJSON:
		return c.resolveGCP(ctx, ref.kind, ref.path, raw)
	default:
		return raw, nil
	}
}

// parseReference splits a value into a resolver kind and reference path.
// Prefix matching is case-insensitive. A value without a colon, or with an
// unknown prefix, is treated as raw text. Only ENV references accept the
// NAME=fallback form. For every other reference, "=" stays in the path.
func parseReference(raw string) reference {
	colon := strings.IndexByte(raw, ':')
	if colon < 0 {
		return reference{kind: resolverRaw}
	}

	prefix := strings.TrimSpace(raw[:colon])
	path := strings.TrimSpace(raw[colon+1:])
	switch strings.ToLower(prefix) {
	case "env":
		name, fallback, ok := strings.Cut(path, "=")
		return reference{
			kind:        resolverEnv,
			path:        name,
			fallback:    strings.TrimSpace(fallback),
			hasFallback: ok,
		}
	case "gcpsecret":
		return reference{kind: resolverGCPSecret, path: path}
	case "gcpsecretjson":
		return reference{kind: resolverGCPSecretJSON, path: path}
	default:
		return reference{kind: resolverRaw}
	}
}

// resolveEnv reads the named environment variable on every call. A set
// variable returns its value, including an empty value. An unset variable
// returns the fallback when the reference has one. Without a fallback, an
// unset variable reports ErrNotFound.
func resolveEnv(ref reference) (string, error) {
	if ref.path == "" {
		return "", fmt.Errorf("appconfig: malformed ENV reference: empty variable name")
	}
	if strings.ContainsAny(ref.path, " \t\r\n") {
		return "", fmt.Errorf("appconfig: malformed ENV reference %q: variable name contains whitespace", ref.path)
	}
	value, ok := os.LookupEnv(ref.path)
	if !ok {
		if ref.hasFallback {
			return ref.fallback, nil
		}
		return "", fmt.Errorf("%w: environment variable %s is not set", ErrNotFound, ref.path)
	}
	return value, nil
}
