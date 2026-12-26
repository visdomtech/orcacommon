package httpserver

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"strings"
	"time"
)

// DefaultSensitiveHeaders lists HTTP headers redacted by SanitizeHeaders.
var DefaultSensitiveHeaders = []string{
	"Authorization",
	"Cookie",
	"Set-Cookie",
	"X-Api-Key",
	"X-doublefin-api-key",
	"X-Goog-Api-Key",
}

type rawJSON []byte

func (r rawJSON) String() string { return string(r) }

func (r rawJSON) LogValue() slog.Value {
	var v any
	if err := json.Unmarshal(r, &v); err != nil {
		return slog.StringValue(string(r))
	}
	return slog.AnyValue(v)
}

// SanitizeHeaders returns a clone of h with DefaultSensitiveHeaders and any
// extraSensitive headers redacted to "[REDACTED]".
func SanitizeHeaders(h http.Header, extraSensitive ...string) http.Header {
	cloned := h.Clone()
	for _, key := range DefaultSensitiveHeaders {
		if cloned.Get(key) != "" {
			cloned.Set(key, "[REDACTED]")
		}
	}
	for _, key := range extraSensitive {
		if cloned.Get(key) != "" {
			cloned.Set(key, "[REDACTED]")
		}
	}
	return cloned
}

// RedactRequestHeaders returns a clone of r with sensitive headers redacted.
func RedactRequestHeaders(r *http.Request) *http.Request {
	rClone := r.Clone(r.Context())
	rClone.Header = SanitizeHeaders(rClone.Header)
	return rClone
}

// PrettyBody returns a slog-friendly representation of an HTTP body: indented
// raw JSON (implementing slog.LogValuer) for JSON content types, plain string otherwise.
func PrettyBody(data []byte, contentType string) any {
	if len(data) == 0 {
		return ""
	}
	if strings.Contains(contentType, "application/json") {
		var indented bytes.Buffer
		if err := json.Indent(&indented, data, "", "  "); err == nil {
			return rawJSON(indented.Bytes())
		}
	}
	return string(data)
}

// DebugTransport logs outbound HTTP requests and responses at DEBUG level
// (WARN for >=400 responses) with sensitive headers redacted. Request and
// response bodies are captured up to 8 KiB and replayed to downstream readers.
type DebugTransport struct {
	Base  http.RoundTripper
	Label string
}

const maxDebugBody = 8192

func (t *DebugTransport) base() http.RoundTripper {
	if t.Base != nil {
		return t.Base
	}
	return http.DefaultTransport
}

func (t *DebugTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	start := time.Now()
	debugEnabled := slog.Default().Enabled(req.Context(), slog.LevelDebug)

	var reqBody []byte
	if debugEnabled && req.Body != nil {
		reqBody, _ = io.ReadAll(io.LimitReader(req.Body, maxDebugBody))
		req.Body = struct {
			io.Reader
			io.Closer
		}{
			Reader: io.MultiReader(bytes.NewReader(reqBody), req.Body),
			Closer: req.Body,
		}
	}

	rClone := RedactRequestHeaders(req)
	rawReq, _ := httputil.DumpRequest(rClone, false)

	resp, err := t.base().RoundTrip(req)
	duration := time.Since(start)
	if err != nil {
		slog.Debug("outbound HTTP request failed",
			slog.String("label", t.Label),
			slog.Duration("duration", duration),
			slog.Group("request",
				slog.String("head", strings.TrimSpace(string(rawReq))),
				slog.Any("body", PrettyBody(reqBody, req.Header.Get("Content-Type"))),
			),
			slog.String("error", err.Error()),
		)
		return resp, err
	}

	var respBody []byte
	if debugEnabled && resp.Body != nil {
		respBody, _ = io.ReadAll(io.LimitReader(resp.Body, maxDebugBody))
		resp.Body = struct {
			io.Reader
			io.Closer
		}{
			Reader: io.MultiReader(bytes.NewReader(respBody), resp.Body),
			Closer: resp.Body,
		}
	}

	level := slog.LevelDebug
	if resp.StatusCode >= 400 {
		level = slog.LevelWarn
	}
	slog.Log(req.Context(), level, "outbound HTTP exchange",
		slog.String("label", t.Label),
		slog.Int("status", resp.StatusCode),
		slog.Duration("duration", duration),
		slog.Group("request",
			slog.String("head", strings.TrimSpace(string(rawReq))),
			slog.Any("body", PrettyBody(reqBody, req.Header.Get("Content-Type"))),
		),
		slog.Group("response",
			slog.Any("headers", SanitizeHeaders(resp.Header)),
			slog.Any("body", PrettyBody(respBody, resp.Header.Get("Content-Type"))),
		),
	)
	return resp, nil
}

// NewDebugHTTPClient returns an *http.Client wrapping client's transport with
// DebugTransport (preserving CheckRedirect, Jar, and Timeout). When client is
// nil, a new http.Client with DebugTransport is returned.
func NewDebugHTTPClient(client *http.Client, label string) *http.Client {
	if client == nil {
		client = &http.Client{}
	}
	return &http.Client{
		Transport:     &DebugTransport{Base: client.Transport, Label: label},
		CheckRedirect: client.CheckRedirect,
		Jar:           client.Jar,
		Timeout:       client.Timeout,
	}
}
