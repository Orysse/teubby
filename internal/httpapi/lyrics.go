package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"teubby/internal/store"
	"teubby/internal/track"
)

// lyrics returns the lyrics of a stored track to any user or player session.
// Only tracks already known to the server are looked up: no free-form upstream queries.
func lyrics(w http.ResponseWriter, r *http.Request, d Deps) {
	if !anySession(r, d.Sessions) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	key := r.PathValue("key")
	if _, _, err := track.ParseKey(key); err != nil || d.Lyrics == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	t, err := d.Store.Track(r.Context(), key)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	l, err := d.Lyrics.Find(ctx, t)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "upstream"})
		return
	}
	writeJSON(w, http.StatusOK, l)
}
