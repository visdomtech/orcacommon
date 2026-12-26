package humax

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humamux"
	"github.com/gorilla/mux"
)

const defaultMiddlewareKey = "orca:middleware"

// StatusError serializes errors as {"error": "message"} instead of huma's
// default RFC 9457 ErrorModel ({"title":..., "status":...}).
type StatusError struct {
	Err    string `json:"error"`
	status int
}

func (e *StatusError) GetStatus() int { return e.status }
func (e *StatusError) Error() string  { return e.Err }

// NewStatusError constructs a StatusError with the given HTTP status and message.
func NewStatusError(status int, msg string) *StatusError {
	return &StatusError{Err: msg, status: status}
}

var installOverridesOnce sync.Once

// InstallGlobalOverrides installs huma's global error override (legacy
// {"error": msg} shape, validation 422 collapsed to 400 without detail leaks)
// and sets humamux.MultipartMaxMemory (default 10 MiB when <= 0). Only the first
// call takes effect (first-call-wins); later calls are ignored.
func InstallGlobalOverrides(multipartMaxMemory int64) {
	installOverridesOnce.Do(func() {
		huma.NewError = func(status int, msg string, errs ...error) huma.StatusError {
			if len(errs) > 0 {
				slog.Warn("huma validation error stripped", "status", status, "msg", msg, "details", fmt.Sprintf("%v", errs))
			}
			if status == http.StatusUnprocessableEntity && msg == "validation failed" {
				return &StatusError{status: http.StatusBadRequest, Err: msg}
			}
			return &StatusError{status: status, Err: msg}
		}
		if multipartMaxMemory <= 0 {
			multipartMaxMemory = 10 << 20
		}
		humamux.MultipartMaxMemory = multipartMaxMemory
	})
}

// APIConfig configures humax's Huma configuration and per-router cache.
type APIConfig struct {
	Title          string
	Version        string
	BasePathPrefix string
	// MiddlewareKey is the operation metadata key holding []mux.MiddlewareFunc
	// (default "orca:middleware"). It must match OpDefaults.MiddlewareKey.
	MiddlewareKey string
}

func (c APIConfig) middlewareKey() string {
	if c.MiddlewareKey != "" {
		return c.MiddlewareKey
	}
	return defaultMiddlewareKey
}

func (c APIConfig) openAPIPath() string {
	prefix := strings.TrimSuffix(c.BasePathPrefix, "/")
	return prefix + "/openapi"
}

// DefaultConfig builds a huma.Config with JSON-only formats, disabled docs and
// schemas paths, no $schema CreateHooks, and lenient additional properties.
func DefaultConfig(cfg APIConfig) huma.Config {
	title := cfg.Title
	if title == "" {
		title = "API"
	}
	version := cfg.Version
	if version == "" {
		version = "1.0.0"
	}
	hc := huma.DefaultConfig(title, version)
	hc.OpenAPIPath = cfg.openAPIPath()
	hc.DocsPath = ""
	hc.SchemasPath = ""
	hc.NoFormatFallback = false
	hc.AllowAdditionalPropertiesByDefault = true
	hc.CreateHooks = nil
	hc.Formats = map[string]huma.Format{
		"application/json":         huma.DefaultJSONFormat,
		"application/problem+json": huma.DefaultJSONFormat,
	}
	return hc
}

// NewAPI creates a huma.API on router with DefaultConfig, the OpenAPI spec-path
// normalizer (strips mux regex constraints; panics on path collisions), and the
// per-operation middleware route customizer.
func NewAPI(router *mux.Router, cfg APIConfig) huma.API {
	hc := DefaultConfig(cfg)
	key := cfg.middlewareKey()
	hc.OpenAPI.OnAddOperation = append(hc.OpenAPI.OnAddOperation, func(oapi *huma.OpenAPI, op *huma.Operation) {
		normalized := NormalizeSpecPath(op.Path)
		if normalized == op.Path {
			return
		}
		item := oapi.Paths[op.Path]
		if item == nil {
			return
		}
		if existing := oapi.Paths[normalized]; existing != nil {
			panic(fmt.Sprintf("spec-path collision: %q and %q both normalize to %q", op.Path, normalized, normalized))
		}
		oapi.Paths[normalized] = item
		delete(oapi.Paths, op.Path)
	})

	applyMiddleware := func(op *huma.Operation, route *mux.Route) {
		for metaKey, v := range op.Metadata {
			if metaKey == key {
				continue
			}
			if other, ok := v.([]mux.MiddlewareFunc); ok && len(other) > 0 {
				panic(fmt.Sprintf("humax: %s %s middleware registered under metadata key %q but API expects %q (align APIConfig.MiddlewareKey and OpDefaults.MiddlewareKey)", op.Method, op.Path, metaKey, key))
			}
		}
		v, ok := op.Metadata[key]
		if !ok {
			return
		}
		mws, ok := v.([]mux.MiddlewareFunc)
		if !ok || len(mws) == 0 {
			return
		}
		handler := route.GetHandler()
		for i := len(mws) - 1; i >= 0; i-- {
			handler = mws[i](handler)
		}
		route.Handler(handler)
	}

	adapter := humamux.NewAdapter(router, humamux.WithRouteCustomizer(applyMiddleware))
	return huma.NewAPI(hc, adapter)
}

// RouterCache stores one huma.API per root mux.Router, guarded by a mutex to
// prevent duplicate creation and concurrent map deletion races.
type RouterCache struct {
	cfg  APIConfig
	mu   sync.Mutex
	apis sync.Map // map[*mux.Router]huma.API
}

func NewRouterCache(cfg APIConfig) *RouterCache {
	return &RouterCache{cfg: cfg}
}

// GetOrCreate returns the cached huma.API for router, creating it on first call.
func (c *RouterCache) GetOrCreate(router *mux.Router) huma.API {
	if v, ok := c.apis.Load(router); ok {
		return v.(huma.API)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if v, ok := c.apis.Load(router); ok {
		return v.(huma.API)
	}
	api := NewAPI(router, c.cfg)
	c.apis.Store(router, api)
	return api
}

// Clear drops cached API entries from the map only; it cannot unregister
// routes already added to a mux.Router. Only call before registering on a
// brand-new router — re-creating an API on a reused router registers duplicate
// routes and the original handlers still match first.
func (c *RouterCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.apis.Range(func(k, _ any) bool {
		c.apis.Delete(k)
		return true
	})
}

// NormalizeSpecPath strips mux regex constraints from a path template,
// e.g. /things/{id:[0-9]+} -> /things/{id}.
func NormalizeSpecPath(p string) string {
	result := strings.Builder{}
	for i := 0; i < len(p); i++ {
		if p[i] != '{' {
			result.WriteByte(p[i])
			continue
		}
		end := strings.IndexByte(p[i:], '}')
		if end < 0 {
			result.WriteString(p[i:])
			break
		}
		param := p[i+1 : i+end]
		if colon := strings.IndexByte(param, ':'); colon >= 0 {
			param = param[:colon]
		}
		result.WriteByte('{')
		result.WriteString(param)
		result.WriteByte('}')
		i += end
	}
	return result.String()
}

// OpDefaults provides default MaxBodyBytes, BodyReadTimeout, and extra
// middleware applied to an operation by RegisterOp.
type OpDefaults struct {
	MaxBodyBytes    int64
	BodyReadTimeout time.Duration
	// MiddlewareKey must match APIConfig.MiddlewareKey (default "orca:middleware").
	// A mismatch with the API's key panics during route registration.
	MiddlewareKey string
	Middleware    []mux.MiddlewareFunc
}

// RegisterOp wraps huma.Register applying defaults and appending defaults.Middleware
// to op.Metadata[MiddlewareKey] (default key "orca:middleware").
func RegisterOp[I, O any](api huma.API, op huma.Operation, defaults OpDefaults, handler func(context.Context, *I) (*O, error)) {
	if op.MaxBodyBytes == 0 && defaults.MaxBodyBytes != 0 {
		op.MaxBodyBytes = defaults.MaxBodyBytes
	}
	if op.BodyReadTimeout == 0 {
		op.BodyReadTimeout = defaults.BodyReadTimeout
	}
	if len(defaults.Middleware) > 0 {
		key := defaults.MiddlewareKey
		if key == "" {
			key = defaultMiddlewareKey
		}
		if op.Metadata == nil {
			op.Metadata = map[string]any{}
		}
		merged := []mux.MiddlewareFunc{}
		if existing, ok := op.Metadata[key].([]mux.MiddlewareFunc); ok {
			merged = append(merged, existing...)
		}
		merged = append(merged, defaults.Middleware...)
		op.Metadata[key] = merged
	}
	huma.Register(api, op, handler)
}

// OkResponse is the standard {"status":"ok"} success body.
type OkResponse struct {
	Status string `json:"status" example:"ok"`
}

// MethodNotAllowedHandler returns a CORS-aware 405 handler. OPTIONS requests
// receive preflightStatus (default 200) after setCORS runs.
func MethodNotAllowedHandler(setCORS func(http.ResponseWriter, *http.Request), preflightStatus int) http.HandlerFunc {
	status := preflightStatus
	if status <= 0 {
		status = http.StatusOK
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if setCORS != nil {
			setCORS(w, r)
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "method not allowed"})
	}
}

// NotFoundHandler returns a CORS-aware 404 handler emitting {"error":"not found"}.
func NotFoundHandler(setCORS func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if setCORS != nil {
			setCORS(w, r)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "not found"})
	}
}
