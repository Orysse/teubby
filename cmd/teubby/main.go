// Command teubby runs the Teubby server and its admin subcommands.
package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"teubby/internal/auth"
	"teubby/internal/config"
	"teubby/internal/httpapi"
	"teubby/internal/store"
	"teubby/internal/track"
	"teubby/internal/ws"
)

const usage = `usage: teubby [serve | migrate | backup <dir> | import-sqlite <teubby.db> | player create <name> [--room <slug>] | player revoke <id> | player list | room list | room set-slug <slug> <new-slug>]`

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	cmd := "serve"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	switch {
	case cmd == "serve" && len(args) == 0:
		return serve(ctx)
	case cmd == "migrate" && len(args) == 0:
		return withStore(ctx, func(config.Config, *store.Store) error { return nil })
	case cmd == "backup" && len(args) == 1:
		return withStore(ctx, func(cfg config.Config, st *store.Store) error {
			if st.Postgres() {
				return errors.New("teubby backup is SQLite-only; on Postgres, backups are the database's job (e.g. CloudNativePG backups)")
			}
			now := time.Now()
			dst, err := st.DailyBackup(ctx, args[0], now.Format("20060102"))
			if err != nil {
				return err
			}
			fmt.Println(dst)
			return st.PurgePlays(ctx, now.Add(-cfg.PlaysRetention).Unix())
		})
	case cmd == "import-sqlite" && len(args) == 1:
		return withStore(ctx, func(_ config.Config, st *store.Store) error {
			counts, err := store.ImportSQLite(ctx, st, args[0])
			if err != nil {
				return err
			}
			for _, c := range counts {
				fmt.Printf("%s\t%d\n", c.Table, c.Rows)
			}
			fmt.Println("import done, row counts match; restart serve so it picks the data up")
			return nil
		})
	case cmd == "player" && len(args) > 0:
		return playerCmd(ctx, args)
	case cmd == "room" && len(args) == 3 && args[0] == "set-slug":
		return withStore(ctx, func(_ config.Config, st *store.Store) error {
			if err := st.SetRoomSlug(ctx, args[1], args[2]); err != nil {
				return err
			}
			fmt.Println("slug changed; restart serve so it picks it up")
			return nil
		})
	case cmd == "room" && len(args) == 1 && args[0] == "list":
		return withStore(ctx, func(_ config.Config, st *store.Store) error {
			rs, err := st.ListRooms(ctx)
			if err != nil {
				return err
			}
			for _, r := range rs {
				fmt.Printf("%d\t%s\t%s\tcreated %s\n", r.ID, r.Slug, r.Name, time.Unix(r.CreatedAt, 0).Format(time.DateTime))
			}
			return nil
		})
	}
	return errors.New(usage)
}

func withStore(ctx context.Context, fn func(config.Config, *store.Store) error) error {
	cfg, err := config.LoadCLI()
	if err != nil {
		return err
	}
	st, err := store.Connect(ctx, cfg.DatabaseURL, cfg.DBPath)
	if err != nil {
		return err
	}
	defer st.Close()
	return fn(cfg, st)
}

func playerCmd(ctx context.Context, args []string) error {
	return withStore(ctx, func(_ config.Config, st *store.Store) error {
		switch {
		case args[0] == "create" && (len(args) == 2 || len(args) == 4):
			name, slug := args[1], "default"
			if len(args) == 4 {
				if args[2] != "--room" {
					return errors.New(usage)
				}
				slug = args[3]
			}
			r, err := st.RoomBySlug(ctx, slug)
			if err != nil {
				return fmt.Errorf("room %q: %w", slug, err)
			}
			id, tok, err := auth.CreatePlayer(ctx, st, name, r.ID, time.Now())
			if err != nil {
				return err
			}
			fmt.Printf("player %d created for room %s. Token (shown once, paste it on /player/login):\n%s\n", id, r.Slug, tok)
			return nil
		case args[0] == "revoke" && len(args) == 2:
			id, err := strconv.ParseInt(args[1], 10, 64)
			if err != nil {
				return err
			}
			if err := st.RevokePlayer(ctx, id, time.Now().Unix()); err != nil {
				return err
			}
			fmt.Printf("player %d revoked; the server closes its connection within 5 s\n", id)
			return nil
		case args[0] == "list" && len(args) == 1:
			ps, err := st.ListPlayers(ctx)
			if err != nil {
				return err
			}
			for _, p := range ps {
				state := "active"
				if p.RevokedAt != 0 {
					state = "revoked " + time.Unix(p.RevokedAt, 0).Format(time.DateTime)
				}
				fmt.Printf("%d\t%s\troom %s\tcreated %s\t%s\n", p.ID, p.Name, p.RoomSlug, time.Unix(p.CreatedAt, 0).Format(time.DateTime), state)
			}
			return nil
		}
		return errors.New(usage)
	})
}

func serve(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	st, err := store.Connect(ctx, cfg.DatabaseURL, cfg.DBPath)
	if err != nil {
		return err
	}
	defer st.Close()
	backupDir := filepath.Join(filepath.Dir(cfg.DBPath), "backups")
	if st.Postgres() {
		backupDir = ""
		slog.Info("database: postgres; internal backups disabled (backups are the database's job)")
	}

	sess := &auth.Sessions{Store: st, Cfg: cfg, Now: time.Now}
	oidc, err := auth.NewOIDC(ctx, sess)
	if err != nil {
		return fmt.Errorf("oidc discovery: %w", err)
	}
	res := track.NewResolver(cfg.YtDlpPath)
	hub := ws.NewHub(cfg, st, sess, res)
	hub.ND = track.NewNavidrome(cfg.NavidromeURL, cfg.NavidromeUser, cfg.NavidromePassword)
	hub.Import = &track.Importer{YT: res, ND: hub.ND, MB: track.NewMusicBrainz("https://musicbrainz.org"),
		DZ: track.NewDeezer("https://api.deezer.com"),
		SP: track.NewSpotify(cfg.SpotifyClientID, cfg.SpotifyClientSecret, "https://accounts.spotify.com", "https://api.spotify.com")}
	if hub.Import.SP == nil {
		slog.Info("spotify import disabled")
	}
	if hub.SPLink = auth.NewSpotifyConnect(sess, hub.Import.SP, "https://accounts.spotify.com"); hub.SPLink == nil {
		slog.Info("spotify connect disabled (needs the Spotify app and TEUBBY_TOKEN_KEY_FILE)", "token_key", cmp.Or(cfg.TokenKeyIssue, "ok"))
	} else {
		hub.SPLink.OnChange = hub.SpotifyChanged
	}
	if hub.ND != nil {
		hub.ND.DefaultGainDB = cfg.NDDefaultGainDB
	}
	sess.OnLogout = hub.CloseSession
	if cfg.Policy.Declarative {
		oidc.OnLogin = hub.SyncGroups
	}

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second, // no ReadTimeout: it would hit hijacked WebSockets
		Handler: httpapi.New(httpapi.Deps{Cfg: cfg, Store: st, Sessions: sess, OIDC: oidc, Hub: hub, Spotify: hub.SPLink,
			Lyrics:      track.NewLyricsFinder("https://lrclib.net", hub.ND),
			PlayerLogin: &auth.PlayerLogin{Sessions: sess, Limiter: auth.NewLimiter(), Trusted: cfg.TrustedProxies},
			Local:       auth.NewLocal(sess, cfg.TrustedProxies)}),
	}

	bg, stopBg := context.WithCancel(context.Background())
	defer stopBg()
	if err := hub.StartRooms(bg); err != nil {
		return err
	}
	go hub.Run(bg)
	go maintain(bg, st, cfg.PlaysRetention, backupDir)

	sig, stopSig := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
	defer stopSig()
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	slog.Info("listening", "addr", cfg.ListenAddr, "origin", cfg.PublicOrigin)

	select {
	case err = <-errc:
	case <-sig.Done():
		slog.Info("shutting down")
	}
	// Order: stop HTTP, close WebSockets (1001), stop the rooms, then the DB (deferred).
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	srv.Shutdown(sctx)
	hub.CloseAll()
	hub.StopRooms()
	stopBg()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// maintain purges expired sessions and old plays, and writes today's backup
// into backupDir (if set) when it is missing: at startup, then every hour.
func maintain(ctx context.Context, st *store.Store, retention time.Duration, backupDir string) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		now := time.Now()
		if err := st.PurgeExpiredSessions(ctx, now.Unix()); err != nil {
			slog.Warn("purge sessions", "err", err)
		}
		if err := st.PurgePlays(ctx, now.Add(-retention).Unix()); err != nil {
			slog.Warn("purge plays", "err", err)
		}
		day := now.Format("20060102")
		if _, err := os.Stat(filepath.Join(backupDir, "teubby-"+day+".db")); backupDir != "" && errors.Is(err, os.ErrNotExist) {
			if err := os.MkdirAll(backupDir, 0o700); err != nil {
				slog.Error("backup dir", "err", err)
			} else if dst, err := st.DailyBackup(ctx, backupDir, day); err != nil {
				slog.Error("daily backup", "err", err)
			} else {
				slog.Info("daily backup", "file", dst)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
