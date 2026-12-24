package httpapi

import (
	"log/slog"
	"net/http"
	"slices"
	"time"

	"teubby/internal/auth"
	"teubby/internal/room"
	"teubby/internal/store"
)

type achievementView struct {
	Code        string `json:"code"`
	Title       string `json:"title"`
	Description string `json:"description"`
	UnlockedAt  int64  `json:"unlocked_at"` // 0: locked
}

type scoreView struct {
	Name   string `json:"name"`
	Level  int    `json:"level"`
	Played int    `json:"played"`
	Voted  int    `json:"voted"`
	Me     bool   `json:"me"`
}

type levelView struct {
	Level int    `json:"level"`
	Title string `json:"title"`
	XP    int64  `json:"xp"`
	From  int64  `json:"from"` // XP where this level starts
	Next  int64  `json:"next"` // XP where the next one starts
}

// listAchievements is GET /api/achievements?room=<slug> (RequireUser): my level,
// my achievements and this month's leaderboard of a room I may open.
func listAchievements(w http.ResponseWriter, r *http.Request, d Deps) {
	ctx, sub, slug := r.Context(), auth.SessionFrom(r.Context()).UserSub, r.URL.Query().Get("room")
	unavailable := func(err error) {
		slog.Error("api achievements", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable"})
	}
	rooms, err := d.Hub.RoomsFor(ctx, sub)
	if err != nil {
		unavailable(err)
		return
	}
	if !slices.ContainsFunc(rooms, func(u store.UserRoom) bool { return u.Slug == slug }) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "room_not_found"})
		return
	}
	unlocked, err := d.Store.Achievements(ctx, sub)
	if err != nil {
		unavailable(err)
		return
	}
	xp, err := d.Store.XP(ctx, sub)
	if err != nil {
		unavailable(err)
		return
	}
	now := d.Sessions.Now()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	scores, err := d.Store.Leaderboard(ctx, slug, month.Unix(), 10)
	if err != nil {
		unavailable(err)
		return
	}
	mine, board := []achievementView{}, []scoreView{}
	for _, a := range room.Achievements {
		mine = append(mine, achievementView{a.Code, a.Title, a.Description, unlocked[a.Code]})
	}
	for _, s := range scores {
		board = append(board, scoreView{s.Name, room.Level(s.XP), s.Played, s.Voted, s.Sub == sub})
	}
	l := room.Level(xp)
	level := levelView{l, room.LevelTitle(l), xp, room.LevelFloor(l), room.LevelFloor(l + 1)}
	writeJSON(w, http.StatusOK, map[string]any{"level": level, "achievements": mine, "leaderboard": board})
}
