package store

import "context"

// FinishedPlay is a play that ran to its end or was voted out.
type FinishedPlay struct {
	TrackKey  string
	StartedAt int64
	DurationS int
	Voted     bool
}

// FinishedPlays returns sub's plays started since since, in every room, most
// recent first. Failures, timeouts and manual skips are left out.
func (s *Store) FinishedPlays(ctx context.Context, sub string, since int64, limit int) ([]FinishedPlay, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT p.track_key, p.started_at, t.duration_s, p.end_reason FROM plays p JOIN tracks t ON t.key = p.track_key
		WHERE p.user_sub = ? AND p.started_at >= ? AND p.end_reason IN ('eof', 'voted') ORDER BY p.started_at DESC, p.ended_at DESC LIMIT ?`, sub, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FinishedPlay
	for rows.Next() {
		var p FinishedPlay
		var reason string
		if err := rows.Scan(&p.TrackKey, &p.StartedAt, &p.DurationS, &reason); err != nil {
			return nil, err
		}
		p.Voted = reason == "voted"
		out = append(out, p)
	}
	return out, rows.Err()
}

// Unlock records an achievement and reports whether it is new. A deleted user unlocks nothing.
func (s *Store) Unlock(ctx context.Context, sub, code string, now int64) (bool, error) {
	res, err := s.q.ExecContext(ctx, `INSERT INTO achievements (user_sub, code, unlocked_at)
		SELECT sub, CAST(? AS TEXT), CAST(? AS BIGINT) FROM users WHERE sub = ? ON CONFLICT DO NOTHING`, code, now, sub)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Achievements returns when sub unlocked each of their achievements, by code.
func (s *Store) Achievements(ctx context.Context, sub string) (map[string]int64, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT code, unlocked_at FROM achievements WHERE user_sub = ?`, sub)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var code string
		var at int64
		if err := rows.Scan(&code, &at); err != nil {
			return nil, err
		}
		out[code] = at
	}
	return out, rows.Err()
}

// Score is a line of a room's leaderboard: tracks played to the end minus tracks voted out.
type Score struct {
	Sub    string
	Name   string
	Played int
	Voted  int
}

func (s *Store) Leaderboard(ctx context.Context, slug string, since int64, limit int) ([]Score, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT sub, display_name, played, voted FROM (
		SELECT u.sub, u.display_name, SUM(CASE WHEN p.end_reason = 'eof' THEN 1 ELSE 0 END) AS played, SUM(CASE WHEN p.end_reason = 'voted' THEN 1 ELSE 0 END) AS voted
		FROM plays p JOIN users u ON u.sub = p.user_sub JOIN rooms r ON r.id = p.room_id
		WHERE r.slug = ? AND p.started_at >= ? AND p.end_reason IN ('eof', 'voted') GROUP BY u.sub, u.display_name) AS s
		ORDER BY played - voted DESC, played DESC, display_name, sub LIMIT ?`, slug, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Score
	for rows.Next() {
		var sc Score
		if err := rows.Scan(&sc.Sub, &sc.Name, &sc.Played, &sc.Voted); err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}
