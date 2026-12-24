package store

import "testing"

// The XP migration credits what users already did.
func TestXPBackfill(t *testing.T) {
	s := open(t)
	seed(t, s)
	if err := s.UpsertUser(ctx, User{Sub: "b", Name: "B"}, 1); err != nil {
		t.Fatal(err)
	}
	for id, reason := range map[string]string{"1": "eof", "2": "eof", "3": "voted", "4": "skipped"} {
		if err := s.InsertPlay(ctx, 1, id, "yt:1", "a", 10); err != nil {
			t.Fatal(err)
		}
		if err := s.EndPlay(ctx, id, reason, 20); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.InsertPlay(ctx, 1, "5", "yt:1", "deleted", 10); err != nil {
		t.Fatal(err)
	}
	if err := s.EndPlay(ctx, "5", "eof", 20); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Unlock(ctx, "a", "first", 20); err != nil {
		t.Fatal(err)
	}

	engine, n := "sqlite", 10
	if s.pg {
		engine, n = "postgres", 4
	}
	ms, err := migrations(engine)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE user_xp`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(ms[n-1]); err != nil {
		t.Fatal(err)
	}
	for sub, want := range map[string]int64{"a": 70, "b": 0, "deleted": 0} {
		if xp, err := s.XP(ctx, sub); err != nil || xp != want {
			t.Errorf("%s: %d XP %v, want %d", sub, xp, err, want)
		}
	}
}
