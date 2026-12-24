package room

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"teubby/internal/store"
)

// Achievement is one entry of the catalogue. Title and Description are the
// French source text, translated by the front. Codes are stored: never rename one.
type Achievement struct {
	Code, Title, Description string
	earned                   func(ps []store.FinishedPlay) bool // most recent first, never empty
}

// playsWindow and playsLimit bound what the rules look at: plays are purged
// after TEUBBY_PLAYS_RETENTION (90 days by default) anyway.
const (
	playsWindow = 90 * 24 * time.Hour
	playsLimit  = 500
)

type plays = []store.FinishedPlay

var Achievements = []Achievement{
	// How much
	{"first", "Première galette", "Un morceau joué en entier.", atLeast(1)},
	{"regular", "Habitué", "10 morceaux joués en entier en trois mois.", atLeast(10)},
	{"resident", "Résident", "100 morceaux joués en entier en trois mois.", atLeast(100)},
	{"furniture", "Fait partie des meubles", "300 morceaux joués en entier en trois mois.", atLeast(300)},
	{"digger", "Fouineur", "50 morceaux différents joués en entier en trois mois.", func(ps plays) bool {
		keys := map[string]bool{}
		for _, p := range ps {
			if !p.Voted {
				keys[p.TrackKey] = true
			}
		}
		return len(keys) >= 50
	}},
	{"five_days", "Assidu", "Au moins un morceau joué en entier cinq jours de suite.", days(5)},
	{"ten_days", "Sans vie sociale", "Au moins un morceau joué en entier dix jours de suite.", days(10)},
	// The vote
	{"tomato", "Tomate", "Un morceau viré par le vote.", func(ps plays) bool { return played(ps) < len(ps) }},
	{"ketchup", "Ketchup", "10 morceaux virés par le vote en trois mois.", func(ps plays) bool { return len(ps)-played(ps) >= 10 }},
	{"non_grata", "Persona non grata", "Trois morceaux virés d'affilée.", func(ps plays) bool { return len(ps) >= 3 && played(ps[:3]) == 0 }},
	{"redemption", "Rédemption", "Un morceau joué en entier juste après trois virés d'affilée.", func(ps plays) bool {
		return len(ps) >= 4 && !ps[0].Voted && played(ps[1:4]) == 0
	}},
	{"stubborn", "Têtu", "Le même morceau viré deux fois.", func(ps plays) bool { return ps[0].Voted && same(ps, true) >= 2 }},
	{"told_you", "Je vous l'avais dit", "Un morceau joué en entier après avoir déjà été viré.", func(ps plays) bool { return !ps[0].Voted && same(ps, true) >= 1 }},
	{"untouchable", "Intouchable", "20 morceaux d'affilée sans être viré.", func(ps plays) bool { return len(ps) >= 20 && played(ps[:20]) == 20 }},
	// When it started (local time: TZ)
	{"coffee", "Café croissant", "Un morceau lancé entre 6 h et 8 h, joué en entier.", hours(6, 8)},
	{"lunch", "Pause déj", "Un morceau lancé entre 12 h et 14 h, joué en entier.", hours(12, 14)},
	{"midnight", "Minuit passé", "Un morceau lancé entre minuit et 1 h, joué en entier.", hours(0, 1)},
	{"after", "After", "Un morceau lancé entre 4 h et 6 h, joué en entier.", hours(4, 6)},
	{"friday", "Vendredi soir", "Un morceau lancé un vendredi après 18 h, joué en entier.", when(func(t time.Time) bool { return t.Weekday() == time.Friday && t.Hour() >= 18 })},
	{"sunday", "Messe du dimanche", "Un morceau lancé un dimanche avant midi, joué en entier.", when(func(t time.Time) bool { return t.Weekday() == time.Sunday && t.Hour() < 12 })},
	{"christmas", "Sous le sapin", "Un morceau lancé un 24 ou un 25 décembre, joué en entier.", when(func(t time.Time) bool { return t.Month() == time.December && (t.Day() == 24 || t.Day() == 25) })},
	// Which track
	{"broken_record", "Disque rayé", "Le même morceau trois fois en 24 h.", func(ps plays) bool {
		day := ps
		for i, p := range ps {
			if ps[0].StartedAt-p.StartedAt >= 24*3600 {
				day = ps[:i]
				break
			}
		}
		return !ps[0].Voted && same(day, false) >= 3
	}},
	{"obsession", "Obsession", "Le même morceau 10 fois en trois mois.", func(ps plays) bool { return !ps[0].Voted && same(ps, false) >= 10 }},
	{"interlude", "Interlude", "Un morceau de moins d'une minute joué en entier.", lasting(func(s int) bool { return s > 0 && s < 60 })},
	{"marathon", "Marathon", "Un morceau de plus de 20 minutes joué en entier.", lasting(func(s int) bool { return s > 20*60 })},
	{"hostage", "Prise d'otage", "Un morceau de plus d'une heure joué en entier.", lasting(func(s int) bool { return s > 3600 })},
	{"eclectic", "Éclectique", "Un morceau de YouTube, un de SoundCloud et un de Navidrome joués en entier.", func(ps plays) bool {
		return from(ps, "yt") >= 1 && from(ps, "sc") >= 1 && from(ps, "nd") >= 1
	}},
	{"audiophile", "Audiophile", "20 morceaux de Navidrome joués en entier en trois mois.", func(ps plays) bool { return from(ps, "nd") >= 20 }},
}

func atLeast(n int) func(plays) bool { return func(ps plays) bool { return played(ps) >= n } }

func lasting(ok func(seconds int) bool) func(plays) bool {
	return func(ps plays) bool { return anyPlayed(ps, func(p store.FinishedPlay) bool { return ok(p.DurationS) }) }
}

func when(ok func(time.Time) bool) func(plays) bool {
	return func(ps plays) bool {
		return anyPlayed(ps, func(p store.FinishedPlay) bool { return ok(time.Unix(p.StartedAt, 0)) })
	}
}

// hours: started from from:00 to just before to:00.
func hours(from, to int) func(plays) bool {
	return when(func(t time.Time) bool { return t.Hour() >= from && t.Hour() < to })
}

// days: played on the n calendar days ending with the last one played.
func days(n int) func(plays) bool {
	return func(ps plays) bool {
		run := 0
		var expect time.Time // noon, so that DST changes never move the date
		for _, p := range ps {
			if p.Voted {
				continue
			}
			t := time.Unix(p.StartedAt, 0)
			day := time.Date(t.Year(), t.Month(), t.Day(), 12, 0, 0, 0, time.Local)
			switch {
			case run == 0 || day.Equal(expect):
				run++
				expect = day.AddDate(0, 0, -1)
			case day.Before(expect):
				return false
			}
			if run >= n {
				return true
			}
		}
		return false
	}
}

// same counts the plays of the last track, voted out or not.
func same(ps plays, voted bool) int {
	n := 0
	for _, p := range ps {
		if p.TrackKey == ps[0].TrackKey && p.Voted == voted {
			n++
		}
	}
	return n
}

func from(ps plays, source string) int {
	n := 0
	for _, p := range ps {
		if !p.Voted && p.Source == source {
			n++
		}
	}
	return n
}

func anyPlayed(ps []store.FinishedPlay, ok func(store.FinishedPlay) bool) bool {
	for _, p := range ps {
		if !p.Voted && ok(p) {
			return true
		}
	}
	return false
}

func played(ps []store.FinishedPlay) int {
	n := 0
	for _, p := range ps {
		if !p.Voted {
			n++
		}
	}
	return n
}

// award gives sub the XP and achievements their last finished play earned and
// tells the room. Failures are only logged: this never holds up the music.
func (r *Room) award(sub string) {
	if r.cfg.Policy.AchievementsOff {
		return
	}
	ctx, now := context.Background(), r.clock.Now()
	fail := func(err error) { slog.Error("room: achievements", "sub", sub, "err", err) }
	ps, err := r.st.FinishedPlays(ctx, sub, now.Add(-playsWindow).Unix(), playsLimit)
	if err != nil {
		fail(err)
		return
	}
	if len(ps) == 0 {
		return
	}
	had, err := r.st.Achievements(ctx, sub)
	if err != nil {
		fail(err)
		return
	}
	var earned []Achievement
	for _, a := range Achievements {
		if had[a.Code] == 0 && a.earned(ps) {
			earned = append(earned, a)
		}
	}
	gain := int64(len(earned)) * xpAchievement
	if !ps[0].Voted {
		gain += xpTrack
	}
	if gain == 0 {
		return
	}
	var total int64
	err = r.st.WithTx(ctx, func(tx *store.Store) error {
		for _, a := range earned {
			if _, err := tx.Unlock(ctx, sub, a.Code, now.Unix()); err != nil {
				return err
			}
		}
		var err error
		total, err = tx.AddXP(ctx, sub, gain)
		return err
	})
	if err != nil {
		fail(err)
		return
	}
	if total == 0 { // account deleted meanwhile
		return
	}
	for _, a := range earned {
		slog.Info("achievement", "sub", sub, "code", a.Code)
	}
	name := r.names[sub]
	if len(earned) > 2 { // past plays count: do not flood the room
		r.hub.NotifyRoom(Notice{"info", "achievements", fmt.Sprintf("%s débloque %d succès d'un coup", name, len(earned))})
	} else {
		for _, a := range earned {
			r.hub.NotifyRoom(Notice{"info", "achievement", name + " débloque « " + a.Title + " »"})
		}
	}
	if l := Level(total); l > Level(total-gain) {
		slog.Info("level up", "sub", sub, "level", l)
		r.hub.NotifyRoom(Notice{"info", "level_up", fmt.Sprintf("%s passe niveau %d : %s", name, l, LevelTitle(l))})
	}
}
