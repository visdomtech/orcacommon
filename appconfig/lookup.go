package appconfig

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Lookup resolves a dot-path scalar and applies the standard value resolvers.
//
// Strings, numbers, and booleans convert to text. Objects and arrays report
// ErrType. A missing path reports ErrNotFound, a JSON null reports ErrNull.
// Resolver references are evaluated on every call; unknown prefixes and
// disabled resolvers return the stored string unchanged.
func (c *Config) Lookup(ctx context.Context, path string) (string, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.closed {
		return "", fmt.Errorf("%w: lookup %q", ErrClosed, path)
	}

	value, err := c.value(path)
	if err != nil {
		return "", err
	}

	raw, err := scalarString(value, path)
	if err != nil {
		return "", err
	}
	resolved, err := c.resolve(ctx, raw)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return resolved, nil
}

// LookupList resolves a dot-path array and resolves every element as a
// string. It always returns a new slice. Non-string elements and non-array
// values report ErrType.
func (c *Config) LookupList(ctx context.Context, path string) ([]string, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.closed {
		return nil, fmt.Errorf("%w: lookup %q", ErrClosed, path)
	}

	value, err := c.value(path)
	if err != nil {
		return nil, err
	}

	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("%w: %s is %s, want array", ErrType, path, jsonKind(value))
	}

	resolved := make([]string, len(items))
	for i, item := range items {
		if item == nil {
			return nil, fmt.Errorf("%w: %s[%d]", ErrNull, path, i)
		}
		text, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("%w: %s[%d] is %s, want string", ErrType, path, i, jsonKind(item))
		}
		value, err := c.resolve(ctx, text)
		if err != nil {
			return nil, fmt.Errorf("%s[%d]: %w", path, i, err)
		}
		resolved[i] = value
	}
	return resolved, nil
}

// value walks the configuration tree and returns the value at path.
func (c *Config) value(path string) (any, error) {
	segments, err := splitPath(path)
	if err != nil {
		return nil, err
	}

	var current any = c.root
	for i, segment := range segments {
		object, ok := current.(map[string]any)
		if !ok {
			prefix := strings.Join(segments[:i], ".")
			return nil, fmt.Errorf("%w: %s: %q is not an object", ErrNotFound, path, prefix)
		}
		next, ok := object[segment]
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, path)
		}
		current = next
	}

	if current == nil {
		return nil, fmt.Errorf("%w: %s", ErrNull, path)
	}
	return current, nil
}

// splitPath splits a dot path and rejects empty paths and empty segments.
func splitPath(path string) ([]string, error) {
	if path == "" {
		return nil, fmt.Errorf("%w: empty path", ErrNotFound)
	}
	segments := strings.Split(path, ".")
	for _, segment := range segments {
		if segment == "" {
			return nil, fmt.Errorf("%w: invalid path %q: empty segment", ErrNotFound, path)
		}
	}
	return segments, nil
}

// scalarString converts a JSON scalar to text.
func scalarString(value any, path string) (string, error) {
	switch typed := value.(type) {
	case string:
		return typed, nil
	case json.Number:
		return typed.String(), nil
	case bool:
		return strconv.FormatBool(typed), nil
	default:
		return "", fmt.Errorf("%w: %s is %s, want string, number, or boolean", ErrType, path, jsonKind(value))
	}
}
