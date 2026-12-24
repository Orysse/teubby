package room

import (
	"context"
	"strconv"
	"testing"
	"time"

	"teubby/internal/store"
)

func TestAchievementRules(t *testing.T) {
	noon := time.Date(2026, 5, 4, 12, 0, 0, 0, time.Local).Unix()
	// plays, most recent first, 10 minutes apart: '.' played, 'x' voted out.
	seq := func(s string) []store.FinishedPlay {
		var ps []store.FinishedPlay
		for i, c := range s {
			ps = append(ps, store.FinishedPlay{TrackKey: strconv.Itoa(i), StartedAt: noon - int64(i)*600, DurationS: 100, Voted: c == 'x'})
		}
		return ps
	}
	with := func(ps []store.FinishedPlay, f func(ps []store.FinishedPlay)) []store.FinishedPlay { f(ps); return ps }
	at := func(h int) []store.FinishedPlay {
		return with(seq("."), func(ps []store.FinishedPlay) { ps[0].StartedAt = time.Date(2026, 5, 4, h, 30, 0, 0, time.Local).Unix() })
	}
	same := func(gap int64) []store.FinishedPlay {
		return with(seq("..."), func(ps []store.FinishedPlay) {
			for i := range ps {
				ps[i].TrackKey, ps[i].StartedAt = "k", noon-int64(i)*gap
			}
		})
	}
	long := func(s string, d int) []store.FinishedPlay {
		return with(seq(s), func(ps []store.FinishedPlay) { ps[0].DurationS = d })
	}
	twenty := "...................."
	hundred := twenty + twenty + twenty + twenty + twenty
	for _, c := range []struct {
		code string
		ps   []store.FinishedPlay
		want bool
	}{
		{"first", seq("."), true}, {"first", seq("x"), false},
		{"resident", seq("x" + hundred), true}, {"resident", seq(hundred[1:] + "x"), false},
		{"tomato", seq("x"), true}, {"tomato", seq("."), false},
		{"non_grata", seq("xxx"), true}, {"non_grata", seq("xx"), false}, {"non_grata", seq("x.xx"), false},
		{"untouchable", seq(twenty + "x"), true}, {"untouchable", seq(twenty[1:]), false}, {"untouchable", seq("x" + twenty), false},
		{"after", at(3), false}, {"after", at(4), true}, {"after", at(5), true}, {"after", at(6), false},
		{"broken_record", same(3600), true}, {"broken_record", same(12 * 3600), false}, {"broken_record", seq("..."), false},
		{"marathon", long(".", 1201), true}, {"marathon", long(".", 1200), false}, {"marathon", long("x", 1201), false},
	} {
		for _, a := range Achievements {
			if a.Code == c.code && a.earned(c.ps) != c.want {
				t.Errorf("%s on %d plays: want %v", c.code, len(c.ps), c.want)
			}
		}
	}
}

func TestAward(t *testing.T) {
	e := newEnv(t)
	e.connect("A", "B")
	e.playerUp()
	e.add("A", "a1", "a2", "a3")
	e.finish()
	unlocked := func() map[string]int64 {
		t.Helper()
		m, err := e.st.Achievements(context.Background(), "A")
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	if m := unlocked(); len(m) != 1 || m["first"] == 0 || !e.hub.hasNotice("room", "achievement") {
		t.Fatalf("after one track: %v", m)
	}
	// A manual skip earns nothing; the same achievement is announced once.
	e.must(Skip{Sub: "A", PlayID: e.nowPlaying().PlayID})
	e.finish()
	if m := unlocked(); len(m) != 1 {
		t.Fatalf("after a skip: %v", m)
	}
	n := 0
	for _, s := range e.hub.notices {
		if s.Code == "achievement" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d achievement notices, want 1", n)
	}

	e.cfg.Policy.AchievementsOff = true
	e.start()
	e.connect("B")
	e.playerUp()
	e.add("B", "b1")
	e.finish()
	if m, err := e.st.Achievements(context.Background(), "B"); err != nil || len(m) != 0 {
		t.Fatalf("turned off: %v %v", m, err)
	}
}
