package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

var (
	ErrInvalidInvite    = errors.New("invalid invite")
	ErrUsernameTaken    = errors.New("username taken")
	ErrDisplayNameTaken = errors.New("display name taken")
)

// LocalAccount is a username/password account; its users row holds the display name.
type LocalAccount struct {
	Sub          string
	Username     string
	PasswordHash string
	// FailedLogins and LockedUntil mirror unused columns: lockouts are now kept
	// in memory per (username, client IP), see auth.lockouts.
	FailedLogins int
	LockedUntil  int64 // 0: not locked
}

type Invite struct {
	ID            int64
	CreatedBy     string
	CreatedByName string
	CreatedAt     int64
	ExpiresAt     int64
	MaxUses       *int // nil: unlimited
	Uses          int
	RevokedAt     int64
	Note          string
}

type LocalAccountView struct {
	Sub         string
	Username    string
	DisplayName string
	CreatedAt   int64
	InviteNote  string
}

const localCols = `sub, username, password_hash, failed_logins, locked_until`

func scanLocal(row *sql.Row) (LocalAccount, error) {
	var a LocalAccount
	var locked sql.NullInt64
	err := row.Scan(&a.Sub, &a.Username, &a.PasswordHash, &a.FailedLogins, &locked)
	a.LockedUntil = locked.Int64
	return a, notFound(err)
}

func (s *Store) LocalAccountByUsername(ctx context.Context, username string) (LocalAccount, error) {
	return scanLocal(s.q.QueryRowContext(ctx, `SELECT `+localCols+` FROM local_accounts WHERE username = ?`, username))
}

func (s *Store) LocalAccountBySub(ctx context.Context, sub string) (LocalAccount, error) {
	return scanLocal(s.q.QueryRowContext(ctx, `SELECT `+localCols+` FROM local_accounts WHERE sub = ?`, sub))
}

// UsernameTaken reports whether a local account already uses username.
func (s *Store) UsernameTaken(ctx context.Context, username string) (bool, error) {
	var n int
	err := s.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM local_accounts WHERE username = ?`, username).Scan(&n)
	return n > 0, err
}

// DisplayNameTaken reports whether a user already has name as display name,
// ignoring case and surrounding spaces.
// shortcut: scans every users row (Unicode case folding is not in SQLite); add a normalized indexed column if users reach the thousands.
func (s *Store) DisplayNameTaken(ctx context.Context, name string) (bool, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT display_name FROM users`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	name = strings.TrimSpace(name)
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return false, err
		}
		if strings.EqualFold(strings.TrimSpace(n), name) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *Store) SetPasswordHash(ctx context.Context, sub, hash string, now int64) error {
	return mustAffect(s.q.ExecContext(ctx, `UPDATE local_accounts SET password_hash = ?, updated_at = ? WHERE sub = ?`, hash, now, sub))
}

// ChangePassword stores the new hash and deletes every session of sub, in one transaction.
func (s *Store) ChangePassword(ctx context.Context, sub, hash string, now int64) error {
	return s.WithTx(ctx, func(tx *Store) error {
		if err := tx.SetPasswordHash(ctx, sub, hash, now); err != nil {
			return err
		}
		_, err := tx.q.ExecContext(ctx, `DELETE FROM sessions WHERE user_sub = ?`, sub)
		return err
	})
}

// validInvite is the WHERE clause of a usable invite (args: token_hash, now).
const validInvite = `token_hash = ? AND revoked_at IS NULL AND expires_at > ? AND (max_uses IS NULL OR uses < max_uses)`

// ValidInvite returns the expiry of a usable invite, ErrInvalidInvite otherwise.
func (s *Store) ValidInvite(ctx context.Context, tokenHash []byte, now int64) (int64, error) {
	var exp int64
	err := s.q.QueryRowContext(ctx, `SELECT expires_at FROM invites WHERE `+validInvite, tokenHash, now).Scan(&exp)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrInvalidInvite
	}
	return exp, err
}

// RegisterLocal consumes one use of the invite and creates the user and the
// account in one transaction (immediate: concurrent registrations serialize,
// so a max_uses=1 invite is used at most once).
func (s *Store) RegisterLocal(ctx context.Context, tokenHash []byte, a LocalAccount, displayName string, now int64) error {
	return s.WithTx(ctx, func(tx *Store) error {
		var inviteID int64
		var roomID sql.NullInt64
		err := tx.q.QueryRowContext(ctx, `UPDATE invites SET uses = uses + 1 WHERE `+validInvite+` RETURNING id, room_id`, tokenHash, now).Scan(&inviteID, &roomID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalidInvite
		} else if err != nil {
			return err
		}
		if taken, err := tx.UsernameTaken(ctx, a.Username); err != nil {
			return err
		} else if taken {
			return ErrUsernameTaken
		}
		if taken, err := tx.DisplayNameTaken(ctx, displayName); err != nil {
			return err
		} else if taken {
			return ErrDisplayNameTaken
		}
		if err := tx.UpsertUser(ctx, User{Sub: a.Sub, Name: displayName}, now); err != nil {
			return err
		}
		_, err = tx.q.ExecContext(ctx, `INSERT INTO local_accounts (sub, username, password_hash, created_at, updated_at, invite_id)
			VALUES (?, ?, ?, ?, ?, ?)`, a.Sub, a.Username, a.PasswordHash, now, now, inviteID)
		if err != nil || !roomID.Valid { // room_id is set null when the room is deleted
			return err
		}
		return tx.AddMember(ctx, roomID.Int64, a.Sub, now)
	})
}

func (s *Store) ListLocalAccounts(ctx context.Context) ([]LocalAccountView, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT a.sub, a.username, u.display_name, a.created_at, COALESCE(i.note, '')
		FROM local_accounts a JOIN users u ON u.sub = a.sub LEFT JOIN invites i ON i.id = a.invite_id ORDER BY a.created_at, a.username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LocalAccountView{}
	for rows.Next() {
		var v LocalAccountView
		if err := rows.Scan(&v.Sub, &v.Username, &v.DisplayName, &v.CreatedAt, &v.InviteNote); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// DeleteLocalUser deletes a local account's users row; the cascade removes
// the account, its sessions, queue, rotation slot, folders and Spotify link.
// Non-local subs are refused with ErrNotFound.
func (s *Store) DeleteLocalUser(ctx context.Context, sub string) error {
	return mustAffect(s.q.ExecContext(ctx, `DELETE FROM users WHERE sub = ? AND sub IN (SELECT sub FROM local_accounts)`, sub))
}

// CreateInvite stores an account invite; roomID 0 means no room, otherwise
// registering through it also joins that room.
func (s *Store) CreateInvite(ctx context.Context, tokenHash []byte, createdBy string, now, expiresAt int64, maxUses *int, note string, roomID int64) (int64, error) {
	res, err := s.q.ExecContext(ctx, `INSERT INTO invites (token_hash, created_by, created_at, expires_at, max_uses, note, room_id) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		tokenHash, createdBy, now, expiresAt, maxUses, sql.NullString{String: note, Valid: note != ""}, sql.NullInt64{Int64: roomID, Valid: roomID != 0})
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) RevokeInvite(ctx context.Context, id, now int64) error {
	return mustAffect(s.q.ExecContext(ctx, `UPDATE invites SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ?`, now, id))
}

func (s *Store) ListInvites(ctx context.Context) ([]Invite, error) {
	return scanInvites(s.q.QueryContext(ctx, `SELECT i.id, i.created_by, COALESCE(u.display_name, i.created_by), i.created_at, i.expires_at,
		i.max_uses, i.uses, i.revoked_at, COALESCE(i.note, '') FROM invites i LEFT JOIN users u ON u.sub = i.created_by ORDER BY i.id DESC`))
}

func scanInvites(rows *sql.Rows, err error) ([]Invite, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Invite{}
	for rows.Next() {
		var v Invite
		var max, rev sql.NullInt64
		if err := rows.Scan(&v.ID, &v.CreatedBy, &v.CreatedByName, &v.CreatedAt, &v.ExpiresAt, &max, &v.Uses, &rev, &v.Note); err != nil {
			return nil, err
		}
		if max.Valid {
			n := int(max.Int64)
			v.MaxUses = &n
		}
		v.RevokedAt = rev.Int64
		out = append(out, v)
	}
	return out, rows.Err()
}
