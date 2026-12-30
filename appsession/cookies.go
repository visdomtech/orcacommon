package appsession

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/visdomtech/orcacommon/authn"
)

func sessionCookieNames() (string, string) {
	return authn.SessionCookieName, authn.RefreshCookieName
}

func setSessionCookies(w http.ResponseWriter, host string, accessToken string, accessUntil time.Time, refreshToken string, refreshUntil time.Time, secure bool) {
	sName, rName := sessionCookieNames()
	// Expire any domain-scoped cookie for the same exact host (e.g. set by
	// auth-go's setTokenCookie) so it cannot shadow or duplicate the host-only cookie.
	expireDomainCookies(w, host, secure)
	http.SetCookie(w, &http.Cookie{
		Name:     sName,
		Value:    accessToken,
		Path:     "/",
		MaxAge:   int(time.Until(accessUntil).Seconds()),
		Expires:  accessUntil.UTC(),
		Secure:   secure,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     rName,
		Value:    refreshToken,
		Path:     "/",
		MaxAge:   int(time.Until(refreshUntil).Seconds()),
		Expires:  refreshUntil.UTC(),
		Secure:   secure,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func clearSessionCookies(w http.ResponseWriter, host string, secure bool) {
	sName, rName := sessionCookieNames()
	expireDomainCookies(w, host, secure)
	for _, name := range []string{sName, rName} {
		http.SetCookie(w, &http.Cookie{
			Name:     name,
			Value:    "",
			Path:     "/",
			Domain:   "",
			MaxAge:   -1,
			Expires:  time.Unix(1, 0).UTC(),
			Secure:   secure,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
		})
	}
}

// cookieTokenUnexpired inspects the JWT payload exp claim without verifying a
// signature. It only decides whether the browser should be bounced to login or
// allowed to load the SPA so SessionProvider can renew in place.
func cookieTokenUnexpired(value string, now time.Time) bool {
	parts := strings.Split(value, ".")
	if len(parts) != 3 {
		return false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		payload, err = base64.URLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
		if err != nil {
			return false
		}
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Exp <= 0 {
		return false
	}
	return claims.Exp > now.Unix()
}

func expireDomainCookies(w http.ResponseWriter, host string, secure bool) {
	domain := strings.TrimSpace(strings.ToLower(host))
	if i := strings.LastIndexByte(domain, ':'); i != -1 {
		domain = domain[:i]
	}
	if domain == "" {
		return
	}
	sName, rName := sessionCookieNames()
	for _, name := range []string{sName, rName} {
		http.SetCookie(w, &http.Cookie{
			Name:     name,
			Value:    "",
			Path:     "/",
			Domain:   domain,
			MaxAge:   -1,
			Expires:  time.Unix(1, 0).UTC(),
			Secure:   secure,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
		})
	}
}
