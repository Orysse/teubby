package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"teubby/internal/room"
	"teubby/internal/store"
)

func TestAchievements(t *testing.T) {
	h, sess := newHandler(t)
	ctx, st := context.Background(), sess.Store
	for _, u := range []string{"u", "v", "out"} {
		st.UpsertUser(ctx, store.User{Sub: u, Name: "N" + u}, 1)
	}
	st.AddMember(ctx, 1, "u", 1)
	st.AddMember(ctx, 1, "v", 1)
	st.UpsertTrack(ctx, store.Track{Key: "yt:1", Source: "yt", SourceID: "1", CanonicalURL: "u", Title: "t", DurationS: 60})
	now := time.Now()
	play := func(id, sub, reason string, at time.Time) {
		t.Helper()
		if err := st.InsertPlay(ctx, 1, id, "yt:1", sub, at.Unix()); err != nil {
			t.Fatal(err)
		}
		if err := st.EndPlay(ctx, id, reason, at.Unix()+60); err != nil {
			t.Fatal(err)
		}
	}
	play("1", "u", "eof", now)
	play("2", "u", "voted", now)
	play("3", "u", "skipped", now)
	play("4", "v", "eof", now)
	play("5", "u", "eof", now.AddDate(0, 0, -32)) // an earlier month
	for i, want := range []bool{true, false} {
		if isNew, err := st.Unlock(ctx, "u", "first", 42); err != nil || isNew != want {
			t.Fatalf("unlock %d: %v %v", i, isNew, err)
		}
	}
	if isNew, err := st.Unlock(ctx, "gone", "first", 42); err != nil || isNew {
		t.Fatalf("unlock for a deleted user: %v %v", isNew, err)
	}

	for _, want := range []int64{60, 120} {
		if xp, err := st.AddXP(ctx, "u", 60); err != nil || xp != want {
			t.Fatalf("AddXP: %d %v, want %d", xp, err, want)
		}
	}
	if xp, err := st.AddXP(ctx, "gone", 60); err != nil || xp != 0 {
		t.Fatalf("XP for a deleted user: %d %v", xp, err)
	}

	uc, _ := sess.NewUser(ctx, "u")
	w := get(h, "/api/achievements?room=default", uc)
	var body struct {
		Level        levelView
		Achievements []achievementView
		Leaderboard  []scoreView
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); w.Code != 200 || err != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if body.Level != (levelView{2, "Pousse-bouton", 120, 100, 300}) {
		t.Errorf("level: %+v", body.Level)
	}
	if a := body.Achievements; len(a) != len(room.Achievements) || a[0].Code != "first" || a[0].UnlockedAt != 42 || a[1].UnlockedAt != 0 {
		t.Errorf("achievements: %+v", a)
	}
	if b := body.Leaderboard; len(b) != 2 || b[0] != (scoreView{"Nv", 1, 1, 0, false}) || b[1] != (scoreView{"Nu", 2, 1, 1, true}) {
		t.Errorf("leaderboard: %+v", b)
	}

	oc, _ := sess.NewUser(ctx, "out")
	if w := get(h, "/api/achievements?room=default", oc); w.Code != http.StatusNotFound {
		t.Errorf("not a member: %d", w.Code)
	}
	if w := get(h, "/api/achievements?room=default"); w.Code != http.StatusUnauthorized {
		t.Errorf("no session: %d", w.Code)
	}
}
