package auth

import (
	"crypto/subtle"
	"encoding/base64"
	"net/http"

	"teubby/internal/store"
)

const preLoginCookie = "teubby_csrf_pre"

// CSRFToken is the value returned by GET /api/session and sent back in the "csrf" field.
func CSRFToken(se store.Session) string { return base64.RawURLEncoding.EncodeToString(se.CSRF) }

func CheckCSRF(se store.Session, got string) bool {
	want := CSRFToken(se)
	return got != "" && len(se.CSRF) > 0 && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// SetPreLoginCSRF issues the double-submit token for POST /player/login, which has no session yet
// (served by GET /api/prelogin; the cookie is scoped to /player/login).
func SetPreLoginCSRF(w http.ResponseWriter) string {
	tok := randomToken()
	http.SetCookie(w, &http.Cookie{Name: preLoginCookie, Value: tok, Path: "/player/login", MaxAge: 600,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	return tok
}

func checkPreLoginCSRF(r *http.Request) bool {
	c, err := r.Cookie(preLoginCookie)
	got := r.PostFormValue("csrf")
	return err == nil && c.Value != "" && got != "" && subtle.ConstantTimeCompare([]byte(c.Value), []byte(got)) == 1
}
