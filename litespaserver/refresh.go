package litespaserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
)

// VersionPublisher is an optional extension of VersionManager that can persist
// a validated candidate version to durable storage and report failure classes.
type VersionPublisher interface {
	PublishVersion(ctx context.Context, candidate string) error
}

var (
	// ErrVersionUnpublished indicates the candidate failed validation or is not published to the CDN.
	ErrVersionUnpublished = errors.New("frontend version candidate is invalid or unpublished")
	// ErrVersionPersist indicates a durable config-store write failure (mapped to HTTP 503).
	ErrVersionPersist = errors.New("frontend version persist failed")
)

// NewRefreshHandler returns an auth-agnostic http.Handler that refreshes a live
// version from config storage (no payload fever) or publishes and validates a
// new candidate version (non-empty "fever" field). Callers must enforce
// authentication/authorization (e.g. admin JWT) outside this handler.
//
// Request JSON: {"fever":"<optional version>", "frontend":"<optional map key>"}.
// When "frontend" is omitted, the sole entry of servers is used (or servers[""]).
// Empty body or "{}" refreshes; malformed or >1 KiB JSON bodies return 400.
func NewRefreshHandler(servers map[string]*Server) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Fever    string `json:"fever"`
			Frontend string `json:"frontend"`
		}
		if r.Body != nil {
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&payload); err != nil && !errors.Is(err, io.EOF) {
				writeRefreshJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON request body"})
				return
			}
		}

		srv := resolveServer(servers, payload.Frontend)
		if srv == nil {
			writeRefreshJSON(w, http.StatusNotFound, map[string]string{"error": "unknown frontend"})
			return
		}

		if payload.Fever != "" {
			var err error
			if publisher, ok := srv.Manager().(VersionPublisher); ok {
				err = publisher.PublishVersion(r.Context(), payload.Fever)
			} else if !srv.Manager().SetVersion(r.Context(), payload.Fever) {
				err = ErrVersionUnpublished
			}
			if err != nil {
				if errors.Is(err, ErrVersionPersist) {
					slog.ErrorContext(r.Context(), "failed to persist frontend version", "error", err.Error())
					writeRefreshJSON(w, http.StatusServiceUnavailable, map[string]string{
						"error": "failed to persist frontend version",
					})
					return
				}
				writeRefreshJSON(w, http.StatusUnprocessableEntity, map[string]string{
					"error": "invalid or unpublished frontend version",
				})
				return
			}
			// PublishVersion/SetVersion updated the cached version; OnChange flushed the cache.
		} else {
			srv.RefreshVersion(r.Context())
			srv.FlushCache()
		}

		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("OK"))
	})
}

func resolveServer(servers map[string]*Server, key string) *Server {
	if key != "" {
		return servers[key]
	}
	if s, ok := servers[""]; ok {
		return s
	}
	if len(servers) == 1 {
		for _, s := range servers {
			return s
		}
	}
	return nil
}

func writeRefreshJSON(w http.ResponseWriter, status int, body map[string]string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
