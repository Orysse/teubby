package ws

import (
	"context"
	"errors"
	"log/slog"
	"net/url"

	"teubby/internal/auth"
	"teubby/internal/room"
	"teubby/internal/store"
)

// roleAdmin is a global admin's role in any room, whether or not a member.
const roleAdmin = "admin"

// roomRT is a running room. slug and name are guarded by h.mu.
type roomRT struct {
	id         int64
	slug, name string
	karaoke    bool // kiosk shows the lyrics; memory only, guarded by Hub.mu
	room       *room.Room
	cancel     context.CancelFunc
	done       chan struct{}
}

// roomOut is room.Hub for one room: its output only reaches its own sockets.
type roomOut struct {
	h  *Hub
	id int64
}

func (o roomOut) Publish(s room.Snapshot)       { o.h.Publish(o.id, s) }
func (o roomOut) SendPlayer(p room.PlayerOrder) { o.h.sendPlayer(o.id, p) }
func (o roomOut) Notify(sub string, n room.Notice) {
	o.h.notify(n, func(c *conn) bool { return c.roomID == o.id && c.user.Sub == sub })
}

// NotifyAdmins reaches the room's managers and the global admins connected to it.
func (o roomOut) NotifyAdmins(n room.Notice) {
	o.h.notify(n, func(c *conn) bool {
		return c.roomID == o.id && (c.role == store.RoleManager || auth.IsAdmin(o.h.Cfg, c.user))
	})
}

// NotifyRoom reaches everyone connected to the room.
func (o roomOut) NotifyRoom(n room.Notice) {
	o.h.notify(n, func(c *conn) bool { return c.roomID == o.id })
}

// StartRooms starts one goroutine per room of the database; ctx is also the
// parent of the rooms created later.
func (h *Hub) StartRooms(ctx context.Context) error {
	h.mu.Lock()
	h.bg = ctx
	h.mu.Unlock()
	if h.Cfg.Policy.Declarative {
		if err := h.applyDeclared(ctx); err != nil {
			return err
		}
	}
	rs, err := h.Store.ListRooms(ctx)
	if err != nil {
		return err
	}
	for _, r := range rs {
		if err := h.startRoom(r); err != nil {
			return err
		}
	}
	return nil
}

// StopRooms stops every room goroutine and waits for them.
func (h *Hub) StopRooms() {
	h.mu.Lock()
	rts := make([]*roomRT, 0, len(h.rooms))
	for _, rt := range h.rooms {
		rts = append(rts, rt)
	}
	h.mu.Unlock()
	for _, rt := range rts {
		rt.cancel()
		<-rt.done
	}
}

func (h *Hub) startRoom(r store.Room) error {
	rm, err := room.New(context.Background(), h.Cfg, h.Store, roomOut{h, r.ID}, h.Clock, r.ID)
	if err != nil {
		return err
	}
	h.mu.Lock()
	ctx, cancel := context.WithCancel(h.bg)
	rt := &roomRT{id: r.ID, slug: r.Slug, name: r.Name, room: rm, cancel: cancel, done: make(chan struct{})}
	h.rooms[r.ID] = rt
	h.mu.Unlock()
	go func() { rm.Run(ctx); close(rt.done) }()
	return nil
}

// allRooms returns every running room.
func (h *Hub) allRooms() []*room.Room {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]*room.Room, 0, len(h.rooms))
	for _, rt := range h.rooms {
		out = append(out, rt.room)
	}
	return out
}

func (h *Hub) roomOf(id int64) *room.Room {
	h.mu.Lock()
	defer h.mu.Unlock()
	if rt := h.rooms[id]; rt != nil {
		return rt.room
	}
	return nil
}

// access returns u's role in the room: "admin" for a global admin, else
// "manager" or "member", or "" without access.
func (h *Hub) access(ctx context.Context, u store.User, roomID int64) (string, error) {
	if auth.IsAdmin(h.Cfg, u) {
		return roleAdmin, nil
	}
	role, err := h.Store.MemberRole(ctx, roomID, u.Sub)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return role, err
}

// roomAccess resolves a slug for u, ErrNotFound for an unknown room and for a
// room u may not open alike (one query for non-admins). role is the
// membership role, "" for a global admin who is not a member.
func (h *Hub) roomAccess(ctx context.Context, u store.User, slug string) (int64, string, error) {
	if !auth.IsAdmin(h.Cfg, u) {
		r, role, err := h.Store.MemberRoleBySlug(ctx, slug, u.Sub)
		return r.ID, role, err
	}
	r, err := h.Store.RoomBySlug(ctx, slug)
	if err != nil {
		return 0, "", err
	}
	role, err := h.Store.MemberRole(ctx, r.ID, u.Sub)
	if errors.Is(err, store.ErrNotFound) {
		err = nil
	}
	return r.ID, role, err
}

// Playing returns the source and source id of the current track of a room.
func (h *Hub) Playing(roomID int64) (source, id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if n := h.snaps[roomID].Now; n != nil {
		return n.Track.Source, n.Track.SourceID
	}
	return "", ""
}

// Health aggregates the rooms (healthz is public: no room names): paused,
// stalled and failures if any room has them, online only if every room's
// player is connected.
func (h *Hub) Health() (paused, online, stalled bool, failures int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	online = len(h.snaps) > 0
	for _, s := range h.snaps {
		paused, online, stalled = paused || s.Paused, online && s.PlayerOnline, stalled || s.PlayerStalled
		failures = max(failures, s.Failures)
	}
	return
}

// --- rooms message ---

func (h *Hub) roomsMsg(ctx context.Context, u store.User) (RoomsMsg, error) {
	rs, err := h.Store.UserRooms(ctx, u.Sub, auth.IsAdmin(h.Cfg, u))
	return RoomsMsg{hdr("rooms"), rs}, err
}

// RoomsFor is GET /api/rooms: the rooms of the rooms message.
func (h *Hub) RoomsFor(ctx context.Context, sub string) ([]store.UserRoom, error) {
	u, err := h.Store.User(ctx, sub)
	if err != nil {
		return nil, err
	}
	m, err := h.roomsMsg(ctx, u)
	return m.Rooms, err
}

func (h *Hub) sendRoomsTo(ctx context.Context, c *conn) {
	m, err := h.roomsMsg(ctx, c.user)
	if err != nil {
		slog.Error("ws: rooms", "sub", c.user.Sub, "err", err)
		return
	}
	c.enqueue(m)
}

// SendRooms sends the rooms message to every connection of sub (only "" : every user).
func (h *Hub) SendRooms(ctx context.Context, only string) {
	seen := map[string]RoomsMsg{}
	for _, c := range h.conns() {
		if c.kind != auth.KindUser || (only != "" && c.user.Sub != only) {
			continue
		}
		m, ok := seen[c.user.Sub]
		if !ok {
			var err error
			if m, err = h.roomsMsg(ctx, c.user); err != nil {
				slog.Error("ws: rooms", "sub", c.user.Sub, "err", err)
				continue
			}
			seen[c.user.Sub] = m
		}
		c.enqueue(m)
	}
}

// setConnRole updates the displayed role of sub's sockets on a room and resends its state.
func (h *Hub) setConnRole(roomID int64, sub, role string) {
	h.mu.Lock()
	for cn := range h.clients {
		if cn.roomID == roomID && cn.user.Sub == sub {
			cn.role = role
		}
	}
	h.mu.Unlock()
	h.republish(roomID)
}

// republish resends a room's last state, e.g. after a role or name change.
func (h *Hub) republish(roomID int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s, ok := h.snaps[roomID]; ok {
		h.fanOut(roomID, s)
	}
}

// --- global admin: room.* ---

func (h *Hub) handleRoomCmd(ctx context.Context, c *conn, m *RoomCmd) {
	fail := func(err error) { h.sendError(c, m.RequestID, err) }
	switch m.Type {
	case "room.create":
		r, err := h.Store.CreateRoom(ctx, m.Slug, m.Name, h.Now().Unix())
		if err == nil {
			err = h.startRoom(r)
		}
		if err != nil {
			fail(err)
			return
		}
		slog.Info("room created", "room", r.ID, "slug", r.Slug, "by", c.user.Sub)
		h.SendRooms(ctx, "")
	case "room.rename":
		r, err := h.Store.RenameRoom(ctx, m.Slug, m.Name)
		if err != nil {
			fail(err)
			return
		}
		h.mu.Lock()
		if rt := h.rooms[r.ID]; rt != nil {
			rt.name = r.Name
		}
		h.mu.Unlock()
		h.republish(r.ID)
		h.SendRooms(ctx, "")
	case "room.delete":
		if err := h.deleteRoom(ctx, m.Slug); err != nil {
			fail(err)
			return
		}
		slog.Info("room deleted", "slug", m.Slug, "by", c.user.Sub)
	case "room.set_role":
		if m.Role != store.RoleMember && m.Role != store.RoleManager {
			fail(ErrBadMessage)
			return
		}
		r, err := h.Store.RoomBySlug(ctx, m.Slug)
		if err == nil {
			err = h.Store.SetMemberRole(ctx, r.ID, m.Sub, m.Role) // the target must be a member
		}
		if err != nil {
			fail(err)
			return
		}
		slog.Info("room role set", "room", r.ID, "sub", m.Sub, "role", m.Role, "by", c.user.Sub)
		h.setConnRole(r.ID, m.Sub, m.Role)
		h.SendRooms(ctx, m.Sub)
		h.sendMembers(ctx, c, m.RequestID, r.ID)
	default: // room.members
		r, err := h.Store.RoomBySlug(ctx, m.Slug)
		if err != nil {
			fail(err)
			return
		}
		h.sendMembers(ctx, c, m.RequestID, r.ID)
	}
}

// deleteRoom deletes the room (never the last one) with everything in it, stops
// its goroutine and closes its sockets, player included, with 4003. The
// database goes first: a write the goroutine makes meanwhile fails on the
// missing room instead of leaving orphans.
func (h *Hub) deleteRoom(ctx context.Context, slug string) error {
	r, err := h.Store.DeleteRoom(ctx, slug)
	if err != nil {
		return err
	}
	h.mu.Lock()
	rt := h.rooms[r.ID]
	delete(h.rooms, r.ID)
	var victims []*conn
	for c := range h.clients {
		if c.roomID == r.ID {
			victims = append(victims, c)
		}
	}
	if p := h.players[r.ID]; p != nil {
		victims = append(victims, p)
		delete(h.players, r.ID)
	}
	h.mu.Unlock()
	if rt != nil {
		rt.cancel()
		<-rt.done
	}
	h.mu.Lock()
	delete(h.snaps, r.ID)
	h.mu.Unlock()
	for _, c := range victims {
		c.revoke("room deleted")
	}
	h.SendRooms(ctx, "")
	return nil
}

// --- managers: room_invite.*, member.* ---

func (h *Hub) createRoomInvite(ctx context.Context, c *conn, m *RoomInviteCreate) {
	days, note, ok := inviteArgs(m.Days, m.MaxUses, m.Note)
	if !ok {
		h.sendError(c, m.RequestID, ErrBadMessage)
		return
	}
	id, tok, exp, err := auth.CreateRoomInvite(ctx, h.Store, c.roomID, c.user.Sub, h.Now(), days, m.MaxUses, note)
	if err != nil {
		slog.Error("ws: create room invite", "err", err)
		h.sendError(c, m.RequestID, err)
		return
	}
	slog.Info("room invite created", "id", id, "room", c.roomID, "by", c.user.Sub, "days", days)
	c.enqueue(InviteCreated{hdr("room_invite_created"), m.RequestID, id, h.Cfg.PublicOrigin + "/join-room#code=" + url.QueryEscape(tok), exp, m.MaxUses})
}

// handleManage runs room_invite.list/revoke and member.list/remove on the
// socket's room; the caller checked that role is manager or admin.
func (h *Hub) handleManage(ctx context.Context, c *conn, m *AdminCmd, role string) {
	var err error
	switch m.Type {
	case "room_invite.revoke":
		if err = h.Store.RevokeRoomInvite(ctx, c.roomID, m.ID, h.Now().Unix()); err == nil {
			slog.Info("room invite revoked", "id", m.ID, "room", c.roomID, "by", c.user.Sub)
			h.sendRoomInvites(ctx, c, m.RequestID)
		}
	case "room_invite.list":
		h.sendRoomInvites(ctx, c, m.RequestID)
	case "member.remove":
		if err = h.removeMember(ctx, c.roomID, m.Sub, role); err == nil {
			slog.Info("member removed", "room", c.roomID, "sub", m.Sub, "by", c.user.Sub)
			h.sendMembers(ctx, c, m.RequestID, c.roomID)
		}
	default: // member.list
		h.sendMembers(ctx, c, m.RequestID, c.roomID)
	}
	if err != nil {
		h.sendError(c, m.RequestID, err)
	}
}

// removeMember: a manager removes members only; a global admin anyone.
func (h *Hub) removeMember(ctx context.Context, roomID int64, sub, byRole string) error {
	target, err := h.Store.MemberRole(ctx, roomID, sub)
	if err != nil {
		return err
	}
	if target == store.RoleManager && byRole != roleAdmin {
		return room.ErrForbidden
	}
	// The role must still match: a promotion in between makes this not_found.
	if err := h.Store.RemoveMember(ctx, roomID, sub, target); err != nil {
		return err
	}
	h.evict(ctx, roomID, sub)
	return nil
}

// leaveRoom is room.leave: the user drops their membership (none for a
// global admin who is not a member), queue and rotation slot in this room.
func (h *Hub) leaveRoom(ctx context.Context, c *conn) {
	if err := h.Store.RemoveMember(ctx, c.roomID, c.user.Sub, ""); err != nil && !errors.Is(err, store.ErrNotFound) {
		h.sendError(c, "", err)
		return
	}
	slog.Info("member left", "room", c.roomID, "sub", c.user.Sub)
	h.evict(ctx, c.roomID, c.user.Sub)
}

// evict runs after a membership was deleted: the room drops sub's queue and
// rotation slot (as on leave), sub's sockets on that room close with 4004 and
// their other sockets get the new room list.
func (h *Hub) evict(ctx context.Context, roomID int64, sub string) {
	if rm := h.roomOf(roomID); rm != nil {
		rm.Post(room.Leave{Sub: sub}) // after the delete: a racing add is refused by the room
	}
	for _, c := range h.conns() {
		if c.kind == auth.KindUser && c.roomID == roomID && c.user.Sub == sub {
			c.shut(StatusRemoved, "removed")
		}
	}
	h.SendRooms(ctx, sub)
}

func (h *Hub) sendMembers(ctx context.Context, c *conn, reqID string, roomID int64) {
	ms, err := h.Store.ListMembers(ctx, roomID)
	if err != nil {
		h.sendError(c, reqID, err)
		return
	}
	msg := MembersMsg{hdr("members"), reqID, make([]MemberView, 0, len(ms))}
	for _, m := range ms {
		msg.Members = append(msg.Members, MemberView{m.Sub, m.Name, m.Role, m.JoinedAt})
	}
	c.enqueue(msg)
}

func (h *Hub) sendRoomInvites(ctx context.Context, c *conn, reqID string) {
	is, err := h.Store.ListRoomInvites(ctx, c.roomID)
	if err != nil {
		h.sendError(c, reqID, err)
		return
	}
	c.enqueue(invitesMsg("room_invites", reqID, is))
}
