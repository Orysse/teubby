package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"teubby/internal/auth"
	"teubby/internal/config"
	"teubby/internal/room"
	"teubby/internal/store"
	"teubby/internal/store/storetest"
	"teubby/internal/track"
	"teubby/internal/track/ndtest"
	"teubby/internal/ws"
)

type ndEnv struct {
	h          http.Handler
	hub        *ws.Hub
	st         *store.Store
	sess       *auth.Sessions
	user, play *http.Cookie
}

func newNDEnv(t *testing.T, enabled bool) ndEnv {
	ctx := context.Background()
	st, err := store.Connect(ctx, storetest.PostgresURL(t), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := config.Config{PublicOrigin: "https://teubby.example", PublicHost: "teubby.example"}
	sess := &auth.Sessions{Store: st, Cfg: cfg, Now: time.Now}
	hub := ws.NewHub(cfg, st, sess, nil)
	if enabled {
		hub.ND = track.NewNavidrome(ndtest.New(t).URL, ndtest.User, ndtest.Password)
	}
	for _, id := range []string{"song1", "html1"} {
		st.UpsertTrack(ctx, store.Track{Key: "nd:" + id, Source: "nd", SourceID: id, CanonicalURL: "u", Title: id, DurationS: 1, CoverID: "mf-" + id})
	}
	st.UpsertUser(ctx, store.User{Sub: "u", Name: "U"}, 1)
	uc, _ := sess.NewUser(ctx, "u")
	pid, _, _ := auth.CreatePlayer(ctx, st, "salle", 1, time.Now())
	pc, _ := sess.NewPlayer(ctx, pid)
	// The stream endpoint reads the current track from the hub's last snapshot.
	hub.Publish(1, room.Snapshot{Now: &room.NowPlaying{Track: store.Track{Source: "nd", SourceID: "song1"}}})
	return ndEnv{New(Deps{Cfg: cfg, Store: st, Sessions: sess, PlayerLogin: &auth.PlayerLogin{Sessions: sess, Limiter: auth.NewLimiter()}, Hub: hub}), hub, st, sess, uc, pc}
}

func TestNDStream(t *testing.T) {
	e := newNDEnv(t, true)
	if w := get(e.h, "/api/nd/stream/song1"); w.Code != http.StatusUnauthorized {
		t.Errorf("no session: %d", w.Code)
	}
	if w := get(e.h, "/api/nd/stream/song1", e.user); w.Code != http.StatusUnauthorized {
		t.Errorf("user session: %d", w.Code)
	}
	for _, id := range []string{"html1", "nocover", "..%2Fx"} { // known songs, but not the current play
		if w := get(e.h, "/api/nd/stream/"+id, e.play); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", id, w.Code)
		}
	}
	w := get(e.h, "/api/nd/stream/song1", e.play)
	if w.Code != 200 || w.Body.String() != ndtest.Audio || w.Header().Get("Content-Type") != "audio/mpeg" ||
		w.Header().Get("Accept-Ranges") != "bytes" || w.Header().Get("X-Upstream-Secret") != "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %q %v", w.Code, w.Body, w.Header())
	}
	r := withCookie(e.play)
	r.URL.Path = "/api/nd/stream/song1"
	r.Header.Set("Range", "bytes=4-7")
	rw := httptest.NewRecorder()
	e.h.ServeHTTP(rw, r)
	if rw.Code != http.StatusPartialContent || rw.Body.String() != "4567" || rw.Header().Get("Content-Range") != "bytes 4-7/20" ||
		rw.Header().Get("Content-Length") != "4" {
		t.Fatalf("range: %d %q %v", rw.Code, rw.Body, rw.Header())
	}
	// The player of another room cannot stream this room's track, and vice versa.
	ctx := context.Background()
	r2, err := e.st.CreateRoom(ctx, "bb", "B", 1)
	if err != nil {
		t.Fatal(err)
	}
	p2, _, _ := auth.CreatePlayer(ctx, e.st, "kiosk-b", r2.ID, time.Now())
	c2, _ := e.sess.NewPlayer(ctx, p2)
	if w := get(e.h, "/api/nd/stream/song1", c2); w.Code != http.StatusNotFound {
		t.Errorf("other room's player: %d", w.Code)
	}
	e.hub.Publish(r2.ID, room.Snapshot{Now: &room.NowPlaying{Track: store.Track{Source: "nd", SourceID: "html1"}}})
	if w := get(e.h, "/api/nd/stream/html1", e.play); w.Code != http.StatusNotFound {
		t.Errorf("room 2's track from room 1's player: %d", w.Code)
	}
	if w := get(e.h, "/api/nd/stream/html1", c2); w.Code == http.StatusNotFound || w.Code == http.StatusUnauthorized {
		t.Errorf("own room's track: %d", w.Code)
	}
	// Once something else plays, the song is no longer streamable.
	e.hub.Publish(1, room.Snapshot{Now: &room.NowPlaying{Track: store.Track{Source: "yt", SourceID: "song1"}}})
	if w := get(e.h, "/api/nd/stream/song1", e.play); w.Code != http.StatusNotFound {
		t.Errorf("after change: %d", w.Code)
	}
}

func TestNDCover(t *testing.T) {
	e := newNDEnv(t, true)
	if w := get(e.h, "/api/nd/cover/song1"); w.Code != http.StatusUnauthorized {
		t.Errorf("no session: %d", w.Code)
	}
	for _, c := range []*http.Cookie{e.user, e.play} {
		w := get(e.h, "/api/nd/cover/song1", c)
		if w.Code != 200 || w.Body.String() != "JPEG" || w.Header().Get("Content-Type") != "image/jpeg" || w.Header().Get("Cache-Control") != "private, max-age=86400" {
			t.Fatalf("%d %q %v", w.Code, w.Body, w.Header())
		}
	}
	if w := get(e.h, "/api/nd/cover/nocover", e.user); w.Code != http.StatusNotFound { // exists upstream, unknown here
		t.Errorf("unknown id: %d", w.Code)
	}
	if w := get(e.h, "/api/nd/cover/html1", e.user); w.Code != http.StatusBadGateway {
		t.Errorf("non-image: %d", w.Code)
	}
}

func TestNDDisabled(t *testing.T) {
	e := newNDEnv(t, false)
	if w := get(e.h, "/api/nd/stream/song1", e.play); w.Code != http.StatusNotFound {
		t.Errorf("stream: %d", w.Code)
	}
	if w := get(e.h, "/api/nd/cover/song1", e.user); w.Code != http.StatusNotFound {
		t.Errorf("cover: %d", w.Code)
	}
}
