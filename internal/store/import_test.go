package store

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"teubby/internal/store/storetest"
)

// dump returns every row of table t, columns as SQLite names them, booleans
// as 0/1 and blobs in hex, sorted.
func dump(t *testing.T, s *Store, table string, cols []string) []string {
	t.Helper()
	rows, err := s.db.Query(`SELECT ` + strings.Join(cols, ", ") + ` FROM ` + table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for _, v := range vals {
			switch v := v.(type) {
			case bool:
				if v {
					b.WriteString("1|")
				} else {
					b.WriteString("0|")
				}
			case []byte:
				fmt.Fprintf(&b, "%x|", v)
			default:
				fmt.Fprintf(&b, "%v|", v)
			}
		}
		out = append(out, b.String())
	}
	slices.Sort(out)
	return out
}

func TestImportSQLite(t *testing.T) {
	u := storetest.PostgresURL(t)
	if u == "" {
		t.Skip("TEUBBY_TEST_DATABASE_URL not set")
	}
	path := filepath.Join(t.TempDir(), "teubby.db")
	src, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	seed(t, src)
	must(src.UpsertUser(ctx, User{Sub: "oidc", Name: "O", Email: "o@x", EmailVerified: true, OIDCAdmin: true}, 2))
	_, err = src.CreateRoom(ctx, "gone", "G", 3)
	must(err)
	b, err := src.CreateRoom(ctx, "bb", "Bureau", 3)
	must(err)
	_, err = src.DeleteRoom(ctx, "gone") // rooms 1 and 3: a gap
	must(err)
	one := 1
	_, err = src.CreateInvite(ctx, []byte{0, 1, 0xff}, "oidc", 4, 99, &one, "note", b.ID)
	must(err)
	must(src.RegisterLocal(ctx, []byte{0, 1, 0xff}, LocalAccount{Sub: "local:z", Username: "zoe",
		PasswordHash: "$argon2id$v=19$m=65536,t=3,p=4$c2FsdA$aGFzaA"}, "Zoé", 5))
	must(src.UpsertSpotifyLink(ctx, "local:z", SpotifyLink{RefreshEnc: []byte{0, 0xfe, 7, 0}, SpotifyID: "sp"}, 6))
	must(src.SetMemberRole(ctx, b.ID, "local:z", RoleManager))
	must(src.AddMember(ctx, 1, "a", 6))
	_, err = src.CreateRoomInvite(ctx, b.ID, []byte("ri"), "local:z", 7, 99, nil, "")
	must(err)
	pid, err := src.CreatePlayer(ctx, "kiosk", b.ID, []byte{9, 9}, 7)
	must(err)
	must(src.CreateSession(ctx, Session{IDHash: []byte{1, 2}, Kind: "player", PlayerID: pid, CSRF: []byte{3}, CreatedAt: 1, ExpiresAt: 9e9, AbsoluteExpiresAt: 9e9}))
	must(src.CreateSession(ctx, Session{IDHash: []byte{4, 5}, Kind: "user", UserSub: "local:z", CSRF: []byte{6}, CreatedAt: 1, ExpiresAt: 9e9, AbsoluteExpiresAt: 9e9}))
	gain := -3.25
	must(src.UpsertTrack(ctx, Track{Key: "nd:x", Source: "nd", SourceID: "x", CanonicalURL: "u", Title: "N", DurationS: 1, CoverID: "c", GainDB: &gain}))
	for _, k := range []string{"yt:1", "nd:x"} {
		_, err = src.AddQueueItem(ctx, b.ID, "a", k, 8)
		must(err)
	}
	must(src.SetRotation(ctx, b.ID, []string{"a", "local:z"}))
	must(src.InsertPlay(ctx, b.ID, "p1", "yt:2", "a", 9))
	must(src.EndPlay(ctx, "p1", "eof", 10))
	must(src.SaveRoom(ctx, b.ID, RoomRow{CurrentPlayID: "p2", CurrentItemJSON: `{"x":1}`, Paused: true, Failures: 2, LastHelloAt: 11}))
	f, err := src.CreateFolder(ctx, "local:z", "Chill", 5, 12)
	must(err)
	must(src.AddFolderItem(ctx, "local:z", f, "yt:3", 5, 12))
	src.Close()

	dst, err := OpenPostgres(ctx, u)
	must(err)
	defer dst.Close()
	_, err = dst.CreateRoom(ctx, "declared", "D", 1) // what a declarative boot leaves: replaced by the import
	must(err)
	counts, err := ImportSQLite(ctx, dst, path)
	must(err)
	src, err = Open(ctx, path)
	must(err)
	defer src.Close()
	for _, c := range counts {
		rows, err := src.db.Query(`SELECT * FROM ` + c.Table + ` LIMIT 0`)
		must(err)
		cols, _ := rows.Columns()
		rows.Close()
		want, got := dump(t, src, c.Table, cols), dump(t, dst, c.Table, cols)
		if !slices.Equal(want, got) || int64(len(want)) != c.Rows {
			t.Errorf("%s: sqlite %v\npostgres %v (count %d)", c.Table, want, got, c.Rows)
		}
	}
	if len(counts) != len(importTables) {
		t.Fatalf("counts %v", counts)
	}

	// The copy works through the store, and new ids continue after the imported ones.
	if a, err := dst.LocalAccountByUsername(ctx, "zoe"); err != nil || a.PasswordHash != "$argon2id$v=19$m=65536,t=3,p=4$c2FsdA$aGFzaA" {
		t.Fatalf("%+v %v", a, err)
	}
	if l, err := dst.SpotifyLink(ctx, "local:z"); err != nil || string(l.RefreshEnc) != "\x00\xfe\x07\x00" {
		t.Fatalf("%+v %v", l, err)
	}
	if u, err := dst.User(ctx, "oidc"); err != nil || !u.EmailVerified || !u.OIDCAdmin {
		t.Fatalf("%+v %v", u, err)
	}
	if r, err := dst.LoadRoom(ctx, b.ID); err != nil || !r.Paused || r.Failures != 2 {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := dst.RoomBySlug(ctx, "declared"); err == nil {
		t.Fatal("boot room kept")
	}
	if r, err := dst.CreateRoom(ctx, "new", "N", 1); err != nil || r.ID != 4 {
		t.Fatalf("new room %+v %v", r, err)
	}
	if id, err := dst.AddQueueItem(ctx, b.ID, "a", "yt:2", 1); err != nil || id != 3 {
		t.Fatalf("new queue item %d %v", id, err)
	}

	if _, err := ImportSQLite(ctx, dst, path); err == nil || !strings.Contains(err.Error(), "already holds data") {
		t.Fatalf("second import: %v", err)
	}
}
