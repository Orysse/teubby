package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Migration 7 moves every room-scoped row to room 1 and rebuilds players,
// whose sessions must survive the rebuild.
func TestMigrate7KeepsData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	ms, _ := migrations("sqlite")
	for _, m := range append(ms[:6:6], `PRAGMA user_version = 6;
		INSERT INTO users VALUES ('a', 'A', NULL, 0, 10, 10, 0), ('b', 'B', NULL, 0, 20, 20, 0);
		INSERT INTO tracks (key, source, source_id, canonical_url, title, duration_s, fetched_at) VALUES ('yt:1', 'yt', '1', 'u', 'T', 60, 1), ('yt:2', 'yt', '2', 'u', 'T2', 60, 1);
		INSERT INTO queue_items VALUES (7, 'a', 'yt:1', 1, 1), (8, 'a', 'yt:2', 2, 1), (9, 'b', 'yt:1', 1, 1);
		INSERT INTO rotation VALUES ('b', 0), ('a', 1);
		UPDATE room SET current_play_id = 'p1', current_item_json = '{"item_id":3,"owner":"a","track_key":"yt:1"}', paused = 1, consecutive_failures = 2, last_player_hello_at = 5;
		INSERT INTO plays VALUES ('p1', 'yt:1', 'a', 1, NULL, NULL), ('p0', 'yt:2', 'b', 0, 1, 'eof');
		INSERT INTO players VALUES (4, 'salle', x'01', 1, NULL), (5, 'old', x'02', 1, 3);
		INSERT INTO sessions VALUES (x'aa', 'player', NULL, 4, x'00', 1, 9999999999, 9999999999), (x'bb', 'user', 'a', NULL, x'00', 1, 9999999999, 9999999999);
		INSERT INTO invites (id, token_hash, created_by, created_at, expires_at) VALUES (1, x'cc', 'a', 1, 9999999999);
		INSERT INTO local_accounts (sub, username, password_hash, created_at, updated_at, invite_id) VALUES ('b', 'bee', 'h', 1, 1, 1);`) {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := os.Stat(path + ".bak-6"); err != nil {
		t.Errorf("pre-migration backup missing: %v", err)
	}
	if r, err := s.RoomBySlug(ctx, "default"); err != nil || r.ID != 1 || r.Name != "Salle" {
		t.Fatalf("default room %+v %v", r, err)
	}
	if ms, err := s.ListMembers(ctx, 1); err != nil || len(ms) != 2 || ms[0].Sub != "a" || ms[0].Role != RoleMember || ms[0].JoinedAt != 10 {
		t.Fatalf("members %+v %v", ms, err)
	}
	if q, err := s.QueueOf(ctx, 1, "a"); err != nil || len(q) != 2 || q[0].ID != 7 || q[1].Track.Title != "T2" {
		t.Fatalf("queue %+v %v", q, err)
	}
	if rot, err := s.Rotation(ctx, 1); err != nil || fmt.Sprint(rot) != "[b a]" {
		t.Fatalf("rotation %v %v", rot, err)
	}
	if r, err := s.LoadRoom(ctx, 1); err != nil || r.CurrentPlayID != "p1" || !r.Paused || r.Failures != 2 || r.LastHelloAt != 5 || r.CurrentItemJSON == "" {
		t.Fatalf("room state %+v %v", r, err)
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM plays WHERE room_id = 1`).Scan(&n)
	if n != 2 {
		t.Fatalf("plays %d", n)
	}
	ps, err := s.ListPlayers(ctx)
	if err != nil || len(ps) != 2 || ps[0].RoomSlug != "default" || ps[1].RevokedAt != 3 {
		t.Fatalf("players %+v %v", ps, err)
	}
	if se, err := s.SessionByHash(ctx, []byte{0xaa}); err != nil || se.PlayerID != 4 {
		t.Fatalf("player session lost: %+v %v", se, err)
	}
	if _, err := s.SessionByHash(ctx, []byte{0xbb}); err != nil {
		t.Fatalf("user session lost: %v", err)
	}
	if a, err := s.LocalAccountBySub(ctx, "b"); err != nil || a.Username != "bee" {
		t.Fatalf("local account %+v %v", a, err)
	}
	if rows, err := s.db.Query("PRAGMA foreign_key_check"); err != nil || rows.Next() {
		t.Fatalf("foreign key violations after migration (%v)", err)
	}
}

func TestRoomsCRUD(t *testing.T) {
	s := open(t)
	seed(t, s)
	for _, slug := range []string{"a", "-ab", "ab-", "AB", "a_b", "admin", "join", "login", "ws", "static", "api", "auth", "abcdefghijklmnopqrstuvwxyz0123456", ""} {
		if _, err := s.CreateRoom(ctx, slug, "N", 1); !errors.Is(err, ErrInvalidSlug) {
			t.Errorf("slug %q: %v", slug, err)
		}
	}
	for _, name := range []string{"", "  ", "a‮b", "a\nb", string(make([]rune, 41))} {
		if _, err := s.CreateRoom(ctx, "ok", name, 1); !errors.Is(err, ErrInvalidRoomName) {
			t.Errorf("name %q: %v", name, err)
		}
	}
	if _, err := s.CreateRoom(ctx, "default", "X", 1); !errors.Is(err, ErrSlugTaken) {
		t.Fatalf("dup: %v", err)
	}
	b, err := s.CreateRoom(ctx, "b2", " Bureau ", 1)
	if err != nil || b.Name != "Bureau" {
		t.Fatalf("%+v %v", b, err)
	}
	if _, err := s.LoadRoom(ctx, b.ID); err != nil {
		t.Fatalf("no state row: %v", err)
	}
	if r, err := s.RenameRoom(ctx, "b2", "Open space"); err != nil || r.ID != b.ID {
		t.Fatalf("rename %+v %v", r, err)
	}
	if _, err := s.RenameRoom(ctx, "nope", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rename unknown: %v", err)
	}
	// Fill room b, then delete it: everything in it goes, other rooms stay.
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.AddMember(ctx, b.ID, "a", 1))
	must(s.AddMember(ctx, 1, "a", 1))
	_, err = s.AddQueueItem(ctx, b.ID, "a", "yt:1", 1)
	must(err)
	_, err = s.AddQueueItem(ctx, 1, "a", "yt:2", 1)
	must(err)
	must(s.SetRotation(ctx, b.ID, []string{"a"}))
	must(s.InsertPlay(ctx, b.ID, "pb", "yt:1", "a", 1))
	_, err = s.CreateRoomInvite(ctx, b.ID, []byte("ri"), "a", 1, 99, nil, "")
	must(err)
	inv, err := s.CreateInvite(ctx, []byte("ai"), "a", 1, 99, nil, "", b.ID)
	must(err)
	pid, err := s.CreatePlayer(ctx, "kiosk", b.ID, []byte("pt"), 1)
	must(err)
	must(s.CreateSession(ctx, Session{IDHash: []byte("ps"), Kind: "player", PlayerID: pid, CSRF: []byte("c"), ExpiresAt: 9e9, AbsoluteExpiresAt: 9e9}))
	if _, err := s.DeleteRoom(ctx, "b2"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`SELECT COUNT(*) FROM room_members WHERE room_id = 2`, `SELECT COUNT(*) FROM queue_items WHERE room_id = 2`,
		`SELECT COUNT(*) FROM rotation`, `SELECT COUNT(*) FROM plays`, `SELECT COUNT(*) FROM room_invites`,
		`SELECT COUNT(*) FROM players`, `SELECT COUNT(*) FROM sessions`, `SELECT COUNT(*) FROM room_state WHERE room_id = 2`,
		`SELECT COUNT(*) FROM invites WHERE room_id IS NOT NULL`,
	} {
		var n int
		if err := s.db.QueryRow(q).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s: %d %v", q, n, err)
		}
	}
	if q, _ := s.QueueOf(ctx, 1, "a"); len(q) != 1 {
		t.Fatalf("other room touched: %v", q)
	}
	if is, _ := s.ListInvites(ctx); len(is) != 1 || is[0].ID != inv {
		t.Fatalf("account invite deleted with the room: %+v", is)
	}
	if rev, _ := s.PlayerRevoked(ctx, pid); !rev {
		t.Fatal("player of a deleted room still active")
	}
	if _, err := s.DeleteRoom(ctx, "default"); !errors.Is(err, ErrLastRoom) {
		t.Fatalf("last room: %v", err)
	}
	if _, err := s.DeleteRoom(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
}

func TestMembersAndUserRooms(t *testing.T) {
	s := open(t)
	seed(t, s)
	b, _ := s.CreateRoom(ctx, "bb", "B", 1)
	s.AddMember(ctx, b.ID, "a", 5)
	if err := s.SetMemberRole(ctx, b.ID, "a", RoleManager); err != nil {
		t.Fatal(err)
	}
	if err := s.AddMember(ctx, b.ID, "a", 6); err != nil { // keeps the role
		t.Fatal(err)
	}
	if rs, _ := s.UserRooms(ctx, "a", false); fmt.Sprint(rs) != "[{bb B manager}]" {
		t.Fatalf("member view %v", rs)
	}
	if rs, _ := s.UserRooms(ctx, "a", true); fmt.Sprint(rs) != "[{default Salle admin} {bb B manager}]" {
		t.Fatalf("admin view %v", rs)
	}
	if err := s.SetMemberRole(ctx, 1, "a", RoleManager); !errors.Is(err, ErrNotFound) {
		t.Fatalf("set role of a non-member: %v", err)
	}
	// Unknown room and non-member look the same.
	_, _, e1 := s.MemberRoleBySlug(ctx, "nope", "a")
	_, _, e2 := s.MemberRoleBySlug(ctx, "default", "a")
	if !errors.Is(e1, ErrNotFound) || !errors.Is(e2, ErrNotFound) {
		t.Fatalf("%v %v", e1, e2)
	}
	if err := s.RemoveMember(ctx, b.ID, "a", RoleMember); !errors.Is(err, ErrNotFound) {
		t.Fatalf("role guard: %v", err)
	}
	if err := s.RemoveMember(ctx, b.ID, "a", ""); err != nil {
		t.Fatal(err)
	}
}

func TestJoinRoom(t *testing.T) {
	s := open(t)
	seed(t, s)
	b, _ := s.CreateRoom(ctx, "bb", "B", 1)
	one := 1
	s.CreateRoomInvite(ctx, b.ID, []byte("single"), "a", 1, 100, &one, "")
	s.CreateRoomInvite(ctx, b.ID, []byte("old"), "a", 1, 50, nil, "")
	id, _ := s.CreateRoomInvite(ctx, b.ID, []byte("rev"), "a", 1, 100, nil, "")
	s.RevokeRoomInvite(ctx, b.ID, id, 2)
	if err := s.RevokeRoomInvite(ctx, 1, id, 2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoke through another room: %v", err)
	}
	for _, tok := range []string{"old", "rev", "nope"} {
		if _, err := s.JoinRoom(ctx, []byte(tok), "a", 60); !errors.Is(err, ErrInvalidInvite) {
			t.Errorf("%s: %v", tok, err)
		}
	}
	s.AddMember(ctx, b.ID, "a", 1)
	if slug, err := s.JoinRoom(ctx, []byte("single"), "a", 60); err != nil || slug != "bb" { // already a member: no use consumed
		t.Fatalf("%q %v", slug, err)
	}
	s.UpsertUser(ctx, User{Sub: "c", Name: "C"}, 1)
	if _, err := s.JoinRoom(ctx, []byte("single"), "c", 60); err != nil {
		t.Fatal(err)
	}
	s.UpsertUser(ctx, User{Sub: "d", Name: "D"}, 1)
	if _, err := s.JoinRoom(ctx, []byte("single"), "d", 60); !errors.Is(err, ErrInvalidInvite) {
		t.Fatalf("reuse: %v", err)
	}

	// max_uses under concurrency: exactly 3 of 12 joins succeed.
	three := 3
	s.CreateRoomInvite(ctx, b.ID, []byte("three"), "a", 1, 100, &three, "")
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := range 12 {
		sub := fmt.Sprint("u", i)
		s.UpsertUser(ctx, User{Sub: sub, Name: sub}, 1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.JoinRoom(ctx, []byte("three"), sub, 60); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			} else if !errors.Is(err, ErrInvalidInvite) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	is, _ := s.ListRoomInvites(ctx, b.ID)
	if ok != 3 || is[0].Uses != 3 {
		t.Fatalf("%d joins, %d uses", ok, is[0].Uses)
	}
}

func TestRegisterThroughRoomInviteJoins(t *testing.T) {
	s := open(t)
	b, _ := s.CreateRoom(ctx, "bb", "B", 1)
	s.CreateInvite(ctx, []byte("withroom"), "x", 1, 100, nil, "", b.ID)
	s.CreateInvite(ctx, []byte("noroom"), "x", 1, 100, nil, "", 0)
	if err := s.RegisterLocal(ctx, []byte("withroom"), LocalAccount{Sub: "local:z", Username: "zoe", PasswordHash: "h"}, "Zoé", 5); err != nil {
		t.Fatal(err)
	}
	if role, err := s.MemberRole(ctx, b.ID, "local:z"); err != nil || role != RoleMember {
		t.Fatalf("%q %v", role, err)
	}
	if err := s.RegisterLocal(ctx, []byte("noroom"), LocalAccount{Sub: "local:y", Username: "yan", PasswordHash: "h"}, "Yan", 5); err != nil {
		t.Fatal(err)
	}
	if rs, _ := s.UserRooms(ctx, "local:y", false); len(rs) != 0 {
		t.Fatalf("joined %v", rs)
	}
}

func TestSetRoomSlug(t *testing.T) {
	s := open(t)
	seed(t, s)
	if _, err := s.CreateRoom(ctx, "b2", "B", 1); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		from, to string
		want     error
	}{{"default", "admin", ErrInvalidSlug}, {"default", "b2", ErrSlugTaken}, {"nope", "zz", ErrNotFound}} {
		if err := s.SetRoomSlug(ctx, c.from, c.to); !errors.Is(err, c.want) {
			t.Errorf("%s->%s: %v want %v", c.from, c.to, err, c.want)
		}
	}
	if err := s.SetRoomSlug(ctx, "default", "kb01"); err != nil {
		t.Fatal(err)
	}
	if r, err := s.RoomBySlug(ctx, "kb01"); err != nil || r.ID != 1 {
		t.Fatalf("kb01: %+v %v", r, err)
	}
}
