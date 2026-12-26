package authn

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// MatchPathPrefix reports whether path matches any configured prefix on a path
// segment boundary (e.g. prefix "/mcp" matches "/mcp" and "/mcp/a", not "/mcp2").
// It returns the original prefix string from prefixes.
func MatchPathPrefix(path string, prefixes []string) (matchedPrefix string, ok bool) {
	for _, prefix := range prefixes {
		trimmed := strings.TrimSuffix(prefix, "/")
		if trimmed == "" {
			continue
		}
		if path == trimmed || strings.HasPrefix(path, trimmed+"/") {
			return prefix, true
		}
	}
	return "", false
}

// ProtectedResourceMetadataURL builds the RFC 9728 protected-resource metadata
// URL under /.well-known/oauth-protected-resource for a resource path prefix.
func ProtectedResourceMetadataURL(host, resourcePrefix string) string {
	metadataURL := "https://" + host + "/.well-known/oauth-protected-resource"
	resourcePath := strings.Trim(resourcePrefix, "/")
	if escaped := (&url.URL{Path: resourcePath}).EscapedPath(); escaped != "" {
		metadataURL += "/" + escaped
	}
	return metadataURL
}

// WriteMCPBearerChallenge writes a 401 response with a sanitized
// WWW-Authenticate Bearer challenge and RFC 6749 JSON error body.
func WriteMCPBearerChallenge(w http.ResponseWriter, host, resourcePrefix, errCode, description string) {
	WriteMCPBearerChallengeURL(w, ProtectedResourceMetadataURL(host, resourcePrefix), errCode, description)
}

// WriteMCPBearerChallengeURL is like WriteMCPBearerChallenge but takes a
// precomputed metadataURL (for servers whose metadata URL is derived from
// canonical issuer configuration rather than the request Host header).
func WriteMCPBearerChallengeURL(w http.ResponseWriter, metadataURL, errCode, description string) {
	hErrCode := sanitizeHeaderParam(errCode)
	hDesc := sanitizeHeaderParam(description)
	w.Header().Set("WWW-Authenticate", fmt.Sprintf(
		`Bearer resource_metadata="%s", error="%s", error_description="%s"`,
		sanitizeHeaderParam(metadataURL), hErrCode, hDesc))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error":             errCode,
		"error_description": description,
	})
}

func sanitizeHeaderParam(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '"' {
			return -1
		}
		return r
	}, s)
}
