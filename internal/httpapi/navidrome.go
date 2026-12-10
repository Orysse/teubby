package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"teubby/internal/auth"
	"teubby/internal/track"
)

const maxCover = 5 << 20

// ndStream proxies the current track's audio to the player (RequirePlayer).
// Only the song playing now in the player's own room can be streamed; only a
// few headers cross.
func ndStream(w http.ResponseWriter, r *http.Request, d Deps) {
	id := r.PathValue("id")
	roomID, err := d.Store.PlayerRoom(r.Context(), auth.SessionFrom(r.Context()).PlayerID)
	src, cur := d.Hub.Playing(roomID)
	if err != nil || d.Hub.ND == nil || !track.ValidNDID(id) || src != "nd" || cur != id {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	rng := r.Header.Get("Range")
	if !strings.HasPrefix(rng, "bytes=") || len(rng) > 100 {
		rng = ""
	}
	resp, err := d.Hub.ND.Stream(r.Context(), id, rng) // no timeout past the headers: the body is the whole song
	if err != nil {
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	ct := resp.Header.Get("Content-Type")
	if (resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent) ||
		!(strings.HasPrefix(ct, "audio/") || ct == "application/ogg") {
		slog.Warn("navidrome stream refused", "status", resp.StatusCode, "content_type", ct)
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return
	}
	for _, k := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := resp.Header.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}

// ndCover proxies the cover of a Navidrome song known to the server (a stored
// track or a recent search result) to any user or player session.
func ndCover(w http.ResponseWriter, r *http.Request, d Deps) {
	if !anySession(r, d.Sessions) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	id := r.PathValue("id")
	if d.Hub.ND == nil || !track.ValidNDID(id) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	cover, ok := d.Hub.NDCover(r.Context(), id)
	if !ok {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	resp, err := d.Hub.ND.Cover(ctx, cover)
	if err != nil {
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	// No SVG: it is a document that can carry script.
	ct := resp.Header.Get("Content-Type")
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(ct, "image/") || strings.Contains(ct, "svg") {
		slog.Warn("navidrome cover refused", "status", resp.StatusCode, "content_type", ct)
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	io.Copy(w, io.LimitReader(resp.Body, maxCover))
}

func anySession(r *http.Request, s *auth.Sessions) bool {
	for _, kind := range []string{auth.KindUser, auth.KindPlayer} {
		if _, err := s.FromRequest(r, kind); err == nil {
			return true
		}
	}
	return false
}
