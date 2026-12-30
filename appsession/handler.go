// Package appsession provides drop-in HTTP handlers that let an application
// domain exchange, renew, and destroy auth-go sessions over internal VPC HTTP
// while holding first-party host-only session cookies.
package appsession

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/visdomtech/orcacommon/authapi"
	"github.com/visdomtech/orcacommon/authclient"
)

// Options configures the app session bridge.
type Options struct {
	// InsecureCookies disables the Secure flag for local plain-HTTP development.
	// Leave false in deployed environments.
	InsecureCookies bool
}

// Handler serves the app-side /auth bridge endpoints. It is safe for concurrent use.
type Handler struct {
	client *authclient.Client
	opts   Options
}

// NewHandler creates a session bridge backed by the given authclient.Client.
func NewHandler(client *authclient.Client, opts Options) *Handler {
	return &Handler{client: client, opts: opts}
}

// ServeHTTP dispatches bridge endpoints by path and method so the handler can be
// mounted on a mux route or directly on exact /auth/* routes.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/auth/goapp", "/auth/callback":
		if r.Method == http.MethodGet {
			h.GoApp(w, r)
			return
		}
	case "/auth/userinfo":
		if r.Method == http.MethodGet {
			h.UserInfo(w, r)
			return
		}
	case "/auth/renew":
		if r.Method == http.MethodPost {
			h.Renew(w, r)
			return
		}
	case "/auth/logout":
		if r.Method == http.MethodPost {
			h.Logout(w, r)
			return
		}
		if r.Method == http.MethodGet {
			h.ManualLogout(w, r)
			return
		}
	}
	http.NotFound(w, r)
}

func (h *Handler) secure() bool {
	return !h.opts.InsecureCookies
}

// GoApp handles GET /auth/goapp (and /auth/callback).
func (h *Handler) GoApp(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")

	token := r.URL.Query().Get("token")
	if token == "" || h.client == nil {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	resp, err := h.client.ExchangeSession(r.Context(), token, r.Host)
	if err != nil {
		slog.Warn("appsession: exchange failed", "error", err)
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	setSessionCookies(w, r.Host, resp.AccessToken, resp.AccessTokenValidUntil, resp.RefreshToken, resp.RefreshTokenValidUntil, h.secure())
	target := resp.AppGoURL
	if target == "" {
		target = "/"
	}
	http.Redirect(w, r, target, http.StatusFound)
}

// UserInfo handles GET /auth/userinfo.
func (h *Handler) UserInfo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	sVal := cookieValue(r, "s")
	rVal := cookieValue(r, "r")
	if sVal == "" || h.client == nil {
		writeSuccessData(w, http.StatusOK, authapi.SessionUserInfo{Active: false})
		return
	}
	info, err := h.client.GetSessionUserInfo(r.Context(), sVal, rVal)
	if err != nil || info == nil || !info.Active {
		writeSuccessData(w, http.StatusOK, authapi.SessionUserInfo{Active: false})
		return
	}
	writeSuccessData(w, http.StatusOK, info)
}

// Renew handles POST /auth/renew.
func (h *Handler) Renew(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	rVal := cookieValue(r, "r")
	if rVal == "" || h.client == nil {
		clearSessionCookies(w, r.Host, h.secure())
		writeSuccessData(w, http.StatusUnauthorized, authapi.SessionUserInfo{Active: false})
		return
	}
	resp, err := h.client.RenewSession(r.Context(), rVal, r.Host)
	if err != nil {
		var apiErr *authclient.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusUnauthorized {
			clearSessionCookies(w, r.Host, h.secure())
			writeSuccessData(w, http.StatusUnauthorized, authapi.SessionUserInfo{Active: false})
			return
		}
		slog.Warn("appsession: renew upstream failed", "error", err)
		http.Error(w, "session renew failed", http.StatusBadGateway)
		return
	}
	setSessionCookies(w, r.Host, resp.AccessToken, resp.AccessTokenValidUntil, resp.RefreshToken, resp.RefreshTokenValidUntil, h.secure())
	if resp.UserInfo != nil {
		writeSuccessData(w, http.StatusOK, resp.UserInfo)
		return
	}
	writeSuccessData(w, http.StatusOK, authapi.SessionUserInfo{
		Active:            true,
		ValidUntil:        &resp.AccessTokenValidUntil,
		RefreshValidUntil: &resp.RefreshTokenValidUntil,
	})
}

// Logout handles POST /auth/logout.
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	h.processLogout(r)
	clearSessionCookies(w, r.Host, h.secure())
	writeSuccessData(w, http.StatusOK, map[string]bool{"active": false})
}

// ManualLogout handles GET /auth/logout.
func (h *Handler) ManualLogout(w http.ResponseWriter, r *http.Request) {
	centralURL := h.processLogout(r)
	clearSessionCookies(w, r.Host, h.secure())
	target := centralURL
	if target == "" {
		target = "/"
	}
	http.Redirect(w, r, target, http.StatusFound)
}

func (h *Handler) processLogout(r *http.Request) string {
	sVal := cookieValue(r, "s")
	rVal := cookieValue(r, "r")
	if h.client == nil || (sVal == "" && rVal == "") {
		return ""
	}
	resp, err := h.client.LogoutSession(r.Context(), sVal, rVal, r.Host)
	if err != nil {
		slog.Warn("appsession: logout upstream failed", "error", err)
		return ""
	}
	if resp == nil {
		return ""
	}
	return resp.CentralLogoutURL
}

// RequireBrowserSessionOrRedirect redirects unauthenticated SPA HTML requests to
// the central auth host when neither an unexpired s nor an unexpired r cookie is present.
func RequireBrowserSessionOrRedirect(authHost string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.TrimSpace(authHost) == "" {
			next.ServeHTTP(w, r)
			return
		}
		now := time.Now()
		sOK := cookieTokenUnexpired(cookieValue(r, "s"), now)
		rOK := cookieTokenUnexpired(cookieValue(r, "r"), now)
		if sOK || rOK {
			next.ServeHTTP(w, r)
			return
		}
		appURL := "https://" + r.Host + r.URL.RequestURI()
		target := "https://" + authHost + "/auth?redirect_uri=" + url.QueryEscape(appURL)
		http.Redirect(w, r, target, http.StatusFound)
	})
}

func cookieValue(r *http.Request, name string) string {
	c, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return c.Value
}

func writeSuccessData(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"success": true,
		"data":    data,
	})
}
