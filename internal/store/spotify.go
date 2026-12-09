package store

import (
	"context"
	"database/sql"
)

// SpotifyLink is a user's Spotify connection. RefreshEnc is encrypted by the
// caller (internal/auth): the store never sees the refresh token.
type SpotifyLink struct {
	RefreshEnc  []byte
	SpotifyID   string
	DisplayName string
}

func (s *Store) UpsertSpotifyLink(ctx context.Context, sub string, l SpotifyLink, now int64) error {
	_, err := s.q.ExecContext(ctx, `INSERT INTO spotify_links (user_sub, refresh_enc, spotify_id, display_name, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (user_sub) DO UPDATE SET refresh_enc = excluded.refresh_enc, spotify_id = excluded.spotify_id,
			display_name = excluded.display_name, updated_at = excluded.updated_at`,
		sub, l.RefreshEnc, l.SpotifyID, l.DisplayName, now, now)
	return err
}

func (s *Store) SpotifyLink(ctx context.Context, sub string) (SpotifyLink, error) {
	var l SpotifyLink
	var name sql.NullString
	err := s.q.QueryRowContext(ctx, `SELECT refresh_enc, spotify_id, display_name FROM spotify_links WHERE user_sub = ?`, sub).
		Scan(&l.RefreshEnc, &l.SpotifyID, &name)
	l.DisplayName = name.String
	return l, notFound(err)
}

// ReplaceSpotifyRefresh stores a rotated refresh token, only if the row still
// holds old (a concurrent disconnect or reconnect wins).
func (s *Store) ReplaceSpotifyRefresh(ctx context.Context, sub string, old, enc []byte, now int64) error {
	return mustAffect(s.q.ExecContext(ctx, `UPDATE spotify_links SET refresh_enc = ?, updated_at = ? WHERE user_sub = ? AND refresh_enc = ?`,
		enc, now, sub, old))
}

// DeleteSpotifyLink deletes sub's link; with old non-nil, only if it still holds that refresh token.
func (s *Store) DeleteSpotifyLink(ctx context.Context, sub string, old []byte) error {
	if old == nil {
		_, err := s.q.ExecContext(ctx, `DELETE FROM spotify_links WHERE user_sub = ?`, sub)
		return err
	}
	_, err := s.q.ExecContext(ctx, `DELETE FROM spotify_links WHERE user_sub = ? AND refresh_enc = ?`, sub, old)
	return err
}
