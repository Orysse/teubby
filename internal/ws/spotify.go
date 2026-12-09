package ws

import (
	"context"
	"log/slog"

	"teubby/internal/room"
	"teubby/internal/track"
)

// sendSpotify sends sub's Spotify connection state to only, or to all their connections.
func (h *Hub) sendSpotify(ctx context.Context, sub string, only *conn) {
	msg := SpotifyMsg{Header: hdr("spotify"), Enabled: h.SPLink != nil}
	if h.SPLink != nil {
		var err error
		if msg.Connected, msg.Name, err = h.SPLink.Status(ctx, sub); err != nil {
			slog.Error("ws: spotify status", "sub", sub, "err", err)
			return
		}
	}
	if only != nil {
		only.enqueue(msg)
		return
	}
	h.sendUser(sub, msg)
}

// SpotifyChanged is auth.SpotifyConnect's OnChange: lost means Spotify refused
// the refresh token and the link was deleted.
func (h *Hub) SpotifyChanged(sub string, lost bool) {
	if lost {
		h.Notify(sub, room.Notice{Level: "warn", Code: "spotify_disconnected", Message: "Spotify a révoqué l'accès : reconnecte ton compte"})
	}
	h.sendSpotify(context.Background(), sub, nil)
}

func (h *Hub) handleSpotify(ctx context.Context, c *conn, m *SpotifyCmd) {
	sub := c.user.Sub
	if h.SPLink == nil {
		h.sendError(c, m.RequestID, track.ErrSourceDisabled)
		return
	}
	if m.Type == "spotify.disconnect" {
		if err := h.SPLink.Disconnect(ctx, sub); err != nil {
			h.sendError(c, m.RequestID, err)
		}
		return
	}
	h.exclusive(c, m.RequestID, h.listing, func() {
		ps, err := h.SPLink.Playlists(ctx, sub)
		if err != nil {
			h.sendError(c, m.RequestID, err)
			return
		}
		c.enqueue(SpotifyPlaylists{hdr("spotify_playlists"), m.RequestID, ps})
	})
}

// spotifyToken returns sub's token for a Spotify import when they are
// connected, nil otherwise (the app token is used then).
func (h *Hub) spotifyToken(ctx context.Context, sub string, ref track.PlaylistRef) track.TokenFunc {
	if ref.Source != "sp" || h.SPLink == nil {
		return nil
	}
	if ok, _, err := h.SPLink.Status(ctx, sub); err != nil || !ok {
		return nil
	}
	return h.SPLink.TokenFor(sub)
}
