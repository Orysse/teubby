package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"teubby/internal/store/storetest"
)

var ctx = context.Background()

// open opens a fresh store: Postgres if TEUBBY_TEST_DATABASE_URL is set, SQLite otherwise.
func open(t *testing.T) *Store {
	t.Helper()
	s, err := Connect(ctx, storetest.PostgresURL(t), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func seed(t *testing.T, s *Store) {
	t.Helper()
	if err := s.UpsertUser(ctx, User{Sub: "a", Name: "A"}, 1); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"yt:1", "yt:2", "yt:3"} {
		if err := s.UpsertTrack(ctx, Track{Key: k, Source: "yt", SourceID: k[3:], CanonicalURL: "u", Title: k, DurationS: 60}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMigrateFreshAndIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".bak-0"); err != nil {
		t.Errorf("pre-migration backup missing: %v", err)
	}
	if _, err := s.LoadRoom(ctx, 1); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(ctx, path) // no pending migration: no new backup needed, no error
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
}

func TestMigrateRefusesExistingBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	if err := os.WriteFile(path+".bak-0", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(ctx, path); err == nil {
		t.Fatal("migration ran despite existing backup")
	}
}

func TestMigrateRefusesFutureSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(ctx, path); err == nil {
		t.Fatal("future schema accepted")
	}
}

func TestForeignKeysOnEveryConnection(t *testing.T) {
	s := open(t)
	var conns []interface{ Close() error }
	for i := 0; i < 4; i++ {
		c, err := s.db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
		if _, err := c.ExecContext(ctx, `INSERT INTO queue_items (user_sub, track_key, position, added_at) VALUES ('ghost', 'yt:x', 1, 0)`); err == nil {
			t.Errorf("connection %d accepted an orphan queue item", i)
		}
	}
	for _, c := range conns {
		c.Close()
	}
}

func TestSessionCheck(t *testing.T) {
	s := open(t)
	seed(t, s)
	err := s.CreateSession(ctx, Session{IDHash: []byte("h"), Kind: "player", UserSub: "a", CSRF: []byte("c"), ExpiresAt: 2, AbsoluteExpiresAt: 2})
	if err == nil {
		t.Fatal("player session with user_sub accepted")
	}
	if err := s.CreateSession(ctx, Session{IDHash: []byte("h"), Kind: "user", UserSub: "a", CSRF: []byte("c"), ExpiresAt: 2, AbsoluteExpiresAt: 2}); err != nil {
		t.Fatal(err)
	}
	if se, err := s.SessionByHash(ctx, []byte("h")); err != nil || se.UserSub != "a" {
		t.Fatalf("%+v %v", se, err)
	}
	if err := s.PurgeExpiredSessions(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SessionByHash(ctx, []byte("h")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired session not purged: %v", err)
	}
}

func TestQueueFIFOAndPushFront(t *testing.T) {
	s := open(t)
	seed(t, s)
	for _, k := range []string{"yt:1", "yt:2"} {
		if _, err := s.AddQueueItem(ctx, 1, "a", k, 1); err != nil {
			t.Fatal(err)
		}
	}
	it, err := s.PopQueueItem(ctx, 1, "a")
	if err != nil || it.Track.Key != "yt:1" {
		t.Fatalf("pop = %+v %v", it, err)
	}
	if _, err := s.PushFrontQueueItem(ctx, 1, "a", "yt:3", 1); err != nil {
		t.Fatal(err)
	}
	q, err := s.QueueOf(ctx, 1, "a")
	if err != nil || len(q) != 2 || q[0].Track.Key != "yt:3" || q[1].Track.Key != "yt:2" {
		t.Fatalf("queue = %+v %v", q, err)
	}
	if _, err := s.PopQueueItem(ctx, 1, "nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("pop empty: %v", err)
	}
}

func TestTxRollback(t *testing.T) {
	s := open(t)
	seed(t, s)
	boom := errors.New("boom")
	err := s.WithTx(ctx, func(tx *Store) error {
		if _, err := tx.AddQueueItem(ctx, 1, "a", "yt:1", 1); err != nil {
			return err
		}
		if err := tx.SetRotation(ctx, 1, []string{"a"}); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	q, _ := s.QueueOf(ctx, 1, "a")
	rot, _ := s.Rotation(ctx, 1)
	if len(q) != 0 || len(rot) != 0 {
		t.Fatalf("rollback failed: queue=%v rotation=%v", q, rot)
	}
}

func TestPlayersRevoke(t *testing.T) {
	s := open(t)
	id, err := s.CreatePlayer(ctx, "salle", 1, []byte("tok"), 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(ctx, Session{IDHash: []byte("p"), Kind: "player", PlayerID: id, CSRF: []byte("c"), ExpiresAt: 9, AbsoluteExpiresAt: 9}); err != nil {
		t.Fatal(err)
	}
	if rev, _ := s.PlayerRevoked(ctx, id); rev {
		t.Fatal("revoked too early")
	}
	if err := s.RevokePlayer(ctx, id, 5); err != nil {
		t.Fatal(err)
	}
	if rev, _ := s.PlayerRevoked(ctx, id); !rev {
		t.Fatal("not revoked")
	}
	if _, err := s.SessionByHash(ctx, []byte("p")); !errors.Is(err, ErrNotFound) {
		t.Fatal("player session survived revocation")
	}
	if err := s.RevokePlayer(ctx, 999, 5); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoke unknown: %v", err)
	}
}

func TestBackupRotation(t *testing.T) {
	s, err := Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dir := t.TempDir()
	for _, day := range []string{"20260101", "20260102", "20260103", "20260104", "20260105", "20260106", "20260107", "20260108", "20260109"} {
		if _, err := s.DailyBackup(ctx, dir, day); err != nil {
			t.Fatal(err)
		}
	}
	files, _ := filepath.Glob(filepath.Join(dir, "teubby-*.db"))
	if len(files) != 7 || filepath.Base(files[0]) != "teubby-20260103.db" {
		t.Fatalf("files = %v", files)
	}
	if _, err := s.DailyBackup(ctx, dir, "20260109"); err == nil {
		t.Fatal("overwrote existing backup")
	}
}

func TestFoldersCRUDAndLimits(t *testing.T) {
	s := open(t)
	seed(t, s)
	if err := s.UpsertUser(ctx, User{Sub: "b", Name: "B"}, 1); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "   ", string(make([]rune, 41)), "a\x00b", "a\nb", "a\u202eb", "a\u200bb"} {
		if _, err := s.CreateFolder(ctx, "a", bad, 20, 1); !errors.Is(err, ErrInvalidName) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	chill, err := s.CreateFolder(ctx, "a", "  Chill ", 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateFolder(ctx, "a", "Chill", 2, 1); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("duplicate name: %v", err)
	}
	if _, err := s.CreateFolder(ctx, "b", "Chill", 2, 1); err != nil { // names are per user
		t.Fatal(err)
	}
	rock, err := s.CreateFolder(ctx, "a", "Rock", 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateFolder(ctx, "a", "Jazz", 2, 1); !errors.Is(err, ErrFolderLimit) {
		t.Fatalf("folder limit: %v", err)
	}
	if err := s.RenameFolder(ctx, "a", rock, "Chill"); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("rename onto existing: %v", err)
	}
	if err := s.RenameFolder(ctx, "a", rock, "Metal"); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameFolder(ctx, "b", rock, "X"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rename foreign folder: %v", err)
	}

	for _, k := range []string{"yt:1", "yt:2", "yt:1"} { // the repeat is a no-op
		if err := s.AddFolderItem(ctx, "a", chill, k, 2, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddFolderItem(ctx, "a", chill, "yt:3", 2, 1); !errors.Is(err, ErrFolderFull) {
		t.Fatalf("item limit: %v", err)
	}
	if err := s.AddFolderItem(ctx, "b", chill, "yt:3", 2, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("add to foreign folder: %v", err)
	}
	fs, err := s.Folders(ctx, "a")
	if err != nil || len(fs) != 2 || fs[0].Name != "Chill" || fs[1].Name != "Metal" || len(fs[0].Items) != 2 ||
		fs[0].Items[0].Track.Key != "yt:1" || fs[0].Items[1].Track.Key != "yt:2" || fs[1].Items == nil {
		t.Fatalf("%+v %v", fs, err)
	}
	if err := s.RemoveFolderItem(ctx, "b", chill, fs[0].Items[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("remove from foreign folder: %v", err)
	}
	if err := s.RemoveFolderItem(ctx, "a", chill, fs[0].Items[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteFolder(ctx, "b", chill); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete foreign folder: %v", err)
	}
	// a saved track cannot be deleted, a deleted folder takes its items along
	if _, err := s.db.ExecContext(ctx, `DELETE FROM tracks WHERE key = 'yt:2'`); err == nil {
		t.Fatal("saved track deleted")
	}
	if err := s.DeleteFolder(ctx, "a", chill); err != nil {
		t.Fatal(err)
	}
	var n int
	s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM folder_items`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d orphan items", n)
	}
}

// Migration 4 rebuilds tracks, which queue_items, folder_items and plays reference.
func TestMigrate4KeepsReferences(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	ms, _ := migrations("sqlite")
	for _, m := range append(ms[:3:3], `PRAGMA user_version = 3;
		INSERT INTO users VALUES ('a', 'A', NULL, 0, 1, 1, 0);
		INSERT INTO tracks VALUES ('yt:1', 'yt', '1', 'u', 'T', NULL, 60, NULL, 1);
		INSERT INTO queue_items VALUES (1, 'a', 'yt:1', 1, 1);
		INSERT INTO folders VALUES (1, 'a', 'F', 1, 1);
		INSERT INTO folder_items VALUES (1, 1, 'yt:1', 1, 1);
		INSERT INTO plays VALUES ('p', 'yt:1', 'a', 1, NULL, NULL);`) {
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
	if q, err := s.QueueOf(ctx, 1, "a"); err != nil || len(q) != 1 || q[0].Track.Title != "T" {
		t.Fatalf("queue %+v %v", q, err)
	}
	if rows, err := s.db.Query("PRAGMA foreign_key_check"); err != nil || rows.Next() {
		t.Fatalf("foreign key violations after migration (%v)", err)
	}
	gain := -4.5
	nd := Track{Key: "nd:x", Source: "nd", SourceID: "x", CanonicalURL: "u", Title: "N", DurationS: 1, CoverID: "mf-x", GainDB: &gain}
	if err := s.UpsertTrack(ctx, nd); err != nil {
		t.Fatal(err)
	}
	got, err := s.Track(ctx, "nd:x")
	if err != nil || got.GainDB == nil || *got.GainDB != gain {
		t.Fatalf("%+v %v", got, err)
	}
	if got.GainDB = nd.GainDB; got != nd {
		t.Fatalf("%+v", got)
	}
}

func TestRebind(t *testing.T) {
	for in, want := range map[string]string{
		`SELECT 1`:                            `SELECT 1`,
		`a = ? AND b IN (?, ?)`:               `a = $1 AND b IN ($2, $3)`,
		`x LIKE 'a?%' AND y = ?`:              `x LIKE 'a?%' AND y = $1`,
		`x = 'it''s ?' AND y = ? AND z = '?'`: `x = 'it''s ?' AND y = $1 AND z = '?'`,
		`(? = '' OR role = ?)`:                `($1 = '' OR role = $2)`,
	} {
		if got := rebind(in); got != want {
			t.Errorf("rebind(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPostgresMigrateAndBackup(t *testing.T) {
	u := storetest.PostgresURL(t)
	if u == "" {
		t.Skip("TEUBBY_TEST_DATABASE_URL not set")
	}
	s, err := OpenPostgres(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadRoom(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if r, err := s.CreateRoom(ctx, "bb", "B", 1); err != nil || r.ID != 2 { // the identity starts after the seeded room 1
		t.Fatalf("%+v %v", r, err)
	}
	if err := s.Backup(ctx, filepath.Join(t.TempDir(), "x.db")); !errors.Is(err, ErrPostgresBackup) {
		t.Fatalf("backup on Postgres: %v", err)
	}
	if _, err := s.db.Exec(`INSERT INTO schema_migrations (version) VALUES (99)`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := OpenPostgres(ctx, u); err == nil {
		t.Fatal("future schema accepted")
	}
}
