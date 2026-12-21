package store

import "context"

// ActivePlaylist is a member's active playlist in a room (see migration 008).
type ActivePlaylist struct {
	FolderID     int64
	LastPosition int64 // folder_items.position of the last track played, 0 before the first
}

// ActivePlaylists returns the room's active playlists by member.
func (s *Store) ActivePlaylists(ctx context.Context, roomID int64) (map[string]ActivePlaylist, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT user_sub, folder_id, last_position FROM active_playlists WHERE room_id = ?`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ActivePlaylist{}
	for rows.Next() {
		var sub string
		var p ActivePlaylist
		if err := rows.Scan(&sub, &p.FolderID, &p.LastPosition); err != nil {
			return nil, err
		}
		out[sub] = p
	}
	return out, rows.Err()
}

// SetActivePlaylist makes folderID sub's active playlist in the room, from its first track.
func (s *Store) SetActivePlaylist(ctx context.Context, roomID int64, sub string, folderID int64) error {
	_, err := s.q.ExecContext(ctx, `INSERT INTO active_playlists (room_id, user_sub, folder_id, last_position) VALUES (?, ?, ?, 0)
		ON CONFLICT (room_id, user_sub) DO UPDATE SET folder_id = excluded.folder_id, last_position = 0`, roomID, sub, folderID)
	return err
}

func (s *Store) SetPlaylistPosition(ctx context.Context, roomID int64, sub string, pos int64) error {
	return mustAffect(s.q.ExecContext(ctx, `UPDATE active_playlists SET last_position = ? WHERE room_id = ? AND user_sub = ?`, pos, roomID, sub))
}

func (s *Store) ClearActivePlaylist(ctx context.Context, roomID int64, sub string) error {
	_, err := s.q.ExecContext(ctx, `DELETE FROM active_playlists WHERE room_id = ? AND user_sub = ?`, roomID, sub)
	return err
}

// NextFolderTrack returns the first track of folderID after position after,
// wrapping to the first one: a playlist loops. ErrNotFound if the folder is
// empty or gone.
func (s *Store) NextFolderTrack(ctx context.Context, folderID, after int64) (int64, Track, error) {
	var pos int64
	t, err := scanTrack(s.q.QueryRowContext(ctx, `SELECT i.position, `+trackCols+`
		FROM folder_items i JOIN tracks t ON t.key = i.track_key
		WHERE i.folder_id = ? ORDER BY CASE WHEN i.position > ? THEN 0 ELSE 1 END, i.position LIMIT 1`, folderID, after), &pos)
	return pos, t, notFound(err)
}

// OwnsFolder fails with ErrNotFound unless folderID is one of sub's folders.
func (s *Store) OwnsFolder(ctx context.Context, sub string, folderID int64) error {
	var n int
	if err := s.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM folders WHERE id = ? AND user_sub = ?`, folderID, sub).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
