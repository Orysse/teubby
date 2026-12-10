package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"teubby/internal/auth"
	"teubby/internal/store"
)

// listRooms is GET /api/rooms (RequireUser): the rooms the user may open,
// as in the rooms WebSocket message.
func listRooms(w http.ResponseWriter, r *http.Request, d Deps) {
	rs, err := d.Hub.RoomsFor(r.Context(), auth.SessionFrom(r.Context()).UserSub)
	if err != nil {
		slog.Error("api rooms", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, rs)
}

// joinRoom is POST /api/rooms/join {"code"}: a user session, the exact
// Origin and the session's CSRF token in X-CSRF-Token, then the per-IP limit.
// A valid room invite makes the user a member (one use consumed, none if
// already a member); anything else is 404 invalid_invite.
func joinRoom(w http.ResponseWriter, r *http.Request, d Deps, lim *auth.Limiter) {
	se, err := d.Sessions.FromRequest(r, auth.KindUser)
	if errors.Is(err, auth.ErrNoSession) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	} else if err != nil {
		slog.Error("api rooms join", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable"})
		return
	}
	if r.Header.Get("Origin") != d.Cfg.PublicOrigin || !auth.CheckCSRF(se, r.Header.Get("X-CSRF-Token")) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	ip := auth.ClientIP(r, d.Cfg.TrustedProxies)
	if !lim.Allow(ip) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate_limited"})
		return
	}
	var in struct {
		Code string `json:"code"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || dec.More() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request"})
		return
	}
	slug, err := d.Store.JoinRoom(r.Context(), auth.HashToken(in.Code), se.UserSub, d.Sessions.Now().Unix())
	if in.Code == "" || errors.Is(err, store.ErrInvalidInvite) {
		slog.Warn("room join refused", "sub", se.UserSub, "ip", ip)
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "invalid_invite"})
		return
	} else if err != nil {
		slog.Error("api rooms join", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error"})
		return
	}
	slog.Info("room joined", "sub", se.UserSub, "room", slug)
	d.Hub.SendRooms(r.Context(), se.UserSub)
	writeJSON(w, http.StatusOK, map[string]string{"slug": slug})
}
