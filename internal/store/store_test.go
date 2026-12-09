package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

var ctx = context.Background()

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "t.db"))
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
	if _, err := s.LoadRoom(ctx); err != nil {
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
		if _, err := s.AddQueueItem(ctx, "a", k, 1); err != nil {
			t.Fatal(err)
		}
	}
	it, err := s.PopQueueItem(ctx, "a")
	if err != nil || it.Track.Key != "yt:1" {
		t.Fatalf("pop = %+v %v", it, err)
	}
	if _, err := s.PushFrontQueueItem(ctx, "a", "yt:3", 1); err != nil {
		t.Fatal(err)
	}
	q, err := s.QueueOf(ctx, "a")
	if err != nil || len(q) != 2 || q[0].Track.Key != "yt:3" || q[1].Track.Key != "yt:2" {
		t.Fatalf("queue = %+v %v", q, err)
	}
	if _, err := s.PopQueueItem(ctx, "nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("pop empty: %v", err)
	}
}

func TestTxRollback(t *testing.T) {
	s := open(t)
	seed(t, s)
	boom := errors.New("boom")
	err := s.WithTx(ctx, func(tx *Store) error {
		if _, err := tx.AddQueueItem(ctx, "a", "yt:1", 1); err != nil {
			return err
		}
		if err := tx.SetRotation(ctx, []string{"a"}); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	q, _ := s.QueueOf(ctx, "a")
	rot, _ := s.Rotation(ctx)
	if len(q) != 0 || len(rot) != 0 {
		t.Fatalf("rollback failed: queue=%v rotation=%v", q, rot)
	}
}

func TestPlayersRevoke(t *testing.T) {
	s := open(t)
	id, err := s.CreatePlayer(ctx, "salle", []byte("tok"), 1)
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
	s := open(t)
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
