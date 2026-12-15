package ws

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"teubby/internal/config"
	"teubby/internal/store"
	"teubby/internal/track"
)

// SearchTop5 finds "<artist> - <title>" as yt:<title> (titles are 11-char ids),
// 200 s long. "blockblockb" waits until the job is cancelled.
func (fakeResolver) SearchTop5(ctx context.Context, q string) ([]store.Track, error) {
	_, title, _ := strings.Cut(q, " - ")
	if title == "blockblockb" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return []store.Track{{Key: "yt:" + title, Source: "yt", SourceID: title, CanonicalURL: "https://www.youtube.com/watch?v=" + title, Title: title, DurationS: 200}}, nil
}

func (fakeResolver) Playlist(context.Context, track.PlaylistRef, int) (track.Playlist, error) {
	return track.Playlist{}, track.ErrPlaylistUnavailable
}

// fakeDeezer: playlist 1 "Mix" (one entry too long to match), playlist 3 blocks on its only track.
func fakeDeezer(t *testing.T) *httptest.Server {
	tr := func(title string, d int) map[string]any {
		return map[string]any{"title": title, "duration": d, "artist": map[string]any{"name": "Dz"}}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var v any
		switch r.URL.Path {
		case "/playlist/1":
			v = map[string]any{"title": "Mix"}
		case "/playlist/1/tracks":
			v = map[string]any{"data": []any{tr("aaaaaaaaaaa", 200), tr("unmatchedxx", 900), tr("bbbbbbbbbbb", 195), tr("ccccccccccc", 200)}}
		case "/playlist/3":
			v = map[string]any{"title": "Slow"}
		case "/playlist/3/tracks":
			v = map[string]any{"data": []any{tr("blockblockb", 200)}}
		default:
			v = map[string]any{"error": map[string]any{"type": "DataException", "message": "no data", "code": 800}}
		}
		json.NewEncoder(w).Encode(v)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFolderName(t *testing.T) {
	long := strings.Repeat("é", 45)
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{
		{" Mix\x07 ", 1, "Mix"}, {"Mix", 2, "Mix (2)"}, {"", 1, "Playlist"},
		{long, 1, strings.Repeat("é", 40)}, {long, 12, strings.Repeat("é", 35) + " (12)"},
	} {
		if got := folderName(c.in, c.n); got != c.want {
			t.Errorf("folderName(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}

func TestPlaylistImport(t *testing.T) {
	e := newEnvCfg(t, func(c *config.Config) { c.MaxFolderItems = 3 })
	e.hub.Import = &track.Importer{YT: fakeResolver{}, DZ: track.NewDeezer(fakeDeezer(t).URL)}
	cookie := e.userCookie(t, "alice")
	c := e.mustDial(t, "/ws/client?room=default", cookie)
	readType(t, c, "folders")
	cmd := func(msg string) {
		t.Helper()
		send(t, c, msg)
		time.Sleep(120 * time.Millisecond) // stay under 10 messages per second
	}
	expectErr := func(msg, code, text string) {
		t.Helper()
		cmd(msg)
		if m := readType(t, c, "error"); m["code"] != code || m["request_id"] != "r" || !strings.Contains(m["message"].(string), text) {
			t.Fatalf("%s: %v, want %s", msg, m, code)
		}
	}
	imp := func(url string) string {
		return `{"v":1,"type":"playlist.import","request_id":"r","url":"` + url + `"}`
	}

	expectErr(imp("https://link.deezer.com/s/abc"), "invalid_url", "liens courts")
	expectErr(imp("https://www.youtube.com/playlist?list=RDCLAK5uy_kmPRjHDECIcuVwnKsx2Ng7fyNgFKWNJFs"), "invalid_url", "playlist")
	expectErr(imp("https://open.spotify.com/playlist/37i9dQZF1DXcBWIGoYBM5M"), "source_disabled", "")
	expectErr(imp("https://www.deezer.com/playlist/404"), "playlist_unavailable", "")

	// name clash and truncation at the folder cap (3): 2 matched, 1 unmatched
	cmd(`{"v":1,"type":"folder.create","name":"Mix"}`)
	readType(t, c, "folders")
	cmd(imp("https://www.deezer.com/fr/playlist/1"))
	p := readType(t, c, "import_progress")
	if p["name"] != "Mix (2)" || p["source"] != "dz" || p["total"] != float64(3) || p["done"] != float64(0) {
		t.Fatalf("%v", p)
	}
	d := readType(t, c, "import_done")
	if d["job_id"] != p["job_id"] || d["folder_id"] != p["folder_id"] || d["total"] != float64(3) || d["matched"] != float64(2) ||
		d["truncated"] != true || d["cancelled"] != false {
		t.Fatalf("%v", d)
	}
	if u := d["unmatched"].([]any); len(u) != 1 || u[0].(map[string]any)["title"] != "unmatchedxx" || u[0].(map[string]any)["artist"] != "Dz" {
		t.Fatalf("%v", u)
	}
	fs, err := e.st.Folders(context.Background(), "alice") // the final folders message came before import_done
	if err != nil || len(fs) != 2 || fs[1].Name != "Mix (2)" || len(fs[1].Items) != 2 ||
		fs[1].Items[0].Track.Key != "yt:aaaaaaaaaaa" || fs[1].Items[1].Track.Key != "yt:bbbbbbbbbbb" {
		t.Fatalf("%+v %v", fs, err)
	}

	// busy, resend on reconnect, cancel
	cmd(imp("https://www.deezer.com/playlist/3"))
	job := readType(t, c, "import_progress")["job_id"].(string)
	expectErr(imp("https://www.deezer.com/playlist/1"), "busy", "")
	c2 := e.mustDial(t, "/ws/client?room=default", cookie) // a reconnecting page gets the running job back
	if p := readType(t, c2, "import_progress"); p["job_id"] != job || p["name"] != "Slow" {
		t.Fatalf("resend: %v", p)
	}
	expectErr(`{"v":1,"type":"playlist.import_cancel","request_id":"r","job_id":"nope"}`, "not_found", "")
	cmd(`{"v":1,"type":"playlist.import_cancel","job_id":"` + job + `"}`)
	if d := readType(t, c2, "import_done"); d["job_id"] != job || d["cancelled"] != true || d["matched"] != float64(0) {
		t.Fatalf("%v", d)
	}
	// once finished, a new connection gets no progress row
	c3 := e.mustDial(t, "/ws/client?room=default", cookie)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	for {
		_, b, err := c3.Read(ctx)
		if err != nil {
			break
		}
		if strings.Contains(string(b), `"import_progress"`) {
			t.Fatalf("stale progress: %s", b)
		}
	}

	// deleting the folder stops its import
	cmd(imp("https://www.deezer.com/playlist/3"))
	p = readType(t, c, "import_progress")
	cmd(`{"v":1,"type":"folder.delete","folder_id":` + itoa(int64(p["folder_id"].(float64))) + `}`)
	if d := readType(t, c, "import_done"); d["job_id"] != p["job_id"] || d["cancelled"] != true {
		t.Fatalf("%v", d)
	}
}
