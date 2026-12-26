package httpserver

import (
	"context"
	"net"
	"net/http"
	"sync"
	"time"
)

const defaultReadHeaderTimeout = 10 * time.Second

type shutdownState struct {
	ch   chan struct{}
	once sync.Once
}

// serverShutdowns associates each *http.Server with a single shutdown channel
// so NewServer and AttachShutdownSignal share one channel per server.
var serverShutdowns sync.Map // map[*http.Server]*shutdownState

type contextKey struct{}

// WithShutdown attaches a server shutdown channel to ctx.
func WithShutdown(ctx context.Context, shutdown <-chan struct{}) context.Context {
	return context.WithValue(ctx, contextKey{}, shutdown)
}

// ShutdownFromContext returns the shutdown channel attached to ctx, or nil.
func ShutdownFromContext(ctx context.Context) <-chan struct{} {
	ch, _ := ctx.Value(contextKey{}).(<-chan struct{})
	return ch
}

// NewServer builds an http.Server with Slowloris-safe ReadHeaderTimeout (default
// 10s when zero) and ConnContext + RegisterOnShutdown wiring so long-lived SSE
// handlers can select on ShutdownFromContext(r.Context()).
func NewServer(cfg Config, handler http.Handler) *http.Server {
	if cfg.ReadHeaderTimeout <= 0 {
		cfg.ReadHeaderTimeout = defaultReadHeaderTimeout
	}
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
	}
	AttachShutdownSignal(srv)
	return srv
}

// Config holds HTTP server address and timeout settings.
type Config struct {
	Addr              string
	ReadHeaderTimeout time.Duration
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
}

// AttachShutdownSignal wires shutdown channel propagation into an existing
// http.Server (useful for callers like ADK/H2C that customize srv fields).
// Preserves an existing ConnContext if present and defaults ReadHeaderTimeout
// to 10s when unset. Idempotent per server; graceful Shutdown closes the
// channel and removes the registry entry (http.Server.Close does not run
// RegisterOnShutdown callbacks).
func AttachShutdownSignal(srv *http.Server) {
	if srv == nil {
		return
	}
	st := &shutdownState{ch: make(chan struct{})}
	_, loaded := serverShutdowns.LoadOrStore(srv, st)
	if loaded {
		return
	}
	state := st

	prevConnContext := srv.ConnContext
	srv.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
		if prevConnContext != nil {
			ctx = prevConnContext(ctx, c)
		}
		return WithShutdown(ctx, state.ch)
	}
	srv.RegisterOnShutdown(func() {
		state.once.Do(func() { close(state.ch) })
		serverShutdowns.Delete(srv)
	})
	if srv.ReadHeaderTimeout <= 0 {
		srv.ReadHeaderTimeout = defaultReadHeaderTimeout
	}
}
