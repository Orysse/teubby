//go:build dev

// Command teubby-dev runs Teubby on your machine for manual testing: the back,
// the pages of front/ on the same origin, a throwaway SQLite database, fake
// logins instead of OIDC and, by default, a fake player.
//
// It is compiled only with the dev build tag (go run -tags dev ./cmd/teubby-dev),
// so `go build ./...`, the Nix package and the images never contain it. It reads
// no TEUBBY_* variable, listens only on loopback and refuses to start otherwise.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/coder/websocket"

	"teubby/internal/auth"
	"teubby/internal/config"
	"teubby/internal/httpapi"
	"teubby/internal/store"
	"teubby/internal/track"
	"teubby/internal/ws"
)

// devUsers are the accounts the login page offers: one per role.
var devUsers = []struct{ Sub, Name, Role string }{
	{"dev-alice", "Alice", "admin"},
	{"dev-bob", "Bob", store.RoleManager},
	{"dev-carol", "Carol", store.RoleMember},
}

func main() {
	addr := flag.String("addr", "localhost:8090", "listen address; loopback only")
	front := flag.String("front", "front", "directory holding the pages (index.html, static/)")
	dbPath := flag.String("db", "", "SQLite file to keep between runs (default: a new temporary one)")
	ytdlp := flag.String("ytdlp", "", "yt-dlp binary: real search, metadata and YouTube/Deezer playlist imports (default: fake tracks, no network)")
	player := flag.String("player", "fake", `"fake": an in-process player that "plays" each track for -track-time; "page": print a token for /player/login`)
	trackTime := flag.Duration("track-time", 15*time.Second, "how long the fake player plays a track")
	flag.Parse()
	if err := run(*addr, *front, *dbPath, *ytdlp, *player, *trackTime); err != nil {
		fmt.Fprintln(os.Stderr, "teubby-dev:", err)
		os.Exit(1)
	}
}

func run(addr, front, dbPath, ytdlp, player string, trackTime time.Duration) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if !loopback(host) {
		return fmt.Errorf("-addr %s: teubby-dev only listens on loopback (localhost, 127.0.0.1, ::1)", addr)
	}
	if player != "fake" && player != "page" {
		return fmt.Errorf(`-player %q: want "fake" or "page"`, player)
	}
	if _, err := os.Stat(filepath.Join(front, "index.html")); err != nil {
		return fmt.Errorf("-front %s: %w (run from the repository root)", front, err)
	}
	if dbPath == "" {
		dir, err := os.MkdirTemp("", "teubby-dev-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		dbPath = filepath.Join(dir, "teubby.db")
	}

	ctx := context.Background()
	st, err := store.Connect(ctx, "", dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	origin := "http://localhost:" + port
	cfg := config.Config{PublicOrigin: origin, PublicHost: "localhost:" + port, ListenAddr: addr,
		PresenceGrace: time.Hour, StartTimeout: 45 * time.Second, StallTimeout: 30 * time.Second, FailureBreaker: 3,
		PlayerReload: 4 * time.Hour, LongTrackWarn: 600 * time.Second, MaxQueue: 500, MaxFolders: 20, MaxFolderItems: 200,
		PlaysRetention: 2160 * time.Hour, NDDefaultGainDB: -6, AdminSubs: map[string]bool{}}
	for _, u := range devUsers {
		if u.Role == "admin" {
			cfg.AdminSubs[u.Sub] = true
		}
	}
	if err := seed(ctx, st, cfg); err != nil {
		return fmt.Errorf("seed: %w", err)
	}

	sess := &auth.Sessions{Store: st, Cfg: cfg, Now: time.Now}
	var hub *ws.Hub
	if ytdlp != "" {
		// Real search, metadata and imports (YouTube, and Deezer matched through
		// MusicBrainz and YouTube); Spotify needs app credentials, so it stays off.
		res := track.NewResolver(ytdlp)
		hub = ws.NewHub(cfg, st, sess, res)
		hub.Import = &track.Importer{YT: res, MB: track.NewMusicBrainz("https://musicbrainz.org"), DZ: track.NewDeezer("https://api.deezer.com")}
	} else {
		// No network: any YouTube playlist link imports made-up tracks.
		hub = ws.NewHub(cfg, st, sess, fakeResolver{})
		hub.Import = &track.Importer{YT: fakeResolver{}}
	}
	sess.OnLogout = hub.CloseSession

	// No OIDC: /auth/login is the dev login page below, so Deps.OIDC stays nil.
	api := httpapi.New(httpapi.Deps{Cfg: cfg, Store: st, Sessions: sess, Hub: hub,
		PlayerLogin: &auth.PlayerLogin{Sessions: sess, Limiter: auth.NewLimiter(), Trusted: cfg.TrustedProxies},
		Local:       auth.NewLocal(sess, cfg.TrustedProxies)})

	bg, stop := context.WithCancel(context.Background())
	defer stop()
	if err := hub.StartRooms(bg); err != nil {
		return err
	}
	go hub.Run(bg)

	srv := &http.Server{Addr: addr, Handler: routes(front, api, sess), ReadHeaderTimeout: 10 * time.Second}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	go srv.Serve(ln)
	slog.Info("teubby-dev listening", "url", origin+"/auth/login", "db", dbPath, "resolver", map[bool]string{true: "yt-dlp", false: "fake"}[ytdlp != ""])

	switch player {
	case "fake":
		go fakePlayer(bg, st, sess, origin, trackTime)
	case "page":
		_, token, err := auth.CreatePlayer(ctx, st, "dev", 1, time.Now())
		if err != nil {
			return err
		}
		fmt.Printf("\nPlayer: open %s/player/login and paste this token:\n%s\n\n", origin, token)
		if ytdlp == "" {
			fmt.Println("Without -ytdlp the tracks are fake: the player page will fail to play them.")
		}
	}

	sig, stopSig := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
	defer stopSig()
	<-sig.Done()
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv.Shutdown(sctx)
	hub.CloseAll()
	hub.StopRooms()
	return nil
}

func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// seed adds the dev users to the default room and gives Alice a folder to queue
// or use as an active playlist. Safe to run again on a kept -db.
func seed(ctx context.Context, st *store.Store, cfg config.Config) error {
	now := time.Now().Unix()
	for _, u := range devUsers {
		if err := st.UpsertUser(ctx, store.User{Sub: u.Sub, Name: u.Name}, now); err != nil {
			return err
		}
		if err := st.AddMember(ctx, 1, u.Sub, now); err != nil {
			return err
		}
		if u.Role == store.RoleManager {
			if err := st.SetMemberRole(ctx, 1, u.Sub, store.RoleManager); err != nil {
				return err
			}
		}
	}
	fid, err := st.CreateFolder(ctx, "dev-alice", "Dev mix", cfg.MaxFolders, now)
	if errors.Is(err, store.ErrNameTaken) {
		return nil // kept -db: already seeded
	}
	if err != nil {
		return err
	}
	for i := range 30 {
		t := fakeTrack(fmt.Sprintf("mix%08d", i), fmt.Sprintf("Dev mix song %d", i+1))
		if err := st.UpsertTrack(ctx, t); err != nil {
			return err
		}
		if err := st.AddFolderItem(ctx, "dev-alice", fid, t.Key, cfg.MaxFolderItems, now); err != nil {
			return err
		}
	}
	return nil
}

// routes serves the pages like front/nginx.conf does, the dev login, and
// everything else (/api/, /auth/, /ws/, /healthz) from the real back.
func routes(front string, api http.Handler, sess *auth.Sessions) http.Handler {
	page := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-cache")
			http.ServeFile(w, r, filepath.Join(front, name))
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", page("index.html"))
	mux.HandleFunc("GET /r/{slug}", page("index.html"))
	mux.HandleFunc("GET /r/{slug}/{$}", page("index.html"))
	mux.HandleFunc("GET /r/{slug}/manage", page("manage.html"))
	mux.HandleFunc("GET /player", page("player.html"))
	mux.HandleFunc("GET /player/login", page("player_login.html"))
	mux.HandleFunc("GET /join-room", page("join_room.html"))
	mux.HandleFunc("GET /login", page("login.html"))
	mux.HandleFunc("GET /join", page("join.html"))
	mux.HandleFunc("GET /admin", page("admin.html"))
	mux.HandleFunc("GET /changelog", page("changelog.html"))
	static := http.StripPrefix("/static/", http.FileServer(http.Dir(filepath.Join(front, "static"))))
	mux.Handle("GET /static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		static.ServeHTTP(w, r)
	}))
	mux.HandleFunc("GET /auth/login", func(w http.ResponseWriter, r *http.Request) { loginPage.Execute(w, devUsers) })
	mux.HandleFunc("GET /auth/dev/{sub}", func(w http.ResponseWriter, r *http.Request) {
		sub := r.PathValue("sub")
		if !strings.HasPrefix(sub, "dev-") {
			http.NotFound(w, r)
			return
		}
		c, err := sess.NewUser(r.Context(), sub)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		http.SetCookie(w, c)
		http.Redirect(w, r, "/r/default", http.StatusFound)
	})
	mux.Handle("/", api)
	return mux
}

var loginPage = template.Must(template.New("login").Parse(`<!DOCTYPE html>
<meta charset="utf-8"><title>teubby-dev login</title>
<body style="font-family:sans-serif;max-width:30rem;margin:3rem auto">
<h1>teubby-dev</h1>
<p>Log in as (open a private window to be two people at once):</p>
<ul>{{range .}}<li><a href="/auth/dev/{{.Sub}}">{{.Name}}</a> ({{.Role}})</li>{{end}}</ul>
<p>Local accounts work too: create an invite as Alice on /admin.</p>
</body>`))

// fakeResolver answers search and metadata without yt-dlp or the network.
type fakeResolver struct{}

func fakeTrack(id, title string) store.Track {
	return store.Track{Key: "yt:" + id, Source: "yt", SourceID: id, CanonicalURL: "https://www.youtube.com/watch?v=" + id,
		Title: title, Uploader: "Dev artist", DurationS: 180, FetchedAt: time.Now().Unix()}
}

func (fakeResolver) Metadata(_ context.Context, ref track.Ref) (store.Track, error) {
	return fakeTrack(ref.ID, "Track "+ref.ID), nil
}

// searches numbers the searches, so each one returns new 11-character video ids.
var searches atomic.Int64

func (fakeResolver) Search(_ context.Context, _, query string) ([]store.Track, error) {
	n := searches.Add(1) % 1e8
	out := make([]store.Track, 8)
	for i := range out {
		out[i] = fakeTrack(fmt.Sprintf("s%08d%02d", n, i), fmt.Sprintf("%s #%d", query, i+1))
	}
	return out, nil
}

func (f fakeResolver) SearchTop5(ctx context.Context, query string) ([]store.Track, error) {
	ts, err := f.Search(ctx, "yt", query)
	return ts[:5], err
}

// Playlist returns 25 made-up tracks named after the playlist id.
func (fakeResolver) Playlist(_ context.Context, ref track.PlaylistRef, limit int) (track.Playlist, error) {
	n := searches.Add(1) % 1e8
	p := track.Playlist{Name: "Imported " + ref.ID}
	for i := range min(25, limit+1) {
		t := fakeTrack(fmt.Sprintf("p%08d%02d", n, i), fmt.Sprintf("Imported song %d", i+1))
		p.Entries = append(p.Entries, track.Entry{Artist: t.Uploader, Title: t.Title, DurationS: t.DurationS, Track: &t})
	}
	return p, nil
}

// fakePlayer connects as the default room's player and reports each track as
// started, then ended after d.
func fakePlayer(ctx context.Context, st *store.Store, sess *auth.Sessions, origin string, d time.Duration) {
	id, _, err := auth.CreatePlayer(ctx, st, "dev-fake", 1, time.Now())
	if err != nil {
		slog.Error("fake player", "err", err)
		return
	}
	c, err := sess.NewPlayer(ctx, id)
	if err != nil {
		slog.Error("fake player", "err", err)
		return
	}
	h := http.Header{"Origin": {origin}, "Cookie": {c.Name + "=" + c.Value}}
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(origin, "http")+"/ws/player", &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		slog.Error("fake player", "err", err)
		return
	}
	defer conn.CloseNow()
	write := func(m map[string]any) {
		m["v"] = 1
		b, _ := json.Marshal(m)
		conn.Write(ctx, websocket.MessageText, b)
	}
	write(map[string]any{"type": "hello", "status": "idle"})
	slog.Info("fake player connected", "track_time", d)
	for {
		_, b, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var m struct {
			Type   string `json:"type"`
			PlayID string `json:"play_id"`
		}
		if json.Unmarshal(b, &m) != nil || m.Type != "play" {
			continue
		}
		write(map[string]any{"type": "started", "play_id": m.PlayID})
		time.AfterFunc(d, func() { write(map[string]any{"type": "ended", "play_id": m.PlayID}) })
	}
}
