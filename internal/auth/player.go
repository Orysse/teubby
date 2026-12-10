package auth

import (
	"context"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"teubby/internal/store"
)

// CreatePlayer stores a new player and returns its token, which is shown once and never stored.
func CreatePlayer(ctx context.Context, st *store.Store, name string, roomID int64, now time.Time) (int64, string, error) {
	tok := randomToken()
	id, err := st.CreatePlayer(ctx, name, roomID, HashToken(tok), now.Unix())
	return id, tok, err
}

// PlayerLogin handles POST /player/login.
type PlayerLogin struct {
	Sessions *Sessions
	Limiter  *Limiter
	Trusted  []netip.Prefix
}

func (p *PlayerLogin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ip := ClientIP(r, p.Trusted)
	if !p.Limiter.Allow(ip) {
		http.Error(w, "too many attempts", http.StatusTooManyRequests)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if !checkPreLoginCSRF(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	tok := strings.TrimSpace(r.PostFormValue("token"))
	pl, err := p.Sessions.Store.PlayerByTokenHash(r.Context(), HashToken(tok))
	if tok == "" || err != nil || pl.RevokedAt != 0 {
		slog.Warn("player login refused", "ip", ip)
		http.Error(w, "invalid token", http.StatusUnauthorized)
		return
	}
	c, err := p.Sessions.NewPlayer(r.Context(), pl.ID)
	if err != nil {
		slog.Error("player session", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, c)
	http.SetCookie(w, &http.Cookie{Name: preLoginCookie, Value: "", Path: "/player/login", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	slog.Info("player login", "player", pl.ID, "ip", ip)
	http.Redirect(w, r, "/player", http.StatusSeeOther)
}
