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

// resolve applies the standard value resolvers to a stored string.
// Unknown prefixes return the raw string unchanged.
func (c *Config) resolve(ctx context.Context, raw string) (string, error) {
	kind, reference := parseReference(raw)
	switch kind {
	case resolverEnv:
		return resolveEnv(reference)
	case resolverGCPSecret, resolverGCPSecretJSON:
		return c.resolveGCP(ctx, kind, reference, raw)
	default:
		return raw, nil
	}
}

// parseReference splits a value into a resolver kind and reference path.
// Prefix matching is case-insensitive. A value without a colon, or with an
// unknown prefix, is treated as raw text.
func parseReference(raw string) (resolverKind, string) {
	colon := strings.IndexByte(raw, ':')
	if colon < 0 {
		return resolverRaw, ""
	}

	prefix := strings.TrimSpace(raw[:colon])
	reference := strings.TrimSpace(raw[colon+1:])
	switch strings.ToLower(prefix) {
	case "env":
		return resolverEnv, reference
	case "gcpsecret":
		return resolverGCPSecret, reference
	case "gcpsecretjson":
		return resolverGCPSecretJSON, reference
	default:
		return resolverRaw, ""
	}
}

// resolveGCP resolves GCP Secret Manager references. Secret retrieval is
// added with the Secret Manager integration; without it the raw value
// passes through unchanged.
func (c *Config) resolveGCP(ctx context.Context, kind resolverKind, reference, raw string) (string, error) {
	_, _, _ = ctx, kind, reference
	return raw, nil
}

// resolveEnv reads the named environment variable on every call. An unset
// variable reports ErrNotFound; a set empty variable returns "".
func resolveEnv(name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("appconfig: malformed ENV reference: empty variable name")
	}
	if strings.ContainsAny(name, " \t\r\n") {
		return "", fmt.Errorf("appconfig: malformed ENV reference %q: variable name contains whitespace", name)
	}
	value, ok := os.LookupEnv(name)
	if !ok {
		return "", fmt.Errorf("%w: environment variable %s is not set", ErrNotFound, name)
	}
	return value, nil
}
