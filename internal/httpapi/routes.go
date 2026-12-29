// Package httpapi mounts Teubby's HTTP routes.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"teubby/internal/auth"
	"teubby/internal/config"
	"teubby/internal/store"
	"teubby/internal/track"
	"teubby/internal/ws"
)

type Deps struct {
	Cfg         config.Config
	Store       *store.Store
	Sessions    *auth.Sessions
	OIDC        *auth.OIDC
	Spotify     *auth.SpotifyConnect // nil: the /auth/spotify/ routes are not mounted
	PlayerLogin http.Handler
	Local       *auth.Local
	Hub         *ws.Hub
	Lyrics      *track.LyricsFinder
}

// New returns the full handler. Anything not listed is a 404 (ServeMux default).
// The pages and /static/ are served by the front image (front/) on the same host.
func New(d Deps) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/session", func(w http.ResponseWriter, r *http.Request) { session(w, r, d.Sessions, features(d.Cfg)) })
	mux.HandleFunc("GET /api/prelogin", func(w http.ResponseWriter, r *http.Request) {
		for_ := r.URL.Query().Get("for")
		if for_ == "local" && d.Cfg.Policy.LocalAccountsOff {
			http.NotFound(w, r)
			return
		}
		set, ok := auth.PreLoginFor(for_)
		if !ok {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"csrf": set(w)})
	})
	mux.Handle("POST "+auth.PlayerLoginPath, d.PlayerLogin)
	// Old kiosk login pages post here; remove after 1.0.
	mux.Handle("POST "+auth.LegacyPlayerLoginPath, d.PlayerLogin)
	if !d.Cfg.Policy.LocalAccountsOff {
		mux.HandleFunc("POST /auth/local/login", d.Local.Login)
		mux.HandleFunc("POST /auth/local/password", d.Local.Password)
	}
	if d.Cfg.Policy.AccountInvites() {
		mux.HandleFunc("POST /auth/local/invite", d.Local.Invite)
		mux.HandleFunc("POST /auth/local/register", d.Local.Register)
	}
	mux.HandleFunc("GET /auth/login", d.OIDC.Login)
	mux.HandleFunc("GET /auth/callback", d.OIDC.Callback)
	mux.HandleFunc("POST /auth/logout", d.Sessions.Logout)
	if d.Spotify != nil {
		mux.HandleFunc("GET /auth/spotify/login", d.Spotify.Login)
		mux.HandleFunc("GET /auth/spotify/callback", d.Spotify.Callback)
	}
	mux.Handle("GET /api/rooms", d.Sessions.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { listRooms(w, r, d) })))
	if !d.Cfg.Policy.AchievementsOff {
		mux.Handle("GET /api/achievements", d.Sessions.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { listAchievements(w, r, d) })))
	}
	if !d.Cfg.Policy.RoomInvitesOff {
		joinLim := auth.NewLimiterN(10, time.Minute)
		mux.HandleFunc("POST /api/rooms/join", func(w http.ResponseWriter, r *http.Request) { joinRoom(w, r, d, joinLim) })
	}
	mux.HandleFunc("GET /ws/client", d.Hub.ServeClient)
	mux.HandleFunc("GET /ws/player", d.Hub.ServePlayer)
	mux.Handle("GET /api/nd/stream/{id}", d.Sessions.RequirePlayer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { ndStream(w, r, d) })))
	mux.HandleFunc("GET /api/nd/cover/{id}", func(w http.ResponseWriter, r *http.Request) { ndCover(w, r, d) })
	mux.HandleFunc("GET /api/lyrics/{key}", func(w http.ResponseWriter, r *http.Request) { lyrics(w, r, d) })
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { healthz(w, r, d) })
	return headers(mux)
}

// session tells the front which session the browser holds. A user session wins
// over a player one; only the user kind gets its CSRF token (for the logout form)
// and "local" (plus "username" for local accounts, for the password change form).
func session(w http.ResponseWriter, r *http.Request, s *auth.Sessions, feats map[string]any) {
	for _, kind := range []string{auth.KindUser, auth.KindPlayer} {
		se, err := s.FromRequest(r, kind)
		if errors.Is(err, auth.ErrNoSession) {
			continue
		}
		if err != nil {
			// A database outage must not look like "logged out" and bounce the browser to login.
			slog.Error("api session", "err", err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable"})
			return
		}
		if kind == auth.KindUser {
			u, err := s.Store.User(r.Context(), se.UserSub)
			if err != nil {
				slog.Error("api session", "err", err)
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable"})
				return
			}
			// Same IsAdmin as the WebSocket commands: false for local accounts.
			res := map[string]any{"kind": kind, "csrf": auth.CSRFToken(se), "local": false, "is_admin": auth.IsAdmin(s.Cfg, u), "features": feats}
			if auth.IsLocalSub(se.UserSub) {
				a, err := s.Store.LocalAccountBySub(r.Context(), se.UserSub)
				if err != nil {
					slog.Error("api session", "err", err)
					writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable"})
					return
				}
				res["local"], res["username"] = true, a.Username
			}
			writeJSON(w, http.StatusOK, res)
		} else {
			writeJSON(w, http.StatusOK, map[string]string{"kind": kind})
		}
		return
	}
	writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized", "features": feats})
}

// features tells the pages what this server offers (booleans and the rooms mode, no secrets).
func features(cfg config.Config) map[string]any {
	p, mode := cfg.Policy, "ui"
	if p.Declarative {
		mode = "declarative"
	}
	return map[string]any{"local_accounts": !p.LocalAccountsOff, "account_invites": p.AccountInvites(), "room_invites": !p.RoomInvitesOff, "achievements": !p.AchievementsOff,
		"rooms_mode": mode, "spotify": cfg.SpotifyClientID != "", "navidrome": cfg.NavidromeURL != ""}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// headers: the back only returns JSON, redirects and plain-text errors, so its CSP
// forbids everything. The pages' CSP lives in front/nginx.conf.
func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Strict-Transport-Security", "max-age=31536000")
		next.ServeHTTP(w, r)
	})
}

// healthz is unauthenticated: no user data, no version.
func healthz(w http.ResponseWriter, r *http.Request, d Deps) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	_, err := d.Store.ListRooms(ctx)
	paused, online, stalled, failures := d.Hub.Health()
	res := map[string]any{"ok": err == nil, "db_ok": err == nil, "paused": paused, "player_online": online,
		"player_stalled": stalled, "consecutive_failures": failures}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	json.NewEncoder(w).Encode(res)
}
