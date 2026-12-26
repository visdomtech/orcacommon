package httpserver

import (
	"net/http"
	"net/url"
	"strings"
)

// CORSConfig configures CORS middleware. The middleware never pairs
// Access-Control-Allow-Origin: * with Access-Control-Allow-Credentials: true
// and always emits Vary: Origin when reflecting a specific origin.
type CORSConfig struct {
	AllowedOrigins      []string
	AllowedHostSuffixes []string // domain suffixes matched for https origins only (http localhost via AllowLocalhost)
	AllowLocalhost      bool
	LocalWildcard       bool // caller passes config.IsLocalEnv(); library never reads ENV
	AllowCredentials    bool
	AllowedMethods      string
	AllowedHeaders      string
	PreflightStatusCode int // 204 in auth-go, 200 in orca/doublefin (defaults to 204)
	PublicWildcardPath  func(string) bool
}

// CORS returns CORS middleware built from cfg.
func CORS(cfg CORSConfig) func(http.Handler) http.Handler {
	allowed := make(map[string]bool, len(cfg.AllowedOrigins))
	for _, o := range cfg.AllowedOrigins {
		allowed[o] = true
	}
	preflightStatus := cfg.PreflightStatusCode
	if preflightStatus <= 0 {
		preflightStatus = http.StatusNoContent
	}
	methods := cfg.AllowedMethods
	if methods == "" {
		methods = "GET, POST, OPTIONS"
	}
	headers := cfg.AllowedHeaders
	if headers == "" {
		headers = "Content-Type, Authorization"
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if cfg.PublicWildcardPath != nil && cfg.PublicWildcardPath(r.URL.Path) {
				h := w.Header()
				h.Set("Access-Control-Allow-Origin", "*")
				h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
				h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
				if r.Method == http.MethodOptions {
					w.WriteHeader(preflightStatus)
					return
				}
				next.ServeHTTP(w, r)
				return
			}

			origin := r.Header.Get("Origin")
			h := w.Header()
			if origin != "" && isOriginAllowed(origin, allowed, cfg) {
				h.Set("Access-Control-Allow-Origin", origin)
				h.Add("Vary", "Origin")
				if cfg.AllowCredentials {
					h.Set("Access-Control-Allow-Credentials", "true")
				}
			} else if cfg.LocalWildcard && !cfg.AllowCredentials {
				h.Set("Access-Control-Allow-Origin", "*")
			}
			h.Set("Access-Control-Allow-Methods", methods)
			h.Set("Access-Control-Allow-Headers", headers)

			if r.Method == http.MethodOptions {
				w.WriteHeader(preflightStatus)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func isOriginAllowed(origin string, allowed map[string]bool, cfg CORSConfig) bool {
	if allowed[origin] {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if cfg.AllowLocalhost && (host == "localhost" || host == "127.0.0.1" || host == "::1") {
		return true
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	for _, suffix := range cfg.AllowedHostSuffixes {
		s := strings.ToLower(strings.TrimPrefix(suffix, "."))
		if s != "" && (host == s || strings.HasSuffix(host, "."+s)) {
			return true
		}
	}
	return false
}
