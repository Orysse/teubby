package ws

import (
	"context"
	"testing"
	"time"

	"teubby/internal/auth"
	"teubby/internal/config"
	"teubby/internal/store"
)

func policyEnv(t *testing.T, p config.Policy) *env {
	return newEnvCfg(t, func(c *config.Config) { c.AdminSubs = map[string]bool{"boss": true}; c.Policy = p })
}

func TestLocalAccountsOffWS(t *testing.T) {
	e := policyEnv(t, config.Policy{LocalAccountsOff: true, AccountInvitesOff: true})
	_, lc := e.localUser(t, "eve")
	if _, resp, _ := e.dial("/ws/client", lc, origin); status(resp) != 401 {
		t.Fatalf("local socket: %d", status(resp))
	}
	c := e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "boss"))
	readType(t, c, "state")
	for _, m := range []string{
		`{"v":1,"type":"invite.create","request_id":"a","days":7,"max_uses":null}`,
		`{"v":1,"type":"invite.list","request_id":"a"}`,
		`{"v":1,"type":"invite.revoke","request_id":"a","id":1}`,
		`{"v":1,"type":"account.list","request_id":"a"}`,
		`{"v":1,"type":"account.delete","request_id":"a","sub":"local:eve"}`,
	} {
		expectCode(t, c, m, "feature_disabled")
	}
}

func TestAccountAndRoomInvitesOffWS(t *testing.T) {
	e := policyEnv(t, config.Policy{AccountInvitesOff: true, RoomInvitesOff: true})
	c := e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "boss"))
	readType(t, c, "state")
	for _, m := range []string{
		`{"v":1,"type":"invite.create","request_id":"a","days":7,"max_uses":null}`,
		`{"v":1,"type":"invite.list","request_id":"a"}`,
		`{"v":1,"type":"invite.revoke","request_id":"a","id":1}`,
		`{"v":1,"type":"room_invite.create","request_id":"a","max_uses":null}`,
		`{"v":1,"type":"room_invite.list","request_id":"a"}`,
		`{"v":1,"type":"room_invite.revoke","request_id":"a","id":1}`,
	} {
		expectCode(t, c, m, "feature_disabled")
	}
	paced(t, c, `{"v":1,"type":"account.list","request_id":"a"}`)
	readType(t, c, "accounts")
	paced(t, c, `{"v":1,"type":"member.list","request_id":"a"}`)
	readType(t, c, "members")
}

var labPolicy = config.Policy{Declarative: true, Declared: []config.DeclaredRoom{
	{Slug: "kb01", Name: "Lab KB01", MemberGroups: []string{"lab-kb01"}, ManagerGroups: []string{"lab-kb01-leads"}},
}}

func TestDeclarativeBoot(t *testing.T) {
	e := policyEnv(t, labPolicy)
	ctx := context.Background()
	r, err := e.st.RoomBySlug(ctx, "kb01")
	if err != nil || r.Name != "Lab KB01" {
		t.Fatalf("declared room: %+v %v", r, err)
	}
	if rs, _ := e.st.ListRooms(ctx); len(rs) != 2 || rs[0].Slug != "default" {
		t.Fatalf("undeclared room touched: %+v", rs)
	}
	// A second boot restores the name and drops what groups do not manage.
	e.st.RenameRoom(ctx, "kb01", "Renamed")
	lsub, _ := e.localUser(t, "eve")
	e.st.AddMember(ctx, r.ID, lsub, 1)
	_, code, _, _ := auth.CreateRoomInvite(ctx, e.st, r.ID, "boss", time.Now(), 7, nil, "")
	if err := e.hub.applyDeclared(ctx); err != nil {
		t.Fatal(err)
	}
	if r, _ := e.st.RoomBySlug(ctx, "kb01"); r.Name != "Lab KB01" {
		t.Fatalf("name not restored: %q", r.Name)
	}
	if _, err := e.st.MemberRole(ctx, r.ID, lsub); err == nil {
		t.Fatal("local account kept in a declared room")
	}
	if _, err := e.st.JoinRoom(ctx, auth.HashToken(code), "x", time.Now().Unix()); err == nil {
		t.Fatal("room invite to a declared room still usable")
	}
	if _, err := e.st.MemberRole(ctx, 1, lsub); err != nil {
		t.Fatal("membership of an undeclared room removed")
	}
}

func TestDeclarativeLoginSync(t *testing.T) {
	e := policyEnv(t, labPolicy)
	ctx := context.Background()
	kb, _ := e.st.RoomBySlug(ctx, "kb01")
	alice := e.userCookie(t, "alice") // member of the undeclared default room
	lobby := e.mustDial(t, "/ws/client", alice)
	readRooms(t, lobby, func(rs []any) bool { return roomsString(rs) == "default:member" })

	if err := e.hub.SyncGroups(ctx, "alice", []string{"x", "lab-kb01"}); err != nil {
		t.Fatal(err)
	}
	readRooms(t, lobby, func(rs []any) bool { return roomsString(rs) == "default:member kb01:member" })
	c := e.mustDial(t, "/ws/client?room=kb01", alice)
	readType(t, c, "state")
	paced(t, c, `{"v":1,"type":"queue.add","request_id":"q","url":"https://youtu.be/dQw4w9WgXcQ"}`)
	for len(readType(t, c, "state")["my_queue"].([]any)) != 1 {
	}

	if err := e.hub.SyncGroups(ctx, "alice", []string{"lab-kb01", "lab-kb01-leads"}); err != nil {
		t.Fatal(err)
	}
	for readType(t, c, "state")["me"].(map[string]any)["role"] != store.RoleManager {
	}
	if role, _ := e.st.MemberRole(ctx, kb.ID, "alice"); role != store.RoleManager {
		t.Fatalf("role %q", role)
	}

	if err := e.hub.SyncGroups(ctx, "alice", nil); err != nil {
		t.Fatal(err)
	}
	if s := closeStatus(c, 3*time.Second); s != StatusRemoved {
		t.Fatalf("close %v", s)
	}
	readRooms(t, lobby, func(rs []any) bool { return roomsString(rs) == "default:member" })
	deadline := time.Now().Add(3 * time.Second)
	for q, _ := e.st.QueueOf(ctx, kb.ID, "alice"); len(q) != 0; q, _ = e.st.QueueOf(ctx, kb.ID, "alice") {
		if time.Now().After(deadline) {
			t.Fatalf("queue kept after removal: %v", q)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := e.st.MemberRole(ctx, 1, "alice"); err != nil {
		t.Fatal("undeclared membership removed by the sync")
	}
}

func TestDeclarativeDisabledCommands(t *testing.T) {
	e := policyEnv(t, labPolicy)
	ctx := context.Background()
	boss := e.userCookie(t, "boss")
	e.userCookie(t, "bob")
	e.hub.SyncGroups(ctx, "bob", []string{"lab-kb01"})
	c := e.mustDial(t, "/ws/client?room=kb01", boss)
	readType(t, c, "state")
	for _, m := range []string{
		`{"v":1,"type":"room.create","request_id":"r","slug":"cc","name":"C"}`,
		`{"v":1,"type":"room.rename","request_id":"r","slug":"kb01","name":"X"}`,
		`{"v":1,"type":"room.delete","request_id":"r","slug":"kb01"}`,
		`{"v":1,"type":"room.set_role","request_id":"r","slug":"kb01","sub":"bob","role":"manager"}`,
		`{"v":1,"type":"member.remove","request_id":"r","sub":"bob"}`,
		`{"v":1,"type":"room_invite.create","request_id":"r","max_uses":null}`,
		`{"v":1,"type":"room_invite.list","request_id":"r"}`,
		`{"v":1,"type":"invite.create","request_id":"r","days":7,"max_uses":null,"room":"kb01"}`,
	} {
		expectCode(t, c, m, "feature_disabled")
	}
	paced(t, c, `{"v":1,"type":"room.members","request_id":"r","slug":"kb01"}`)
	if m := readType(t, c, "members"); len(m["members"].([]any)) != 1 {
		t.Fatalf("members %v", m)
	}
	// Undeclared rooms keep their invites and admin commands.
	d := e.mustDial(t, "/ws/client?room=default", boss)
	readType(t, d, "state")
	paced(t, d, `{"v":1,"type":"room_invite.create","request_id":"r","max_uses":null}`)
	readType(t, d, "room_invite_created")
	paced(t, d, `{"v":1,"type":"room.rename","request_id":"r","slug":"default","name":"Old"}`)
	readRooms(t, d, func(rs []any) bool { return roomsString(rs) == "default:member kb01:admin" })
}
