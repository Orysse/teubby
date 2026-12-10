package auth

import (
	"crypto/subtle"
	"encoding/base64"
	"net/http"

	"teubby/internal/store"
)

const (
	preLoginCookie   = "teubby_csrf_pre"
	localPreCookie   = "teubby_csrf_local"
	localPath        = "/auth/local"
	localPreLoginFor = "local"
)

// CSRFToken is the value returned by GET /api/session and sent back in the "csrf" field.
func CSRFToken(se store.Session) string { return base64.RawURLEncoding.EncodeToString(se.CSRF) }

func CheckCSRF(se store.Session, got string) bool {
	want := CSRFToken(se)
	return got != "" && len(se.CSRF) > 0 && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func setPre(w http.ResponseWriter, name, path string) string {
	tok := randomToken()
	http.SetCookie(w, &http.Cookie{Name: name, Value: tok, Path: path, MaxAge: 600,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	return tok
}

// SetPreLoginCSRF issues the double-submit token for POST /player/login, which has no session yet
// (served by GET /api/prelogin; the cookie is scoped to /player/login).
func SetPreLoginCSRF(w http.ResponseWriter) string { return setPre(w, preLoginCookie, "/player/login") }

// SetLocalPreLoginCSRF is the same for POST /auth/local/{login,register}
// (GET /api/prelogin?for=local; cookie teubby_csrf_local scoped to /auth/local).
func SetLocalPreLoginCSRF(w http.ResponseWriter) string { return setPre(w, localPreCookie, localPath) }

// PreLoginFor maps the ?for= value of GET /api/prelogin to its setter; ok is false for unknown values.
func PreLoginFor(v string) (set func(http.ResponseWriter) string, ok bool) {
	switch v {
	case "":
		return SetPreLoginCSRF, true
	case localPreLoginFor:
		return SetLocalPreLoginCSRF, true
	}
	return nil, false
}

func checkPreLoginCSRF(r *http.Request) bool {
	return checkDouble(r, preLoginCookie, r.PostFormValue("csrf"))
}

func checkDouble(r *http.Request, name, got string) bool {
	c, err := r.Cookie(name)
	return err == nil && c.Value != "" && got != "" && subtle.ConstantTimeCompare([]byte(c.Value), []byte(got)) == 1
}
