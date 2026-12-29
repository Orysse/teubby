package ws

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"teubby/internal/auth"
	"teubby/internal/config"
	"teubby/internal/store"
)

// roomsEnv: boss is a global admin; room 1 "default" and room "bb" exist.
func roomsEnv(t *testing.T) (*env, int64) {
	t.Helper()
	e := newEnvCfg(t, func(c *config.Config) { c.AdminSubs = map[string]bool{"boss": true} })
	c := e.mustDial(t, "/ws/client", e.userCookie(t, "boss"))
	paced(t, c, `{"v":1,"type":"room.create","request_id":"c","slug":"bb","name":"Bureau"}`)
	readRooms(t, c, func(rs []any) bool { return len(rs) == 2 })
	r, err := e.st.RoomBySlug(context.Background(), "bb")
	if err != nil {
		t.Fatal(err)
	}
	c.CloseNow()
	return e, r.ID
}

// member returns a cookie for sub, a member of exactly the given rooms.
func (e *env) member(t *testing.T, sub string, rooms ...int64) *http.Cookie {
	t.Helper()
	c := e.userCookie(t, sub) // joins room 1
	ctx := context.Background()
	if err := e.st.RemoveMember(ctx, 1, sub, ""); err != nil {
		t.Fatal(err)
	}
	for _, r := range rooms {
		if err := e.st.AddMember(ctx, r, sub, 1); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

func readRooms(t *testing.T, c *websocket.Conn, ok func([]any) bool) []any {
	t.Helper()
	for {
		if rs := readType(t, c, "rooms")["rooms"].([]any); ok(rs) {
			return rs
		}
	}
}

func roomsString(rs []any) string {
	var b strings.Builder
	for _, r := range rs {
		m := r.(map[string]any)
		b.WriteString(m["slug"].(string) + ":" + m["role"].(string) + " ")
	}
	return strings.TrimSpace(b.String())
}

func expectCode(t *testing.T, c *websocket.Conn, msg, code string) {
	t.Helper()
	paced(t, c, msg)
	if m := readType(t, c, "error"); m["code"] != code {
		t.Fatalf("%s: %v, want %s", msg, m, code)
	}
}

func TestRoomSocket404(t *testing.T) {
	e, _ := roomsEnv(t)
	alice := e.member(t, "alice", 1)
	var bodies []string
	for _, slug := range []string{"bb", "nope", "Default", "a%20b"} { // not a member, unknown, invalid
		_, resp, err := e.dial("/ws/client?room="+slug, alice, origin)
		if err == nil || status(resp) != 404 {
			t.Fatalf("%s: %v %d", slug, err, status(resp))
		}
		b, _ := io.ReadAll(resp.Body)
		bodies = append(bodies, string(b))
	}
	if bodies[0] != bodies[1] {
		t.Fatalf("non-member and unknown differ: %q %q", bodies[0], bodies[1])
	}
	// Origin is checked before the room: no room probing cross-site.
	if _, resp, _ := e.dial("/ws/client?room=bb", alice, "https://evil.example"); status(resp) != 403 {
		t.Fatalf("origin: %d", status(resp))
	}
	c := e.mustDial(t, "/ws/client?room=default", alice)
	if st := readType(t, c, "state"); st["room"].(map[string]any)["slug"] != "default" || st["room"].(map[string]any)["name"] != "Salle" ||
		st["me"].(map[string]any)["role"] != "member" || st["me"].(map[string]any)["can_manage"] != false {
		t.Fatalf("state %v", st)
	}
	// A global admin opens any room without being a member, and does not show up in it.
	b := e.mustDial(t, "/ws/client?room=bb", e.userCookie(t, "boss"))
	if st := readType(t, b, "state"); st["me"].(map[string]any)["role"] != "admin" || st["me"].(map[string]any)["can_manage"] != true {
		t.Fatalf("admin state %v", st)
	}
	paced(t, b, `{"v":1,"type":"member.list","request_id":"m"}`)
	if ms := readType(t, b, "members")["members"].([]any); len(ms) != 0 {
		t.Fatalf("admin listed as member: %v", ms)
	}
}

func TestLobbySocket(t *testing.T) {
	e, _ := roomsEnv(t)
	c := e.mustDial(t, "/ws/client", e.member(t, "alice", 1))
	if rs := readType(t, c, "rooms")["rooms"].([]any); roomsString(rs) != "default:member" {
		t.Fatalf("rooms %v", rs)
	}
	readType(t, c, "folders")
	readType(t, c, "spotify")
	for _, m := range []string{
		`{"v":1,"type":"queue.add","request_id":"r","url":"https://youtu.be/dQw4w9WgXcQ"}`,
		`{"v":1,"type":"queue.remove","request_id":"r","item_id":1}`,
		`{"v":1,"type":"vote.skip","request_id":"r","play_id":"x"}`,
		`{"v":1,"type":"skip","request_id":"r","play_id":"x"}`,
		`{"v":1,"type":"leave","request_id":"r"}`,
		`{"v":1,"type":"admin.pause","request_id":"r"}`,
		`{"v":1,"type":"admin.clear_queue","request_id":"r","user_sub":"x"}`,
		`{"v":1,"type":"folder.to_queue","request_id":"r","folder_id":1}`,
		`{"v":1,"type":"room.leave","request_id":"r"}`,
		`{"v":1,"type":"member.list","request_id":"r"}`,
		`{"v":1,"type":"room_invite.create","request_id":"r","max_uses":null}`,
	} {
		paced(t, c, m)
		if r := readType(t, c, "error"); r["code"] != "bad_request" || r["request_id"] != "r" {
			t.Fatalf("%s: %v", m, r)
		}
	}
	// global commands work from the lobby
	paced(t, c, `{"v":1,"type":"search","request_id":"s","source":"yt","query":"x"}`)
	readType(t, c, "search_results")
	paced(t, c, `{"v":1,"type":"folder.create","request_id":"f","name":"F"}`)
	readType(t, c, "folders")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	for { // no state ever reaches a lobby socket
		_, b, err := c.Read(ctx)
		if err != nil {
			break
		}
		if strings.Contains(string(b), `"type":"state"`) {
			t.Fatal("state on a lobby socket")
		}
	}
}

func TestManagerPermissions(t *testing.T) {
	e, bb := roomsEnv(t)
	ctx := context.Background()
	mgr := e.member(t, "mgr", 1, bb) // manager of default, member of bb
	if err := e.st.SetMemberRole(ctx, 1, "mgr", store.RoleManager); err != nil {
		t.Fatal(err)
	}
	mem := e.member(t, "mem", 1)
	e.member(t, "mem2", 1)
	e.member(t, "mgr2", 1)
	e.st.SetMemberRole(ctx, 1, "mgr2", store.RoleManager)
	boss := e.userCookie(t, "boss")

	cmds := []string{
		`{"v":1,"type":"admin.pause","request_id":"r"}`,
		`{"v":1,"type":"admin.resume","request_id":"r"}`,
		`{"v":1,"type":"admin.clear_queue","request_id":"r","user_sub":"mem2"}`,
		`{"v":1,"type":"room_invite.create","request_id":"r","max_uses":null}`,
		`{"v":1,"type":"room_invite.list","request_id":"r"}`,
		`{"v":1,"type":"member.list","request_id":"r"}`,
	}
	replies := map[string]string{"room_invite.create": "room_invite_created", "room_invite.list": "room_invites", "member.list": "members"}
	run := func(c *websocket.Conn, want string) {
		t.Helper()
		for _, m := range cmds {
			paced(t, c, m)
			typ := m[strings.Index(m, `"type":"`)+8:]
			typ = typ[:strings.Index(typ, `"`)]
			if want == "ok" {
				if r := replies[typ]; r != "" {
					readType(t, c, r)
				} else {
					readType(t, c, "state")
				}
				continue
			}
			if r := readType(t, c, "error"); r["code"] != want {
				t.Fatalf("%s: %v, want %s", m, r, want)
			}
		}
	}
	// member: forbidden on every manager command, and on the global admin ones
	cm := e.mustDial(t, "/ws/client?room=default", mem)
	readType(t, cm, "state")
	run(cm, "forbidden")
	for _, m := range []string{
		`{"v":1,"type":"member.remove","request_id":"r","sub":"mem2"}`,
		`{"v":1,"type":"room_invite.revoke","request_id":"r","id":1}`,
		`{"v":1,"type":"room.create","request_id":"r","slug":"zz","name":"Z"}`,
		`{"v":1,"type":"room.set_role","request_id":"r","slug":"default","sub":"mem","role":"manager"}`,
		`{"v":1,"type":"room.members","request_id":"r","slug":"default"}`,
		`{"v":1,"type":"room.delete","request_id":"r","slug":"bb"}`,
		`{"v":1,"type":"invite.create","request_id":"r","max_uses":null}`,
	} {
		expectCode(t, cm, m, "forbidden")
	}
	// manager of default: allowed there
	cg := e.mustDial(t, "/ws/client?room=default", mgr)
	if st := readType(t, cg, "state"); st["me"].(map[string]any)["role"] != "manager" || st["me"].(map[string]any)["can_manage"] != true {
		t.Fatalf("manager state %v", st)
	}
	run(cg, "ok")
	inv := readType(t, func() *websocket.Conn {
		paced(t, cg, `{"v":1,"type":"room_invite.create","request_id":"i","days":3,"max_uses":2,"note":"n"}`)
		return cg
	}(), "room_invite_created")
	if !strings.HasPrefix(inv["url"].(string), origin+"/join-room#code=") || inv["max_uses"] != float64(2) || inv["request_id"] != "i" {
		t.Fatalf("invite %v", inv)
	}
	invID := int64(inv["id"].(float64))
	expectCode(t, cg, `{"v":1,"type":"room_invite.create","request_id":"r","days":91,"max_uses":null}`, "bad_request")
	// a manager cannot remove (or act as admin on) another manager
	expectCode(t, cg, `{"v":1,"type":"member.remove","request_id":"r","sub":"mgr2"}`, "forbidden")
	expectCode(t, cg, `{"v":1,"type":"member.remove","request_id":"r","sub":"nobody"}`, "not_found")
	expectCode(t, cg, `{"v":1,"type":"room.set_role","request_id":"r","slug":"default","sub":"mem","role":"manager"}`, "forbidden")
	// manager of default acting in bb (where they are only a member): forbidden
	cb := e.mustDial(t, "/ws/client?room=bb", mgr)
	readType(t, cb, "state")
	run(cb, "forbidden")
	// ... and once also manager of bb, default's invite id is not reachable from bb
	e.st.SetMemberRole(ctx, bb, "mgr", store.RoleManager)
	expectCode(t, cb, `{"v":1,"type":"room_invite.revoke","request_id":"r","id":`+itoa(invID)+`}`, "not_found")
	expectCode(t, cb, `{"v":1,"type":"member.remove","request_id":"r","sub":"mem"}`, "not_found") // mem is in default only
	// a room the manager is not in at all: 404 before the upgrade
	e.st.CreateRoom(ctx, "cc", "C", 1)
	if _, resp, _ := e.dial("/ws/client?room=cc", mgr, origin); status(resp) != 404 {
		t.Fatalf("cc: %d", status(resp))
	}
	// global admin: allowed everywhere, removes managers
	ca := e.mustDial(t, "/ws/client?room=default", boss)
	readType(t, ca, "state")
	run(ca, "ok")
	paced(t, ca, `{"v":1,"type":"member.remove","request_id":"r","sub":"mgr2"}`)
	if ms := readType(t, ca, "members")["members"].([]any); len(ms) != 4 { // boss, mem, mem2, mgr
		t.Fatalf("members after removal %v", ms)
	}
	// the manager revokes their own room's invite
	paced(t, cg, `{"v":1,"type":"room_invite.revoke","request_id":"v","id":`+itoa(invID)+`}`)
	for _, i := range readType(t, cg, "room_invites")["invites"].([]any) {
		if i := i.(map[string]any); int64(i["id"].(float64)) == invID && i["revoked"] != true {
			t.Fatalf("not revoked: %v", i)
		}
	}
	// skip: a manager skips someone else's track, a member cannot
	_, pc := e.playerCookie(t)
	p := e.mustDial(t, "/ws/player", pc)
	send(t, p, `{"v":1,"type":"hello","status":"idle"}`)
	paced(t, cm, `{"v":1,"type":"queue.add","request_id":"q","url":"https://youtu.be/dQw4w9WgXcQ"}`)
	play := readType(t, p, "play")["play_id"].(string)
	paced(t, cm, `{"v":1,"type":"queue.add","request_id":"q","url":"https://youtu.be/aaaaaaaaaaa"}`)
	time.Sleep(100 * time.Millisecond)
	cm2 := e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "mem2"))
	readType(t, cm2, "state")
	expectCode(t, cm2, `{"v":1,"type":"skip","request_id":"r","play_id":"`+play+`"}`, "forbidden")
	paced(t, cg, `{"v":1,"type":"skip","request_id":"r","play_id":"`+play+`"}`)
	if m := readType(t, p, "stop"); m["play_id"] != play {
		t.Fatalf("stop %v", m)
	}
}

func TestMemberRemoveAndLeave(t *testing.T) {
	e, bb := roomsEnv(t)
	ctx := context.Background()
	mgr := e.member(t, "mgr", 1)
	e.st.SetMemberRole(ctx, 1, "mgr", store.RoleManager)
	alice := e.member(t, "alice", 1, bb)
	ca := e.mustDial(t, "/ws/client?room=default", alice)
	cb := e.mustDial(t, "/ws/client?room=bb", alice)
	lobby := e.mustDial(t, "/ws/client", alice)
	readRooms(t, lobby, func(rs []any) bool { return roomsString(rs) == "default:member bb:member" })
	readType(t, ca, "state")
	paced(t, ca, `{"v":1,"type":"queue.add","request_id":"q","url":"https://youtu.be/dQw4w9WgXcQ"}`)
	paced(t, cb, `{"v":1,"type":"queue.add","request_id":"q","url":"https://youtu.be/aaaaaaaaaaa"}`)
	for len(readType(t, ca, "state")["my_queue"].([]any)) != 1 {
	}
	cg := e.mustDial(t, "/ws/client?room=default", mgr)
	readType(t, cg, "state")
	paced(t, cg, `{"v":1,"type":"member.remove","request_id":"x","sub":"alice"}`)
	if m := readType(t, cg, "members"); m["request_id"] != "x" || len(m["members"].([]any)) != 2 { // boss and mgr
		t.Fatalf("%v", m)
	}
	if s := closeStatus(ca, 3*time.Second); s != StatusRemoved {
		t.Fatalf("close %v", s)
	}
	readRooms(t, lobby, func(rs []any) bool { return roomsString(rs) == "bb:member" })
	deadline := time.Now().Add(3 * time.Second)
	for q, _ := e.st.QueueOf(ctx, 1, "alice"); len(q) != 0; q, _ = e.st.QueueOf(ctx, 1, "alice") {
		if time.Now().After(deadline) {
			t.Fatalf("queue kept after removal: %v", q)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if q, _ := e.st.QueueOf(ctx, bb, "alice"); len(q) != 1 {
		t.Fatalf("other room's queue touched: %v", q)
	}
	if _, resp, _ := e.dial("/ws/client?room=default", alice, origin); status(resp) != 404 {
		t.Fatalf("reconnect after removal: %d", status(resp))
	}
	// room.leave: the user's own sockets on that room close with 4004
	paced(t, cb, `{"v":1,"type":"room.leave"}`)
	if s := closeStatus(cb, 3*time.Second); s != StatusRemoved {
		t.Fatalf("leave close %v", s)
	}
	readRooms(t, lobby, func(rs []any) bool { return len(rs) == 0 })
	if _, err := e.st.MemberRole(ctx, bb, "alice"); err == nil {
		t.Fatal("still a member after room.leave")
	}
	// a membership removed behind the socket's back: CheckSessions closes it
	bob := e.member(t, "bob", 1)
	cbob := e.mustDial(t, "/ws/client?room=default", bob)
	readType(t, cbob, "state")
	e.st.RemoveMember(ctx, 1, "bob", "")
	expectCode(t, cbob, `{"v":1,"type":"queue.add","request_id":"q","url":"https://youtu.be/dQw4w9WgXcQ"}`, "forbidden")
	e.hub.CheckSessions(ctx)
	if s := closeStatus(cbob, 3*time.Second); s != StatusRemoved {
		t.Fatalf("recheck close %v", s)
	}
}

func TestRoomDelete(t *testing.T) {
	e := newEnvCfg(t, func(c *config.Config) { c.AdminSubs = map[string]bool{"boss": true} })
	ctx := context.Background()
	admin := e.mustDial(t, "/ws/client", e.userCookie(t, "boss"))
	expectCode(t, admin, `{"v":1,"type":"room.delete","request_id":"r","slug":"default"}`, "last_room")
	expectCode(t, admin, `{"v":1,"type":"room.create","request_id":"r","slug":"admin","name":"X"}`, "invalid_slug")
	expectCode(t, admin, `{"v":1,"type":"room.create","request_id":"r","slug":"default","name":"X"}`, "slug_taken")
	expectCode(t, admin, `{"v":1,"type":"room.create","request_id":"r","slug":"bb","name":" "}`, "invalid_name")
	paced(t, admin, `{"v":1,"type":"room.create","request_id":"r","slug":"bb","name":"Bureau"}`)
	readRooms(t, admin, func(rs []any) bool { return roomsString(rs) == "default:member bb:admin" })
	bb, _ := e.st.RoomBySlug(ctx, "bb")
	paced(t, admin, `{"v":1,"type":"room.rename","request_id":"r","slug":"bb","name":"Open space"}`)
	readRooms(t, admin, func(rs []any) bool { return rs[1].(map[string]any)["name"] == "Open space" })

	alice := e.member(t, "alice", 1, bb.ID)
	ca := e.mustDial(t, "/ws/client?room=bb", alice)
	if st := readType(t, ca, "state"); st["room"].(map[string]any)["name"] != "Open space" {
		t.Fatalf("%v", st)
	}
	cd := e.mustDial(t, "/ws/client?room=default", alice)
	readType(t, cd, "state")
	pid, _, _ := auth.CreatePlayer(ctx, e.st, "kiosk-b", bb.ID, e.now)
	pc, _ := e.sess.NewPlayer(ctx, pid)
	p := e.mustDial(t, "/ws/player", pc)
	send(t, p, `{"v":1,"type":"hello","status":"idle"}`)
	readType(t, p, "state")

	paced(t, admin, `{"v":1,"type":"room.delete","request_id":"r","slug":"bb"}`)
	for _, c := range []*websocket.Conn{ca, p} {
		if s := closeStatus(c, 3*time.Second); s != StatusRevoked {
			t.Fatalf("close %v", s)
		}
	}
	readRooms(t, cd, func(rs []any) bool { return roomsString(rs) == "default:member" })
	if rev, _ := e.st.PlayerRevoked(ctx, pid); !rev {
		t.Fatal("player of the deleted room still active")
	}
	if _, resp, _ := e.dial("/ws/player", pc, origin); status(resp) != 401 {
		t.Fatalf("player reconnect: %d", status(resp))
	}
	if _, resp, _ := e.dial("/ws/client?room=bb", e.userCookie(t, "boss"), origin); status(resp) != 404 {
		t.Fatalf("deleted room: %d", status(resp))
	}
	paced(t, cd, `{"v":1,"type":"leave"}`) // the default room still runs
	readType(t, cd, "state")
}

func TestTwoRoomsIndependent(t *testing.T) {
	e, bb := roomsEnv(t)
	ctx := context.Background()
	_, p1c := e.playerCookie(t)
	id2, _, _ := auth.CreatePlayer(ctx, e.st, "kiosk-b", bb, e.now)
	p2c, _ := e.sess.NewPlayer(ctx, id2)
	p1 := e.mustDial(t, "/ws/player", p1c)
	p2 := e.mustDial(t, "/ws/player", p2c)
	send(t, p1, `{"v":1,"type":"hello","status":"idle"}`)
	send(t, p2, `{"v":1,"type":"hello","status":"idle"}`)
	a := e.mustDial(t, "/ws/client?room=default", e.member(t, "a", 1))
	b := e.mustDial(t, "/ws/client?room=bb", e.member(t, "b", bb))
	c := e.mustDial(t, "/ws/client?room=bb", e.member(t, "c", bb))
	paced(t, a, `{"v":1,"type":"queue.add","request_id":"q","url":"https://youtu.be/dQw4w9WgXcQ"}`)
	if m := readType(t, p1, "play"); m["source_id"] != "dQw4w9WgXcQ" {
		t.Fatalf("p1 %v", m)
	}
	paced(t, b, `{"v":1,"type":"queue.add","request_id":"q","url":"https://youtu.be/bbbbbbbbbbb"}`)
	playB := readType(t, p2, "play")
	if playB["source_id"] != "bbbbbbbbbbb" {
		t.Fatalf("p2 %v", playB)
	}
	paced(t, c, `{"v":1,"type":"queue.add","request_id":"q","url":"https://youtu.be/ccccccccccc"}`)
	for {
		st := readType(t, c, "state")
		rot := st["rotation"].([]any)
		if len(rot) == 1 && rot[0].(map[string]any)["sub"] == "c" && st["now"].(map[string]any)["owner"].(map[string]any)["sub"] == "b" {
			break
		}
	}
	// c's vote in bb skips b's track; default is untouched
	if src, id := e.hub.Playing(1); src != "yt" || id != "dQw4w9WgXcQ" {
		t.Fatalf("default playing %s %s", src, id)
	}
	paced(t, c, `{"v":1,"type":"vote.skip","request_id":"v","play_id":"`+playB["play_id"].(string)+`"}`)
	if m := readType(t, p2, "stop"); m["play_id"] != playB["play_id"] {
		t.Fatalf("stop %v", m)
	}
	if m := readType(t, p2, "play"); m["source_id"] != "ccccccccccc" {
		t.Fatalf("next in bb %v", m)
	}
	if src, id := e.hub.Playing(1); src != "yt" || id != "dQw4w9WgXcQ" {
		t.Fatalf("default changed: %s %s", src, id)
	}
	// a's vote cannot reach bb's track from default
	expectCode(t, a, `{"v":1,"type":"vote.skip","request_id":"v","play_id":"`+playB["play_id"].(string)+`"}`, "not_found")
	// a second player of the same room replaces the first; another room's does not
	_, p1bis := e.playerCookie(t)
	e.mustDial(t, "/ws/player", p1bis)
	if s := closeStatus(p1, 3*time.Second); s != StatusReplaced {
		t.Fatalf("replace %v", s)
	}
	send(t, p2, `{"v":1,"type":"progress","play_id":"x","position_s":1}`)
	readType(t, b, "state") // p2 still connected and the room alive
}

func TestRoomsVisibilityAndSetRole(t *testing.T) {
	e, bb := roomsEnv(t)
	ctx := context.Background()
	alice := e.member(t, "alice", bb)
	la := e.mustDial(t, "/ws/client", alice)
	if rs := readType(t, la, "rooms")["rooms"].([]any); roomsString(rs) != "bb:member" {
		t.Fatalf("member sees %v", rs)
	}
	boss := e.userCookie(t, "boss") // member of default
	lb := e.mustDial(t, "/ws/client", boss)
	if rs := readType(t, lb, "rooms")["rooms"].([]any); roomsString(rs) != "default:member bb:admin" {
		t.Fatalf("admin sees %v", rs)
	}
	ra := e.mustDial(t, "/ws/client?room=bb", alice)
	readType(t, ra, "state")
	expectCode(t, lb, `{"v":1,"type":"room.set_role","request_id":"r","slug":"default","sub":"alice","role":"manager"}`, "not_found")
	expectCode(t, lb, `{"v":1,"type":"room.set_role","request_id":"r","slug":"bb","sub":"alice","role":"owner"}`, "bad_request")
	paced(t, lb, `{"v":1,"type":"room.set_role","request_id":"s","slug":"bb","sub":"alice","role":"manager"}`)
	if m := readType(t, lb, "members"); m["request_id"] != "s" || m["members"].([]any)[0].(map[string]any)["role"] != "manager" {
		t.Fatalf("%v", m)
	}
	readRooms(t, la, func(rs []any) bool { return roomsString(rs) == "bb:manager" })
	for {
		if me := readType(t, ra, "state")["me"].(map[string]any); me["role"] == "manager" && me["can_manage"] == true {
			break
		}
	}
	paced(t, lb, `{"v":1,"type":"room.members","request_id":"m","slug":"bb"}`)
	if ms := readType(t, lb, "members")["members"].([]any); len(ms) != 1 || ms[0].(map[string]any)["sub"] != "alice" {
		t.Fatalf("%v", ms)
	}
	expectCode(t, lb, `{"v":1,"type":"room.members","request_id":"m","slug":"nope"}`, "not_found")
	// account invite with a room: registering joins it
	expectCode(t, lb, `{"v":1,"type":"invite.create","request_id":"i","max_uses":1,"room":"nope"}`, "not_found")
	paced(t, lb, `{"v":1,"type":"invite.create","request_id":"i","max_uses":1,"room":"bb"}`)
	u, _ := url.Parse(readType(t, lb, "invite_created")["url"].(string))
	code, _ := url.QueryUnescape(strings.TrimPrefix(u.Fragment, "code="))
	if err := e.st.RegisterLocal(ctx, auth.HashToken(code), store.LocalAccount{Sub: "local:zoe", Username: "zoe", PasswordHash: "x"}, "Zoé", e.now.Unix()); err != nil {
		t.Fatal(err)
	}
	if role, err := e.st.MemberRole(ctx, bb, "local:zoe"); err != nil || role != "member" {
		t.Fatalf("%q %v", role, err)
	}
}

func TestKaraokeToggle(t *testing.T) {
	e, _ := roomsEnv(t)
	c := e.mustDial(t, "/ws/client?room=default", e.member(t, "alice", 1))
	if st := readType(t, c, "state"); st["room"].(map[string]any)["karaoke"] != false {
		t.Fatalf("karaoke on at start: %v", st["room"])
	}
	for _, want := range []bool{true, false} {
		cmd := map[bool]string{true: "karaoke.on", false: "karaoke.off"}[want]
		paced(t, c, `{"v":1,"type":"`+cmd+`"}`)
		if st := readType(t, c, "state"); st["room"].(map[string]any)["karaoke"] != want {
			t.Fatalf("%s: %v", cmd, st["room"])
		}
	}
}
