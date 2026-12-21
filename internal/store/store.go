// Package store is Teubby's persistence layer: SQLite (a file) or PostgreSQL.
// Queries use ? placeholders, rebound to $n on Postgres.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

var ErrNotFound = errors.New("not found")

type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Store wraps the database. Inside WithTx, q is the transaction.
type Store struct {
	db   *sql.DB
	q    querier
	path string // the SQLite file; "" on Postgres
	pg   bool
	inTx bool
}

// conn applies rebind on Postgres.
type conn struct {
	q  querier
	pg bool
}

func (c conn) bind(query string, args []any) string {
	if c.pg && len(args) > 0 {
		return rebind(query)
	}
	return query
}

func (c conn) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.q.ExecContext(ctx, c.bind(query, args), args...)
}

func (c conn) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return c.q.QueryContext(ctx, c.bind(query, args), args...)
}

func (c conn) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return c.q.QueryRowContext(ctx, c.bind(query, args), args...)
}

// rebind turns ? placeholders into $1, $2… outside single-quoted literals.
func rebind(query string) string {
	var b strings.Builder
	n, quoted := 0, false
	for i := 0; i < len(query); i++ {
		switch c := query[i]; {
		case c == '\'':
			quoted = !quoted // '' inside a literal toggles twice
		case c == '?' && !quoted:
			n++
			b.WriteString("$" + strconv.Itoa(n))
			continue
		}
		b.WriteByte(query[i])
	}
	return b.String()
}

type User struct {
	Sub           string
	Name          string
	Email         string
	EmailVerified bool
	OIDCAdmin     bool // member of TEUBBY_ADMIN_GROUP at last login
}

type Session struct {
	IDHash            []byte
	Kind              string // "user" or "player"
	UserSub           string
	PlayerID          int64
	CSRF              []byte
	CreatedAt         int64
	ExpiresAt         int64
	AbsoluteExpiresAt int64
}

type Player struct {
	ID        int64
	Name      string
	RoomID    int64
	RoomSlug  string // ListPlayers only
	CreatedAt int64
	RevokedAt int64 // 0 if active
}

type Track struct {
	Key          string   `json:"key"`
	Source       string   `json:"source"`
	SourceID     string   `json:"source_id"`
	CanonicalURL string   `json:"canonical_url"`
	Title        string   `json:"title"`
	Uploader     string   `json:"uploader"`
	DurationS    int      `json:"duration_s"`
	ThumbnailURL string   `json:"thumbnail_url"`
	FetchedAt    int64    `json:"fetched_at"`
	CoverID      string   `json:"-"`                 // Navidrome coverArt id, nd only
	GainDB       *float64 `json:"gain_db,omitempty"` // player volume correction, nd only
}

type QueueItem struct {
	ID    int64
	Track Track
}

type RoomRow struct {
	CurrentPlayID   string
	CurrentItemJSON string
	Paused          bool
	Failures        int
	LastHelloAt     int64
}

// Connect opens Postgres when databaseURL is set, the SQLite file at path otherwise.
func Connect(ctx context.Context, databaseURL, path string) (*Store, error) {
	if databaseURL != "" {
		return OpenPostgres(ctx, databaseURL)
	}
	return Open(ctx, path)
}

// Open opens (creating if needed) and migrates the SQLite database at path.
func Open(ctx context.Context, path string) (*Store, error) {
	dsn := "file:" + (&url.URL{Path: path}).EscapedPath() +
		"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, q: conn{q: db}, path: path}
	if err := s.migrateSQLite(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// OpenPostgres connects to a postgres:// URL and migrates the schema.
// Its errors name the database and host, never the URL.
func OpenPostgres(ctx context.Context, databaseURL string) (*Store, error) {
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return nil, errors.New("TEUBBY_DATABASE_URL: invalid connection string")
	}
	db.SetMaxOpenConns(10)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		var ce *pgconn.ConnectError
		if errors.As(err, &ce) { // its message also names the user: keep only the per-host part
			return nil, fmt.Errorf("postgres database %q: %w", ce.Config.Database, errors.Unwrap(ce))
		}
		return nil, fmt.Errorf("postgres: %w", err)
	}
	s := &Store{db: db, q: conn{q: db, pg: true}, pg: true}
	if err := s.migratePostgres(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error                   { return s.db.Close() }
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// Postgres reports whether the store is on PostgreSQL (no file, no internal backups).
func (s *Store) Postgres() bool { return s.pg }

// WithTx runs fn in a transaction, rolled back if fn returns an error.
// SQLite transactions are immediate (_txlock), so they serialize. Postgres
// ones are SERIALIZABLE, for the same check-then-write guarantee, and fn is
// rerun after a serialization failure or a deadlock: fn must only touch the
// database and variables it sets on every run.
func (s *Store) WithTx(ctx context.Context, fn func(tx *Store) error) error {
	if s.inTx {
		return fn(s)
	}
	if !s.pg {
		return s.runTx(ctx, nil, fn)
	}
	for i := 0; ; i++ {
		err := s.runTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable}, fn)
		var pe *pgconn.PgError
		if i == 49 || !errors.As(err, &pe) || (pe.Code != "40001" && pe.Code != "40P01") {
			return err
		}
		time.Sleep(time.Duration(1+rand.IntN(5*(i+1))) * time.Millisecond)
	}
}

func (s *Store) runTx(ctx context.Context, opts *sql.TxOptions, fn func(tx *Store) error) error {
	tx, err := s.db.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	if err := fn(&Store{db: s.db, q: conn{q: tx, pg: s.pg}, path: s.path, pg: s.pg, inTx: true}); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

var ErrPostgresBackup = errors.New("backups are SQLite-only: on Postgres, backups are the database's job")

// Backup writes a consistent copy of the SQLite database to dst (VACUUM INTO).
func (s *Store) Backup(ctx context.Context, dst string) error {
	if s.pg {
		return ErrPostgresBackup
	}
	_, err := s.db.ExecContext(ctx, "VACUUM INTO ?", dst)
	return err
}

// PruneBackups keeps the `keep` most recent teubby-*.db files in dir.
func PruneBackups(dir string, keep int) error {
	files, err := filepath.Glob(filepath.Join(dir, "teubby-*.db"))
	if err != nil {
		return err
	}
	sort.Strings(files) // names embed YYYYMMDD, so lexical order is chronological
	for len(files) > keep {
		if err := os.Remove(files[0]); err != nil {
			return err
		}
		files = files[1:]
	}
	return nil
}

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func mustAffect(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- users and sessions ---

func (s *Store) UpsertUser(ctx context.Context, u User, now int64) error {
	_, err := s.q.ExecContext(ctx, `INSERT INTO users (sub, display_name, email, email_verified, oidc_admin, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (sub) DO UPDATE SET display_name = excluded.display_name, email = excluded.email,
			email_verified = excluded.email_verified, oidc_admin = excluded.oidc_admin, updated_at = excluded.updated_at`,
		u.Sub, u.Name, u.Email, u.EmailVerified, u.OIDCAdmin, now, now)
	return err
}

func (s *Store) User(ctx context.Context, sub string) (User, error) {
	u := User{Sub: sub}
	var email sql.NullString
	err := s.q.QueryRowContext(ctx, `SELECT display_name, email, email_verified, oidc_admin FROM users WHERE sub = ?`, sub).
		Scan(&u.Name, &email, &u.EmailVerified, &u.OIDCAdmin)
	u.Email = email.String
	return u, notFound(err)
}

func (s *Store) CreateSession(ctx context.Context, se Session) error {
	_, err := s.q.ExecContext(ctx, `INSERT INTO sessions
		(id_hash, kind, user_sub, player_id, csrf_token, created_at, expires_at, absolute_expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		se.IDHash, se.Kind, sql.NullString{String: se.UserSub, Valid: se.UserSub != ""},
		sql.NullInt64{Int64: se.PlayerID, Valid: se.PlayerID != 0},
		se.CSRF, se.CreatedAt, se.ExpiresAt, se.AbsoluteExpiresAt)
	return err
}

func (s *Store) SessionByHash(ctx context.Context, h []byte) (Session, error) {
	se := Session{IDHash: h}
	var sub sql.NullString
	var pid sql.NullInt64
	err := s.q.QueryRowContext(ctx, `SELECT kind, user_sub, player_id, csrf_token, created_at, expires_at, absolute_expires_at
		FROM sessions WHERE id_hash = ?`, h).
		Scan(&se.Kind, &sub, &pid, &se.CSRF, &se.CreatedAt, &se.ExpiresAt, &se.AbsoluteExpiresAt)
	se.UserSub, se.PlayerID = sub.String, pid.Int64
	return se, notFound(err)
}

// TouchSession extends a session's sliding expiry.
func (s *Store) TouchSession(ctx context.Context, h []byte, expiresAt int64) error {
	_, err := s.q.ExecContext(ctx, `UPDATE sessions SET expires_at = ? WHERE id_hash = ?`, expiresAt, h)
	return err
}

func (s *Store) DeleteSession(ctx context.Context, h []byte) error {
	_, err := s.q.ExecContext(ctx, `DELETE FROM sessions WHERE id_hash = ?`, h)
	return err
}

func (s *Store) PurgeExpiredSessions(ctx context.Context, now int64) error {
	_, err := s.q.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ? OR absolute_expires_at <= ?`, now, now)
	return err
}

// --- players ---

func (s *Store) CreatePlayer(ctx context.Context, name string, roomID int64, tokenHash []byte, now int64) (int64, error) {
	var id int64
	err := s.q.QueryRowContext(ctx, `INSERT INTO players (name, token_hash, created_at, room_id) VALUES (?, ?, ?, ?) RETURNING id`,
		name, tokenHash, now, roomID).Scan(&id)
	return id, err
}

func (s *Store) PlayerByTokenHash(ctx context.Context, h []byte) (Player, error) {
	var p Player
	var rev sql.NullInt64
	err := s.q.QueryRowContext(ctx, `SELECT id, name, created_at, revoked_at, room_id FROM players WHERE token_hash = ?`, h).
		Scan(&p.ID, &p.Name, &p.CreatedAt, &rev, &p.RoomID)
	p.RevokedAt = rev.Int64
	return p, notFound(err)
}

// PlayerRoom returns the room of an active player, ErrNotFound if it is revoked or missing.
func (s *Store) PlayerRoom(ctx context.Context, id int64) (int64, error) {
	var room int64
	err := s.q.QueryRowContext(ctx, `SELECT room_id FROM players WHERE id = ? AND revoked_at IS NULL`, id).Scan(&room)
	return room, notFound(err)
}

// PlayerRevoked reports true if the player is revoked or does not exist.
func (s *Store) PlayerRevoked(ctx context.Context, id int64) (bool, error) {
	var rev sql.NullInt64
	err := s.q.QueryRowContext(ctx, `SELECT revoked_at FROM players WHERE id = ?`, id).Scan(&rev)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return rev.Valid, err
}

// RevokePlayer marks the player revoked and deletes its sessions.
func (s *Store) RevokePlayer(ctx context.Context, id int64, now int64) error {
	return s.WithTx(ctx, func(tx *Store) error {
		if err := mustAffect(tx.q.ExecContext(ctx, `UPDATE players SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, now, id)); err != nil {
			return err
		}
		_, err := tx.q.ExecContext(ctx, `DELETE FROM sessions WHERE player_id = ?`, id)
		return err
	})
}

func (s *Store) ListPlayers(ctx context.Context) ([]Player, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT p.id, p.name, p.created_at, p.revoked_at, p.room_id, r.slug
		FROM players p JOIN rooms r ON r.id = p.room_id ORDER BY p.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Player
	for rows.Next() {
		var p Player
		var rev sql.NullInt64
		if err := rows.Scan(&p.ID, &p.Name, &p.CreatedAt, &rev, &p.RoomID, &p.RoomSlug); err != nil {
			return nil, err
		}
		p.RevokedAt = rev.Int64
		out = append(out, p)
	}
	return out, rows.Err()
}

// --- tracks ---

func (s *Store) UpsertTrack(ctx context.Context, t Track) error {
	_, err := s.q.ExecContext(ctx, `INSERT INTO tracks (key, source, source_id, canonical_url, title, uploader, duration_s, thumbnail_url, fetched_at, cover_id, gain_db)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET canonical_url = excluded.canonical_url, title = excluded.title,
			uploader = excluded.uploader, duration_s = excluded.duration_s, thumbnail_url = excluded.thumbnail_url,
			fetched_at = excluded.fetched_at, cover_id = excluded.cover_id, gain_db = excluded.gain_db`,
		t.Key, t.Source, t.SourceID, t.CanonicalURL, t.Title, t.Uploader, t.DurationS, t.ThumbnailURL, t.FetchedAt, t.CoverID, t.GainDB)
	return err
}

const trackCols = `t.key, t.source, t.source_id, t.canonical_url, t.title, COALESCE(t.uploader, ''), t.duration_s, COALESCE(t.thumbnail_url, ''), t.fetched_at, COALESCE(t.cover_id, ''), t.gain_db`

func scanTrack(sc interface{ Scan(...any) error }, extra ...any) (Track, error) {
	var t Track
	err := sc.Scan(append(extra, &t.Key, &t.Source, &t.SourceID, &t.CanonicalURL, &t.Title, &t.Uploader, &t.DurationS, &t.ThumbnailURL, &t.FetchedAt, &t.CoverID, &t.GainDB)...)
	return t, err
}

func (s *Store) Track(ctx context.Context, key string) (Track, error) {
	t, err := scanTrack(s.q.QueryRowContext(ctx, `SELECT `+trackCols+` FROM tracks t WHERE t.key = ?`, key))
	return t, notFound(err)
}

// --- queues (per room) ---

func (s *Store) AddQueueItem(ctx context.Context, roomID int64, sub, trackKey string, now int64) (int64, error) {
	return s.insertQueueItem(ctx, `MAX(position), 0) + 1`, roomID, sub, trackKey, now)
}

// insertQueueItem computes the position (pos: the COALESCE arguments) and
// inserts in one transaction, so concurrent inserts cannot share a position.
func (s *Store) insertQueueItem(ctx context.Context, pos string, roomID int64, sub, trackKey string, now int64) (int64, error) {
	var id int64
	err := s.WithTx(ctx, func(tx *Store) error {
		return tx.q.QueryRowContext(ctx, `INSERT INTO queue_items (room_id, user_sub, track_key, position, added_at)
			VALUES (?, ?, ?, (SELECT COALESCE(`+pos+` FROM queue_items WHERE room_id = ? AND user_sub = ?), ?) RETURNING id`,
			roomID, sub, trackKey, roomID, sub, now).Scan(&id)
	})
	return id, err
}

// PushFrontQueueItem inserts an item at the head of sub's queue.
func (s *Store) PushFrontQueueItem(ctx context.Context, roomID int64, sub, trackKey string, now int64) (int64, error) {
	return s.insertQueueItem(ctx, `MIN(position), 1) - 1`, roomID, sub, trackKey, now)
}

func (s *Store) RemoveQueueItem(ctx context.Context, roomID, id int64) error {
	return mustAffect(s.q.ExecContext(ctx, `DELETE FROM queue_items WHERE id = ? AND room_id = ?`, id, roomID))
}

// SetQueueOrder renumbers sub's queue 1..n in the order of ids, which must be
// exactly its items. (room, sub, position) is unique and Postgres checks it
// row by row, so one statement first shifts every item below both the current
// minimum and 1, then each item takes its rank.
func (s *Store) SetQueueOrder(ctx context.Context, roomID int64, sub string, ids []int64) error {
	return s.WithTx(ctx, func(tx *Store) error {
		var lo, hi int64
		if err := tx.q.QueryRowContext(ctx, `SELECT COALESCE(MIN(position), 0), COALESCE(MAX(position), 0) FROM queue_items WHERE room_id = ? AND user_sub = ?`,
			roomID, sub).Scan(&lo, &hi); err != nil {
			return err
		}
		if _, err := tx.q.ExecContext(ctx, `UPDATE queue_items SET position = position - ? WHERE room_id = ? AND user_sub = ?`,
			hi-lo+1+max(lo, 0), roomID, sub); err != nil {
			return err
		}
		for i, id := range ids {
			if err := mustAffect(tx.q.ExecContext(ctx, `UPDATE queue_items SET position = ? WHERE id = ? AND room_id = ? AND user_sub = ?`,
				i+1, id, roomID, sub)); err != nil {
				return err
			}
		}
		return nil
	})
}

// MoveQueueItemToEdge puts item id first (front) or last in sub's queue, in
// one statement: the cheap path of a reorder.
func (s *Store) MoveQueueItemToEdge(ctx context.Context, roomID int64, sub string, id int64, front bool) error {
	pos := `MAX(position) + 1`
	if front {
		pos = `MIN(position) - 1`
	}
	return mustAffect(s.q.ExecContext(ctx, `UPDATE queue_items SET position =
		(SELECT `+pos+` FROM queue_items WHERE room_id = ? AND user_sub = ?) WHERE id = ? AND room_id = ? AND user_sub = ?`,
		roomID, sub, id, roomID, sub))
}

// PopQueueItem removes and returns the head of sub's queue.
func (s *Store) PopQueueItem(ctx context.Context, roomID int64, sub string) (QueueItem, error) {
	var it QueueItem
	err := s.WithTx(ctx, func(tx *Store) error {
		var err error
		it.Track, err = scanTrack(tx.q.QueryRowContext(ctx, `SELECT q.id, `+trackCols+`
			FROM queue_items q JOIN tracks t ON t.key = q.track_key
			WHERE q.room_id = ? AND q.user_sub = ? ORDER BY q.position LIMIT 1`, roomID, sub), &it.ID)
		if err != nil {
			return notFound(err)
		}
		_, err = tx.q.ExecContext(ctx, `DELETE FROM queue_items WHERE id = ?`, it.ID)
		return err
	})
	return it, err
}

func (s *Store) DeleteQueue(ctx context.Context, roomID int64, sub string) error {
	_, err := s.q.ExecContext(ctx, `DELETE FROM queue_items WHERE room_id = ? AND user_sub = ?`, roomID, sub)
	return err
}

func (s *Store) QueueOf(ctx context.Context, roomID int64, sub string) ([]QueueItem, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT q.id, `+trackCols+`
		FROM queue_items q JOIN tracks t ON t.key = q.track_key
		WHERE q.room_id = ? AND q.user_sub = ? ORDER BY q.position`, roomID, sub)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []QueueItem
	for rows.Next() {
		var it QueueItem
		if it.Track, err = scanTrack(rows, &it.ID); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// --- rotation (per room) ---

func (s *Store) Rotation(ctx context.Context, roomID int64) ([]string, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT user_sub FROM rotation WHERE room_id = ? ORDER BY position`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var sub string
		if err := rows.Scan(&sub); err != nil {
			return nil, err
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

// SetRotation rewrites the whole rotation order of a room.
func (s *Store) SetRotation(ctx context.Context, roomID int64, subs []string) error {
	return s.WithTx(ctx, func(tx *Store) error {
		if _, err := tx.q.ExecContext(ctx, `DELETE FROM rotation WHERE room_id = ?`, roomID); err != nil {
			return err
		}
		for i, sub := range subs {
			if _, err := tx.q.ExecContext(ctx, `INSERT INTO rotation (room_id, user_sub, position) VALUES (?, ?, ?)`, roomID, sub, i); err != nil {
				return err
			}
		}
		return nil
	})
}

// --- room state and plays ---

func (s *Store) LoadRoom(ctx context.Context, roomID int64) (RoomRow, error) {
	var r RoomRow
	var pid, item sql.NullString
	var hello sql.NullInt64
	err := s.q.QueryRowContext(ctx, `SELECT current_play_id, current_item_json, paused, consecutive_failures, last_player_hello_at
		FROM room_state WHERE room_id = ?`, roomID).Scan(&pid, &item, &r.Paused, &r.Failures, &hello)
	r.CurrentPlayID, r.CurrentItemJSON, r.LastHelloAt = pid.String, item.String, hello.Int64
	return r, notFound(err)
}

func (s *Store) SaveRoom(ctx context.Context, roomID int64, r RoomRow) error {
	_, err := s.q.ExecContext(ctx, `UPDATE room_state SET current_play_id = ?, current_item_json = ?, paused = ?,
		consecutive_failures = ?, last_player_hello_at = ? WHERE room_id = ?`,
		sql.NullString{String: r.CurrentPlayID, Valid: r.CurrentPlayID != ""},
		sql.NullString{String: r.CurrentItemJSON, Valid: r.CurrentItemJSON != ""},
		r.Paused, r.Failures, sql.NullInt64{Int64: r.LastHelloAt, Valid: r.LastHelloAt != 0}, roomID)
	return err
}

func (s *Store) InsertPlay(ctx context.Context, roomID int64, playID, trackKey, sub string, now int64) error {
	_, err := s.q.ExecContext(ctx, `INSERT INTO plays (play_id, room_id, track_key, user_sub, started_at) VALUES (?, ?, ?, ?, ?)`,
		playID, roomID, trackKey, sub, now)
	return err
}

func (s *Store) EndPlay(ctx context.Context, playID, reason string, now int64) error {
	_, err := s.q.ExecContext(ctx, `UPDATE plays SET ended_at = ?, end_reason = ? WHERE play_id = ? AND ended_at IS NULL`,
		now, reason, playID)
	return err
}

func (s *Store) PurgePlays(ctx context.Context, before int64) error {
	_, err := s.q.ExecContext(ctx, `DELETE FROM plays WHERE started_at < ?`, before)
	return err
}

// DailyBackup (SQLite only) writes dir/teubby-YYYYMMDD.db (failing if it exists) and keeps the 7 newest copies.
func (s *Store) DailyBackup(ctx context.Context, dir, day string) (string, error) {
	dst := filepath.Join(dir, "teubby-"+day+".db")
	if _, err := os.Stat(dst); err == nil {
		return "", fmt.Errorf("%s already exists", dst)
	}
	if err := s.Backup(ctx, dst); err != nil {
		return "", err
	}
	return dst, PruneBackups(dir, 7)
}
