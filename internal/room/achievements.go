package room

import (
	"context"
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

var Achievements = []Achievement{
	{"first", "Première galette", "Un morceau joué en entier.", func(ps []store.FinishedPlay) bool { return played(ps) >= 1 }},
	{"resident", "Résident", "100 morceaux joués en entier en trois mois.", func(ps []store.FinishedPlay) bool { return played(ps) >= 100 }},
	{"tomato", "Tomate", "Un morceau viré par le vote.", func(ps []store.FinishedPlay) bool { return played(ps) < len(ps) }},
	{"non_grata", "Persona non grata", "Trois morceaux virés d'affilée.", func(ps []store.FinishedPlay) bool { return len(ps) >= 3 && played(ps[:3]) == 0 }},
	{"untouchable", "Intouchable", "20 morceaux d'affilée sans être viré.", func(ps []store.FinishedPlay) bool { return len(ps) >= 20 && played(ps[:20]) == 20 }},
	{"after", "After", "Un morceau lancé entre 4 h et 6 h, joué en entier.", func(ps []store.FinishedPlay) bool {
		return anyPlayed(ps, func(p store.FinishedPlay) bool {
			h := time.Unix(p.StartedAt, 0).Hour() // local time: TZ
			return h == 4 || h == 5
		})
	}},
	{"broken_record", "Disque rayé", "Le même morceau trois fois en 24 h.", func(ps []store.FinishedPlay) bool {
		n := 0
		for _, p := range ps {
			if !p.Voted && p.TrackKey == ps[0].TrackKey && ps[0].StartedAt-p.StartedAt < 24*3600 {
				n++
			}
		}
		return n >= 3
	}},
	{"marathon", "Marathon", "Un morceau de plus de 20 minutes joué en entier.", func(ps []store.FinishedPlay) bool {
		return anyPlayed(ps, func(p store.FinishedPlay) bool { return p.DurationS > 20*60 })
	}},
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

// award unlocks what sub's last finished play earned and tells the room.
// Failures are only logged: achievements never hold up the music.
func (r *Room) award(sub string) {
	if r.cfg.Policy.AchievementsOff {
		return
	}
	ctx, now := context.Background(), r.clock.Now()
	ps, err := r.st.FinishedPlays(ctx, sub, now.Add(-playsWindow).Unix(), playsLimit)
	if err != nil {
		slog.Error("room: achievements", "sub", sub, "err", err)
		return
	}
	if len(ps) == 0 {
		return
	}
	for _, a := range Achievements {
		if !a.earned(ps) {
			continue
		}
		isNew, err := r.st.Unlock(ctx, sub, a.Code, now.Unix())
		if err != nil {
			slog.Error("room: achievements", "sub", sub, "code", a.Code, "err", err)
			return
		}
		if isNew {
			slog.Info("achievement", "sub", sub, "code", a.Code)
			r.hub.NotifyRoom(Notice{"info", "achievement", r.names[sub] + " débloque « " + a.Title + " »"})
		}
	}
}
