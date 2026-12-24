package room

import (
	"context"
	"strconv"
	"strings"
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
	on := func(month time.Month, day, h int) []store.FinishedPlay {
		return with(seq("."), func(ps []store.FinishedPlay) {
			ps[0].StartedAt = time.Date(2026, month, day, h, 30, 0, 0, time.Local).Unix()
		})
	}
	at := func(h int) []store.FinishedPlay { return on(5, 4, h) } // a Monday
	// one play per listed day, counted back from a day after both DST changes
	daily := func(back ...int) []store.FinishedPlay {
		return with(seq(strings.Repeat(".", len(back))), func(ps []store.FinishedPlay) {
			for i, d := range back {
				ps[i].StartedAt = time.Date(2026, 4, 2-d, 23, 30, 0, 0, time.Local).Unix()
			}
		})
	}
	oneTrack := func(s string) []store.FinishedPlay {
		return with(seq(s), func(ps []store.FinishedPlay) {
			for i := range ps {
				ps[i].TrackKey = "k"
			}
		})
	}
	src := func(names ...string) []store.FinishedPlay {
		return with(seq(strings.Repeat(".", len(names))), func(ps []store.FinishedPlay) {
			for i, n := range names {
				ps[i].Source = n
			}
		})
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
	tested := map[string]bool{}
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
		{"regular", seq(twenty[:10]), true}, {"regular", seq(twenty[:9]), false},
		{"furniture", seq(hundred + hundred + hundred), true}, {"furniture", seq(hundred + hundred), false},
		{"digger", seq(hundred[:50]), true}, {"digger", seq(hundred[:49]), false}, {"digger", oneTrack(hundred), false},
		{"five_days", daily(0, 1, 1, 2, 3, 4), true}, {"five_days", daily(0, 1, 2, 3), false}, {"five_days", daily(0, 1, 2, 4, 5, 6), false},
		{"ten_days", daily(0, 1, 2, 3, 4, 5, 6, 7, 8, 9), true}, {"ten_days", daily(0, 1, 2, 3, 4, 5, 6, 7, 8), false},
		{"ketchup", seq("xxxxx.xxxxx"), true}, {"ketchup", seq("xxxxxxxxx."), false},
		{"redemption", seq(".xxx"), true}, {"redemption", seq(".xx"), false}, {"redemption", seq(".xx.x"), false}, {"redemption", seq("xxxx"), false},
		{"stubborn", oneTrack("x.x"), true}, {"stubborn", seq("xx"), false},
		{"told_you", oneTrack(".x"), true}, {"told_you", oneTrack("x."), false}, {"told_you", seq(".x"), false},
		{"coffee", at(6), true}, {"coffee", at(8), false}, {"lunch", at(13), true}, {"lunch", at(14), false},
		{"midnight", at(0), true}, {"midnight", at(1), false},
		{"friday", on(5, 8, 18), true}, {"friday", on(5, 8, 17), false}, {"friday", on(5, 7, 20), false},
		{"sunday", on(5, 10, 11), true}, {"sunday", on(5, 10, 12), false},
		{"christmas", on(12, 24, 9), true}, {"christmas", on(12, 26, 9), false}, {"christmas", on(11, 25, 9), false},
		{"obsession", oneTrack(twenty[:10]), true}, {"obsession", oneTrack(twenty[:9]), false},
		{"interlude", long(".", 59), true}, {"interlude", long(".", 60), false}, {"interlude", long(".", 0), false},
		{"hostage", long(".", 3601), true}, {"hostage", long(".", 3600), false},
		{"eclectic", src("yt", "sc", "nd"), true}, {"eclectic", src("yt", "sc"), false},
		{"audiophile", src(strings.Fields(strings.Repeat("nd ", 20))...), true}, {"audiophile", src(strings.Fields(strings.Repeat("nd ", 19))...), false},
		{"marathon", long(".", 1201), true}, {"marathon", long(".", 1200), false}, {"marathon", long("x", 1201), false},
	} {
		tested[c.code] = true
		for _, a := range Achievements {
			if a.Code == c.code && a.earned(c.ps) != c.want {
				t.Errorf("%s on %d plays: want %v", c.code, len(c.ps), c.want)
			}
		}
	}
	for _, a := range Achievements {
		if !tested[a.Code] {
			t.Errorf("%s has no test", a.Code)
		}
	}
}

func TestLevels(t *testing.T) {
	for xp, want := range map[int64]int{0: 1, 99: 1, 100: 2, 299: 2, 300: 3, 4499: 9, 4500: 10} {
		if got := Level(xp); got != want {
			t.Errorf("Level(%d) = %d, want %d", xp, got, want)
		}
	}
	for n := 1; n < 500; n++ {
		if f := LevelFloor(n); Level(f) != n || (n > 1 && Level(f-1) != n-1) {
			t.Fatalf("level %d does not start at %d", n, f)
		}
	}
	for l, want := range map[int]string{1: "Auditeur libre", 4: "Stagiaire platines", 99: "Légende vivante"} {
		if got := LevelTitle(l); got != want {
			t.Errorf("LevelTitle(%d) = %q", l, got)
		}
	}
}

func TestAward(t *testing.T) {
	e := newEnv(t)
	e.clock.t = time.Date(2026, 5, 4, 15, 0, 0, 0, time.Local) // a Monday afternoon: no time-based achievement
	e.connect("A", "B")
	e.playerUp()
	e.add("A", "a1", "a2", "a3", "a4", "a5", "a6")
	check := func(when string, xp int64, codes, notices int) {
		t.Helper()
		m, err := e.st.Achievements(context.Background(), "A")
		if err != nil {
			t.Fatal(err)
		}
		got, err := e.st.XP(context.Background(), "A")
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, s := range e.hub.notices {
			if s.Code == "achievement" {
				n++
			}
		}
		if got != xp || len(m) != codes || n != notices {
			t.Fatalf("%s: %d XP, %v, %d notices; want %d, %d, %d", when, got, m, n, xp, codes, notices)
		}
	}
	e.finish()
	check("one track", 60, 1, 1)
	e.must(Skip{Sub: "A", PlayID: e.nowPlaying().PlayID})
	check("a skip", 60, 1, 1)
	for range 3 {
		e.finish()
	}
	check("four tracks", 90, 1, 1)
	if e.hub.hasNotice("room", "level_up") {
		t.Fatal("level 2 before 100 XP")
	}
	e.finish()
	check("five tracks", 100, 1, 1)
	if !e.hub.hasNotice("room", "level_up") {
		t.Fatal("no level_up notice at 100 XP")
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
	if xp, err := e.st.XP(context.Background(), "B"); err != nil || xp != 0 {
		t.Fatalf("turned off: %d XP %v", xp, err)
	}
}
