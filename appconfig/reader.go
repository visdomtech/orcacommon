package appconfig

import (
	"context"
	"fmt"
	"strconv"
)

// Reader performs typed startup reads against one Config and keeps the first
// error. Once a read fails, later reads return zero values without looking up
// the configuration or calling a resolver.
//
// Reader does not own the Config. The caller keeps the Close responsibility.
// A Reader is intended for startup materialization and does not support
// concurrent method calls. Config retains its own concurrency contract.
type Reader struct {
	ctx    context.Context
	source *Config
	err    error
}

// NewReader returns a Reader that reads from source with ctx. The Reader
// stores the context and the source; it does not copy the configuration tree.
func NewReader(ctx context.Context, source *Config) *Reader {
	return &Reader{ctx: ctx, source: source}
}

// String resolves a dot path to text. It returns "" after an earlier error.
func (r *Reader) String(path string) string {
	if r.err != nil {
		return ""
	}
	value, err := r.source.Lookup(r.ctx, path)
	if err != nil {
		r.err = err
		return ""
	}
	return value
}

// Int resolves a dot path to text and parses it as a base-10 integer. It
// returns 0 after an earlier error or a parse failure.
func (r *Reader) Int(path string) int {
	raw := r.String(path)
	if r.err != nil {
		return 0
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		r.err = fmt.Errorf("%s: expected integer: %w", path, err)
		return 0
	}
	return value
}

// Float32 resolves a dot path to text and parses it as a float32. It accepts
// the strconv.ParseFloat grammar, including NaN, +Inf, -Inf, and hexadecimal
// floating-point values. It returns 0 after an earlier error or a parse
// failure.
func (r *Reader) Float32(path string) float32 {
	raw := r.String(path)
	if r.err != nil {
		return 0
	}
	value, err := strconv.ParseFloat(raw, 32)
	if err != nil {
		r.err = fmt.Errorf("%s: expected float32: %w", path, err)
		return 0
	}
	return float32(value)
}

// Float64 resolves a dot path to text and parses it as a float64. It accepts
// the strconv.ParseFloat grammar, including NaN, +Inf, -Inf, and hexadecimal
// floating-point values. It returns 0 after an earlier error or a parse
// failure.
func (r *Reader) Float64(path string) float64 {
	raw := r.String(path)
	if r.err != nil {
		return 0
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		r.err = fmt.Errorf("%s: expected float64: %w", path, err)
		return 0
	}
	return value
}

// Bool resolves a dot path to text and parses it with strconv.ParseBool. It
// returns false after an earlier error or a parse failure.
func (r *Reader) Bool(path string) bool {
	raw := r.String(path)
	if r.err != nil {
		return false
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		r.err = fmt.Errorf("%s: expected boolean: %w", path, err)
		return false
	}
	return value
}

// Strings resolves a dot path to a string array. It returns nil after an
// earlier error.
func (r *Reader) Strings(path string) []string {
	if r.err != nil {
		return nil
	}
	values, err := r.source.LookupList(r.ctx, path)
	if err != nil {
		r.err = err
		return nil
	}
	return values
}

// Err returns the first error recorded by a value method. It returns nil when
// every read succeeded.
func (r *Reader) Err() error {
	return r.err
}
