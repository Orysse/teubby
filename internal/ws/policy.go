package ws

import (
	"context"
	"log/slog"

	"teubby/internal/config"
	"teubby/internal/store"
)

// featureOff reports whether TEUBBY_CONFIG_FILE turns this command off.
// roomID is the socket's room (0: lobby). Declared rooms are managed by groups.
func (h *Hub) featureOff(msg any, roomID int64) bool {
	p := h.Cfg.Policy
	inDeclared := func() bool { return p.IsDeclared(h.roomSlug(roomID)) }
	switch m := msg.(type) {
	case *InviteCreate:
		return !p.AccountInvites() || p.IsDeclared(m.Room)
	case *RoomCmd:
		return (m.Type == "room.create" && p.Declarative) || (m.Type != "room.members" && p.IsDeclared(m.Slug))
	case *RoomInviteCreate:
		return p.RoomInvitesOff || inDeclared()
	case *AdminCmd:
		switch m.Type {
		case "invite.list", "invite.revoke":
			return !p.AccountInvites()
		case "account.list", "account.delete":
			return p.LocalAccountsOff
		case "room_invite.list", "room_invite.revoke":
			return p.RoomInvitesOff || inDeclared()
		case "member.remove":
			return inDeclared()
		}
	}
	return false
}

func (h *Hub) roomSlug(id int64) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if rt := h.rooms[id]; rt != nil {
		return rt.slug
	}
	return ""
}

// applyDeclared creates and renames the declared rooms at boot. Undeclared
// rooms are left alone: only global admins and their current members reach them.
func (h *Hub) applyDeclared(ctx context.Context) error {
	want := map[string]string{}
	for _, d := range h.Cfg.Policy.Declared {
		want[d.Slug] = d.Name
	}
	if err := h.Store.ApplyDeclared(ctx, want, h.Now().Unix()); err != nil {
		return err
	}
	rs, err := h.Store.ListRooms(ctx)
	for _, r := range rs {
		if want[r.Slug] == "" {
			slog.Warn("room not declared: kept as is, no group sync", "room", r.ID, "slug", r.Slug)
		}
	}
	return err
}

// SyncGroups is the OIDC login hook in declarative mode: sub's role in each
// declared room follows its groups (manager_groups, else member_groups, else
// none). A removal goes through the member.remove path (queue and rotation
// slot dropped, room sockets closed 4004).
// shortcut: groups are only read at login, so a group change takes effect at the next login; add a periodic userinfo refresh if that is too slow.
func (h *Hub) SyncGroups(ctx context.Context, sub string, groups []string) error {
	want := map[string]string{}
	for _, d := range h.Cfg.Policy.Declared {
		switch {
		case config.InAnyGroup(groups, d.ManagerGroups):
			want[d.Slug] = store.RoleManager
		case config.InAnyGroup(groups, d.MemberGroups):
			want[d.Slug] = store.RoleMember
		default:
			want[d.Slug] = ""
		}
	}
	changed, err := h.Store.SyncMembers(ctx, sub, want, h.Now().Unix())
	if err != nil {
		return err
	}
	for id, role := range changed {
		if role == "" {
			h.evict(ctx, id, sub)
			continue
		}
		h.setConnRole(id, sub, role)
	}
	if len(changed) > 0 {
		slog.Info("room memberships synced from groups", "sub", sub, "changes", len(changed))
		h.SendRooms(ctx, sub)
	}
	return nil
}
