package httpserver

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

// SSEWriter writes Server-Sent Events frames with per-write deadline management
// and ResponseController Flush (works through middleware Unwrap() chains).
type SSEWriter struct {
	w       http.ResponseWriter
	rc      *http.ResponseController
	timeout time.Duration
}

// StartSSE prepares response headers, sets the initial write deadline, writes
// status 200, and flushes headers to the client. On error before headers are
// committed, callers may still write an HTTP error status.
func StartSSE(w http.ResponseWriter, writeTimeout time.Duration) (*SSEWriter, error) {
	if writeTimeout <= 0 {
		writeTimeout = 10 * time.Second
	}
	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return nil, err
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if err := rc.Flush(); err != nil {
		return nil, err
	}
	return &SSEWriter{w: w, rc: rc, timeout: writeTimeout}, nil
}

// WriteEvent writes an SSE "event: <event>\ndata: <dataJSON>\n\n" frame with a
// fresh write deadline and flushes immediately.
func (s *SSEWriter) WriteEvent(event string, dataJSON []byte) error {
	if err := s.rc.SetWriteDeadline(time.Now().Add(s.timeout)); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", stripSSELineBreaks(event), dataJSON); err != nil {
		return err
	}
	return s.rc.Flush()
}

// WriteComment writes an SSE ": <text>\n\n" heartbeat comment with a fresh
// write deadline and flushes immediately.
func (s *SSEWriter) WriteComment(text string) error {
	if err := s.rc.SetWriteDeadline(time.Now().Add(s.timeout)); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(s.w, ": %s\n\n", stripSSELineBreaks(text)); err != nil {
		return err
	}
	return s.rc.Flush()
}

func stripSSELineBreaks(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, s)
}
