package httpserver

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"runtime/debug"
	"strings"
	"time"
)

// Recovery recovers from handler panics, logs the stack trace, and writes a
// 500 Internal Server Error response.
func Recovery() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rw := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			defer func() {
				if rec := recover(); rec != nil {
					stack := debug.Stack()
					slog.Error("panic recovered in HTTP handler",
						"error", fmt.Sprintf("%v", rec),
						"method", r.Method,
						"path", r.URL.Path,
						"stack", string(stack),
					)
					if !rw.wroteHeader {
						http.Error(rw, "internal server error", http.StatusInternalServerError)
					}
				}
			}()
			next.ServeHTTP(rw, r)
		})
	}
}

// StripTrailingSlash removes a single trailing slash from non-root URL paths.
func StripTrailingSlash() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/" && strings.HasSuffix(r.URL.Path, "/") {
				r.URL.Path = strings.TrimSuffix(r.URL.Path, "/")
			}
			next.ServeHTTP(w, r)
		})
	}
}

// BodyLimit rejects requests whose Content-Length exceeds maxBytes with 413
// and wraps r.Body with http.MaxBytesReader as a streaming backstop.
func BodyLimit(maxBytes int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if maxBytes > 0 {
				if r.ContentLength > maxBytes {
					http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
					return
				}
				if r.Body != nil {
					r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// LogOptions configures request Logging middleware.
type LogOptions struct {
	SkipPaths []string // exact URL paths not logged (e.g. /health)
}

// Logging logs method, path, status code, and duration for each request.
// The wrapper implements Unwrap() and Flush() for SSE/streaming compatibility.
func Logging(opts LogOptions) func(http.Handler) http.Handler {
	skip := make(map[string]bool, len(opts.SkipPaths))
	for _, p := range opts.SkipPaths {
		skip[p] = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if skip[r.URL.Path] {
				next.ServeHTTP(w, r)
				return
			}
			start := time.Now()
			rw := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(rw, r)
			slog.Info("http request",
				"method", r.Method,
				"path", r.URL.Path,
				"status", rw.status,
				"duration", time.Since(start).String(),
			)
		})
	}
}

// ErrorLogOptions configures ErrorResponseLogger middleware.
type ErrorLogOptions struct {
	MaxCapturedBody  int64
	SensitiveHeaders []string // additional header names beyond DefaultSensitiveHeaders
}

// captureAndRestoreBody reads up to maxBytes from body (when non-nil) and returns
// the captured bytes plus a ReadCloser that replays those bytes before the rest.
func captureAndRestoreBody(body io.ReadCloser, maxBytes int64) ([]byte, io.ReadCloser) {
	if body == nil {
		return nil, nil
	}
	captured, _ := io.ReadAll(io.LimitReader(body, maxBytes))
	return captured, struct {
		io.Reader
		io.Closer
	}{
		Reader: io.MultiReader(bytes.NewReader(captured), body),
		Closer: body,
	}
}

// ErrorResponseLogger logs 4xx/5xx HTTP exchanges with request headers, bounded
// request/response bodies (JSON pretty-printed), sensitive header redaction,
// and structured slog output. Success/redirect traffic pays minimal cost.
func ErrorResponseLogger(opts ErrorLogOptions) func(http.Handler) http.Handler {
	maxBody := opts.MaxCapturedBody
	if maxBody <= 0 {
		maxBody = 4096
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			var reqBody []byte
			reqBody, r.Body = captureAndRestoreBody(r.Body, maxBody)

			rClone := r.Clone(r.Context())
			rClone.Header = SanitizeHeaders(rClone.Header, opts.SensitiveHeaders...)

			rec := &captureRecorder{
				statusRecorder: statusRecorder{ResponseWriter: w, status: http.StatusOK},
				maxBody:        maxBody,
			}
			next.ServeHTTP(rec, r)

			if rec.status >= 400 {
				rawReqHeader, _ := httputil.DumpRequest(rClone, false)
				slog.Warn("HTTP error exchange",
					slog.Int("status", rec.status),
					slog.Duration("duration", time.Since(start)),
					slog.Group("request",
						slog.String("head", strings.TrimSpace(string(rawReqHeader))),
						slog.Any("body", PrettyBody(redactSensitiveJSONBody(reqBody), r.Header.Get("Content-Type"))),
					),
					slog.Group("response",
						slog.Any("headers", SanitizeHeaders(rec.Header(), opts.SensitiveHeaders...)),
						slog.Any("body", PrettyBody(redactSensitiveJSONBody(rec.body.Bytes()), rec.Header().Get("Content-Type"))),
					),
				)
			}
		})
	}
}

// statusRecorder guards against double WriteHeader and preserves http.Flusher
// and http.ResponseController (Unwrap) support.
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.wroteHeader {
		return
	}
	r.status = code
	r.wroteHeader = true
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	return r.ResponseWriter.Write(b)
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

type captureRecorder struct {
	statusRecorder
	body    bytes.Buffer
	maxBody int64
}

func (r *captureRecorder) Write(b []byte) (int, error) {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	if remaining := r.maxBody - int64(r.body.Len()); remaining > 0 {
		if int64(len(b)) > remaining {
			r.body.Write(b[:remaining])
		} else {
			r.body.Write(b)
		}
	}
	return r.ResponseWriter.Write(b)
}
