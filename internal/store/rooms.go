package store

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	ErrInvalidSlug     = errors.New("invalid slug")
	ErrInvalidRoomName = errors.New("invalid room name")
	ErrSlugTaken       = errors.New("slug taken")
	ErrLastRoom        = errors.New("last room")
)

const (
	RoleMember  = "member"
	RoleManager = "manager"
)

type Room struct {
	ID        int64
	Slug      string
	Name      string
	CreatedAt int64
}

// UserRoom is a room as one user sees it; Role is "member", "manager" or,
// for a global admin who is not a member, "admin".
type UserRoom struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
	Role string `json:"role"`
}

type Member struct {
	Sub      string
	Name     string
	Role     string
	JoinedAt int64
}

var (
	slugRE        = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,30}[a-z0-9])?$`)
	reservedSlugs = map[string]bool{"admin": true, "api": true, "auth": true, "ws": true, "static": true, "join": true, "login": true}
)

// ValidSlug: 2 to 32 of [a-z0-9-], no leading or trailing dash, not reserved.
func ValidSlug(s string) bool { return len(s) >= 2 && slugRE.MatchString(s) && !reservedSlugs[s] }

// CleanRoomName trims name and checks 1 to 40 runes without control or format characters.
func CleanRoomName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	n := utf8.RuneCountInString(name)
	return name, utf8.ValidString(name) && n >= 1 && n <= 40 &&
		strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) < 0
}

func scanRooms(rows *sql.Rows, err error) ([]Room, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Room{}
	for rows.Next() {
		var r Room
		if err := rows.Scan(&r.ID, &r.Slug, &r.Name, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) ListRooms(ctx context.Context) ([]Room, error) {
	return scanRooms(s.q.QueryContext(ctx, `SELECT id, slug, name, created_at FROM rooms ORDER BY id`))
}

func (s *Store) RoomBySlug(ctx context.Context, slug string) (Room, error) {
	r := Room{Slug: slug}
	err := s.q.QueryRowContext(ctx, `SELECT id, name, created_at FROM rooms WHERE slug = ?`, slug).Scan(&r.ID, &r.Name, &r.CreatedAt)
	return r, notFound(err)
}

// CreateRoom validates and stores a room with its state row.
func (s *Store) CreateRoom(ctx context.Context, slug, name string, now int64) (Room, error) {
	name, ok := CleanRoomName(name)
	if !ValidSlug(slug) {
		return Room{}, ErrInvalidSlug
	} else if !ok {
		return Room{}, ErrInvalidRoomName
	}
	r := Room{Slug: slug, Name: name, CreatedAt: now}
	err := s.WithTx(ctx, func(tx *Store) error {
		var n int
		if err := tx.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM rooms WHERE slug = ?`, slug).Scan(&n); err != nil {
			return err
		} else if n > 0 {
			return ErrSlugTaken
		}
		if err := tx.q.QueryRowContext(ctx, `INSERT INTO rooms (slug, name, created_at) VALUES (?, ?, ?) RETURNING id`, slug, name, now).Scan(&r.ID); err != nil {
			return err
		}
		_, err := tx.q.ExecContext(ctx, `INSERT INTO room_state (room_id) VALUES (?)`, r.ID)
		return err
	})
	return r, err
}

func (s *Store) RenameRoom(ctx context.Context, slug, name string) (Room, error) {
	name, ok := CleanRoomName(name)
	if !ok {
		return Room{}, ErrInvalidRoomName
	}
	r := Room{Slug: slug, Name: name}
	err := s.q.QueryRowContext(ctx, `UPDATE rooms SET name = ? WHERE slug = ? RETURNING id`, name, slug).Scan(&r.ID)
	return r, notFound(err)
}

// SetRoomSlug changes a room's slug (CLI only). Invites and players point at the
// room id, so they keep working; old /r/<slug> URLs do not. Restart serve after.
func (s *Store) SetRoomSlug(ctx context.Context, slug, newSlug string) error {
	if !ValidSlug(newSlug) {
		return ErrInvalidSlug
	}
	return s.WithTx(ctx, func(tx *Store) error {
		var n int
		if err := tx.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM rooms WHERE slug = ?`, newSlug).Scan(&n); err != nil {
			return err
		} else if n > 0 {
			return ErrSlugTaken
		}
		var id int64
		return notFound(tx.q.QueryRowContext(ctx, `UPDATE rooms SET slug = ? WHERE slug = ? RETURNING id`, newSlug, slug).Scan(&id))
	})
}

// DeleteRoom deletes a room unless it is the last one. The cascade removes its
// members, invites, queues, rotation, plays, state and players (with their
// sessions); account invites pointing at it lose their room.
func (s *Store) DeleteRoom(ctx context.Context, slug string) (Room, error) {
	var r Room
	err := s.WithTx(ctx, func(tx *Store) error {
		var err error
		if r, err = tx.RoomBySlug(ctx, slug); err != nil {
			return err
		}
		var n int
		if err := tx.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM rooms`).Scan(&n); err != nil {
			return err
		} else if n <= 1 {
			return ErrLastRoom
		}
		_, err = tx.q.ExecContext(ctx, `DELETE FROM rooms WHERE id = ?`, r.ID)
		return err
	})
	return r, err
}

// --- members ---

// AddMember makes sub a member of the room; an existing membership (and its role) is kept.
func (s *Store) AddMember(ctx context.Context, roomID int64, sub string, now int64) error {
	_, err := s.q.ExecContext(ctx, `INSERT INTO room_members (room_id, user_sub, role, joined_at) VALUES (?, ?, 'member', ?)
		ON CONFLICT DO NOTHING`, roomID, sub, now)
	return err
}

// MemberRole returns sub's role in the room, ErrNotFound if not a member.
func (s *Store) MemberRole(ctx context.Context, roomID int64, sub string) (string, error) {
	var role string
	err := s.q.QueryRowContext(ctx, `SELECT role FROM room_members WHERE room_id = ? AND user_sub = ?`, roomID, sub).Scan(&role)
	return role, notFound(err)
}

// MemberRoleBySlug returns the room and sub's role in it. An unknown room and
// a room sub is not a member of give the same ErrNotFound from the same query.
func (s *Store) MemberRoleBySlug(ctx context.Context, slug, sub string) (Room, string, error) {
	r := Room{Slug: slug}
	var role string
	err := s.q.QueryRowContext(ctx, `SELECT r.id, r.name, r.created_at, m.role FROM room_members m JOIN rooms r ON r.id = m.room_id
		WHERE r.slug = ? AND m.user_sub = ?`, slug, sub).Scan(&r.ID, &r.Name, &r.CreatedAt, &role)
	return r, role, notFound(err)
}

func (s *Store) SetMemberRole(ctx context.Context, roomID int64, sub, role string) error {
	return mustAffect(s.q.ExecContext(ctx, `UPDATE room_members SET role = ? WHERE room_id = ? AND user_sub = ?`, role, roomID, sub))
}

// RemoveMember deletes a membership. onlyRole, when set, must match the
// current role (so a manager cannot remove a manager promoted meanwhile).
func (s *Store) RemoveMember(ctx context.Context, roomID int64, sub, onlyRole string) error {
	return mustAffect(s.q.ExecContext(ctx, `DELETE FROM room_members WHERE room_id = ? AND user_sub = ? AND (? = '' OR role = ?)`,
		roomID, sub, onlyRole, onlyRole))
}

func (s *Store) ListMembers(ctx context.Context, roomID int64) ([]Member, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT m.user_sub, u.display_name, m.role, m.joined_at FROM room_members m
		JOIN users u ON u.sub = m.user_sub WHERE m.room_id = ? ORDER BY m.joined_at, m.user_sub`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Member{}
	for rows.Next() {
		var m Member
		if err := rows.Scan(&m.Sub, &m.Name, &m.Role, &m.JoinedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// UserRooms lists the rooms sub is a member of, or every room when all is
// true (a global admin; role "admin" where not a member).
func (s *Store) UserRooms(ctx context.Context, sub string, all bool) ([]UserRoom, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT r.slug, r.name, COALESCE(m.role, 'admin') FROM rooms r
		LEFT JOIN room_members m ON m.room_id = r.id AND m.user_sub = ? WHERE ? OR m.role IS NOT NULL ORDER BY r.id`, sub, all)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UserRoom{}
	for rows.Next() {
		var r UserRoom
		if err := rows.Scan(&r.Slug, &r.Name, &r.Role); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// --- room invites ---

func (s *Store) CreateRoomInvite(ctx context.Context, roomID int64, tokenHash []byte, createdBy string, now, expiresAt int64, maxUses *int, note string) (int64, error) {
	var id int64
	err := s.q.QueryRowContext(ctx, `INSERT INTO room_invites (room_id, token_hash, created_by, created_at, expires_at, max_uses, note)
		VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING id`, roomID, tokenHash, createdBy, now, expiresAt, maxUses, sql.NullString{String: note, Valid: note != ""}).Scan(&id)
	return id, err
}

// RevokeRoomInvite only touches an invite of this room: another room's id is ErrNotFound.
func (s *Store) RevokeRoomInvite(ctx context.Context, roomID, id, now int64) error {
	return mustAffect(s.q.ExecContext(ctx, `UPDATE room_invites SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ? AND room_id = ?`, now, id, roomID))
}

func (s *Store) ListRoomInvites(ctx context.Context, roomID int64) ([]Invite, error) {
	return scanInvites(s.q.QueryContext(ctx, `SELECT i.id, i.created_by, COALESCE(u.display_name, i.created_by), i.created_at, i.expires_at,
		i.max_uses, i.uses, i.revoked_at, COALESCE(i.note, '') FROM room_invites i LEFT JOIN users u ON u.sub = i.created_by
		WHERE i.room_id = ? ORDER BY i.id DESC`, roomID))
}

// JoinRoom adds sub to the room of a usable invite and returns the room's
// slug. A member already in the room gets the slug without using the invite;
// otherwise one use is consumed in the same (immediate) transaction, so
// concurrent joins never exceed max_uses.
func (s *Store) JoinRoom(ctx context.Context, tokenHash []byte, sub string, now int64) (string, error) {
	var slug string
	err := s.WithTx(ctx, func(tx *Store) error {
		var roomID int64
		err := tx.q.QueryRowContext(ctx, `SELECT i.room_id, r.slug FROM room_invites i JOIN rooms r ON r.id = i.room_id WHERE i.`+validInvite,
			tokenHash, now).Scan(&roomID, &slug)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalidInvite
		} else if err != nil {
			return err
		}
		if _, err := tx.MemberRole(ctx, roomID, sub); err == nil {
			return nil
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		if err := mustAffect(tx.q.ExecContext(ctx, `UPDATE room_invites SET uses = uses + 1 WHERE `+validInvite, tokenHash, now)); err != nil {
			return err
		}
		return tx.AddMember(ctx, roomID, sub, now)
	})
	return slug, err
}

// --- declarative rooms ---

// ApplyDeclared runs at boot in declarative mode: it creates the missing rooms
// (slugs and names already validated) and renames the others, then keeps the
// declared rooms group-managed only: local accounts lose their memberships,
// account invites lose the room and room invites are revoked.
func (s *Store) ApplyDeclared(ctx context.Context, rooms map[string]string, now int64) error {
	return s.WithTx(ctx, func(tx *Store) error {
		for slug, name := range rooms {
			r, err := tx.RenameRoom(ctx, slug, name)
			if errors.Is(err, ErrNotFound) {
				r, err = tx.CreateRoom(ctx, slug, name, now)
			}
			if err != nil {
				return err
			}
			_, err = tx.q.ExecContext(ctx, `DELETE FROM room_members WHERE room_id = ? AND user_sub LIKE 'local:%'`, r.ID)
			if err == nil {
				_, err = tx.q.ExecContext(ctx, `UPDATE invites SET room_id = NULL WHERE room_id = ?`, r.ID)
			}
			if err == nil {
				_, err = tx.q.ExecContext(ctx, `UPDATE room_invites SET revoked_at = ? WHERE room_id = ? AND revoked_at IS NULL`, now, r.ID)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// SyncMembers sets sub's role in each room of want (slug: role, "" for no
// membership) in one transaction and returns what changed: room id to the
// new role, "" for a removed membership. Unknown slugs are skipped.
func (s *Store) SyncMembers(ctx context.Context, sub string, want map[string]string, now int64) (map[int64]string, error) {
	var changed map[int64]string
	err := s.WithTx(ctx, func(tx *Store) error {
		changed = map[int64]string{} // reset: WithTx may rerun this on Postgres
		for slug, role := range want {
			r, err := tx.RoomBySlug(ctx, slug)
			if errors.Is(err, ErrNotFound) {
				continue
			} else if err != nil {
				return err
			}
			cur, err := tx.MemberRole(ctx, r.ID, sub)
			if errors.Is(err, ErrNotFound) {
				cur, err = "", nil
			}
			switch {
			case err != nil:
				return err
			case cur == role:
				continue
			case role == "":
				err = tx.RemoveMember(ctx, r.ID, sub, "")
			case cur == "":
				_, err = tx.q.ExecContext(ctx, `INSERT INTO room_members (room_id, user_sub, role, joined_at) VALUES (?, ?, ?, ?)`, r.ID, sub, role, now)
			default:
				err = tx.SetMemberRole(ctx, r.ID, sub, role)
			}
			if err != nil {
				return err
			}
			changed[r.ID] = role
		}
		return nil
	})
	return changed, err
}
