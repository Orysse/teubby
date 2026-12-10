package ws

import (
	"context"
	"log/slog"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"teubby/internal/auth"
	"teubby/internal/room"
	"teubby/internal/store"
)

// inviteArgs checks invite.create and room_invite.create: days 1 to 90 (default
// 7), max_uses null or 1 to 1000, note up to 60 characters without control characters.
func inviteArgs(d, maxUses *int, note string) (int, string, bool) {
	days := 7
	if d != nil {
		days = *d
	}
	note = strings.TrimSpace(note)
	ok := days >= 1 && days <= 90 && (maxUses == nil || (*maxUses >= 1 && *maxUses <= 1000)) &&
		utf8.RuneCountInString(note) <= 60 && strings.IndexFunc(note, unicode.IsControl) < 0
	return days, note, ok
}

// createInvite runs invite.create (the caller checked admin rights).
func (h *Hub) createInvite(ctx context.Context, c *conn, m *InviteCreate) {
	days, note, ok := inviteArgs(m.Days, m.MaxUses, m.Note)
	if !ok {
		h.sendError(c, m.RequestID, ErrBadMessage)
		return
	}
	var roomID int64
	if m.Room != "" {
		r, err := h.Store.RoomBySlug(ctx, m.Room)
		if err != nil {
			h.sendError(c, m.RequestID, err)
			return
		}
		roomID = r.ID
	}
	id, tok, exp, err := auth.CreateInvite(ctx, h.Store, c.user.Sub, h.Now(), days, m.MaxUses, note, roomID)
	if err != nil {
		slog.Error("ws: create invite", "err", err)
		h.sendError(c, m.RequestID, err)
		return
	}
	slog.Info("invite created", "id", id, "by", c.user.Sub, "days", days, "room", roomID)
	c.enqueue(InviteCreated{hdr("invite_created"), m.RequestID, id, h.Cfg.PublicOrigin + "/join#code=" + url.QueryEscape(tok), exp, m.MaxUses})
}

// handleAdmin runs invite.list/revoke and account.list/delete (the caller checked admin rights).
func (h *Hub) handleAdmin(ctx context.Context, c *conn, m *AdminCmd) {
	var err error
	switch m.Type {
	case "invite.revoke":
		if err = h.Store.RevokeInvite(ctx, m.ID, h.Now().Unix()); err == nil {
			slog.Info("invite revoked", "id", m.ID, "by", c.user.Sub)
			h.sendInvites(ctx, c, m.RequestID)
		}
	case "invite.list":
		h.sendInvites(ctx, c, m.RequestID)
	case "account.delete":
		if err = h.deleteAccount(ctx, m.Sub); err == nil {
			slog.Info("local account deleted", "sub", m.Sub, "by", c.user.Sub)
			h.sendAccounts(ctx, c, m.RequestID)
		}
	default:
		h.sendAccounts(ctx, c, m.RequestID)
	}
	if err != nil {
		h.sendError(c, m.RequestID, err)
	}
}

func (h *Hub) sendInvites(ctx context.Context, c *conn, reqID string) {
	is, err := h.Store.ListInvites(ctx)
	if err != nil {
		h.sendError(c, reqID, err)
		return
	}
	c.enqueue(invitesMsg("invites", reqID, is))
}

func invitesMsg(typ, reqID string, is []store.Invite) InvitesMsg {
	msg := InvitesMsg{hdr(typ), reqID, make([]InviteView, 0, len(is))}
	for _, i := range is {
		msg.Invites = append(msg.Invites, InviteView{i.ID, i.CreatedByName, i.CreatedAt, i.ExpiresAt, i.MaxUses, i.Uses, i.RevokedAt != 0, i.Note})
	}
	return msg
}

func (h *Hub) sendAccounts(ctx context.Context, c *conn, reqID string) {
	as, err := h.Store.ListLocalAccounts(ctx)
	if err != nil {
		h.sendError(c, reqID, err)
		return
	}
	msg := AccountsMsg{hdr("accounts"), reqID, make([]AccountView, 0, len(as))}
	for _, a := range as {
		msg.Accounts = append(msg.Accounts, AccountView{a.Sub, a.Username, a.DisplayName, a.CreatedAt, a.InviteNote})
	}
	c.enqueue(msg)
}

// deleteAccount removes a local account and everything it owns. The users row
// goes first (its cascade deletes the account, sessions, queue, rotation slot,
// folders and Spotify link), so nothing the user still sends can be stored;
// then every room drops it from memory as on a leave, and its sockets close 4003.
func (h *Hub) deleteAccount(ctx context.Context, sub string) error {
	if !auth.IsLocalSub(sub) {
		return ErrBadMessage
	}
	h.mu.Lock()
	if j := h.imports[sub]; j != nil {
		j.cancel()
	}
	h.mu.Unlock()
	if err := h.Store.DeleteLocalUser(ctx, sub); err != nil {
		return err
	}
	if h.SPLink != nil {
		if err := h.SPLink.Disconnect(ctx, sub); err != nil { // drops the cached access token
			slog.Warn("ws: spotify disconnect of deleted account", "sub", sub, "err", err)
		}
	}
	h.mu.Lock()
	rts := make([]*roomRT, 0, len(h.rooms))
	for _, rt := range h.rooms {
		rts = append(rts, rt)
	}
	h.mu.Unlock()
	for _, rt := range rts {
		rt.room.Post(room.Leave{Sub: sub}) // Post: never dropped by a busy room
	}
	for _, cn := range h.conns() {
		if cn.kind == auth.KindUser && cn.user.Sub == sub {
			cn.revoke("account deleted")
		}
	}
	return nil
}
