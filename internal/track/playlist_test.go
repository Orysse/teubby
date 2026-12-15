package track

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"teubby/internal/store"
	"teubby/internal/track/ndtest"
)

func TestParsePlaylist(t *testing.T) {
	const sp = "37i9dQZF1DXcBWIGoYBM5M"
	for raw, want := range map[string]PlaylistRef{
		"https://www.youtube.com/playlist?list=PLabc_-1":                 {"yt", "PLabc_-1", "https://www.youtube.com/playlist?list=PLabc_-1"},
		"https://music.youtube.com/playlist?list=OLAK5uy_x&si=z":         {"yt", "OLAK5uy_x", "https://www.youtube.com/playlist?list=OLAK5uy_x"},
		"https://m.youtube.com/watch?v=" + id + "&list=PLx1":             {"yt", "PLx1", "https://www.youtube.com/playlist?list=PLx1"},
		"https://www.deezer.com/fr/playlist/908622995":                   {"dz", "908622995", "https://www.deezer.com/playlist/908622995"},
		"https://deezer.com/playlist/1/":                                 {"dz", "1", "https://www.deezer.com/playlist/1"},
		"https://open.spotify.com/playlist/" + sp + "?si=abc":            {"sp", sp, "https://open.spotify.com/playlist/" + sp},
		"https://open.spotify.com/intl-fr/playlist/" + sp:                {"sp", sp, "https://open.spotify.com/playlist/" + sp},
		"https://www.youtube.com/playlist?list=PLx&list=PLother&v=-exec": {"yt", "PLx", "https://www.youtube.com/playlist?list=PLx"},
		"https://youtube.com/playlist?list=RDM3O8IRZGt5E&playnext=1":     {"yt", "RDM3O8IRZGt5E", "https://www.youtube.com/watch?v=M3O8IRZGt5E&list=RDM3O8IRZGt5E"},
		"https://www.youtube.com/watch?v=" + id + "&list=RDAMVM" + id:    {"yt", "RDAMVM" + id, "https://www.youtube.com/watch?v=" + id + "&list=RDAMVM" + id},
	} {
		got, err := ParsePlaylist(raw)
		if err != nil || got != want {
			t.Errorf("ParsePlaylist(%q) = %+v, %v; want %+v", raw, got, err, want)
		}
	}
	for _, raw := range []string{
		"https://www.youtube.com/playlist?list=RDCLAK5uy_kmPRjHDECIcuVwnKsx2Ng7fyNgFKWNJFs", // mix without a seed video
		"https://www.youtube.com/watch?v=" + id,
		"https://www.youtube.com/playlist?list=a",
		"https://www.youtube.com/playlist?list=" + strings.Repeat("a", 65),
		"https://www.youtube.com/playlist?list=PL/../x",
		"https://youtu.be/" + id + "?list=PLx",
		"https://youtube.com.evil.com/playlist?list=PLx",
		"http://www.deezer.com/playlist/1",
		"https://www.deezer.com/fra/playlist/1",
		"https://www.deezer.com/playlist/1a",
		"https://www.deezer.com/album/1",
		"https://open.spotify.com/playlist/" + sp[:21],
		"https://open.spotify.com/playlist/" + sp[:21] + "_",
		"https://open.spotify.com/album/" + sp,
		"https://open.spotify.com/intl-fra/playlist/" + sp,
		"https://open.spotify.com:444/playlist/" + sp,
		"https://user@open.spotify.com/playlist/" + sp,
		"spotify:playlist:" + sp,
		"",
	} {
		if got, err := ParsePlaylist(raw); !errors.Is(err, ErrInvalidURL) {
			t.Errorf("ParsePlaylist(%q) = %+v, %v", raw, got, err)
		}
	}
	if _, err := ParsePlaylist("https://link.deezer.com/s/30abc"); !errors.Is(err, ErrShortLink) || !errors.Is(err, ErrInvalidURL) {
		t.Errorf("short link: %v", err)
	}
}

func FuzzParsePlaylist(f *testing.F) {
	for _, s := range []string{"https://www.youtube.com/playlist?list=PLx", "https://www.deezer.com/fr/playlist/1",
		"https://open.spotify.com/intl-de/playlist/37i9dQZF1DXcBWIGoYBM5M?si=1"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		ref, err := ParsePlaylist(raw)
		if err != nil {
			return
		}
		ok := map[string]string{"yt": "https://www.youtube.com/playlist?list=", "dz": "https://www.deezer.com/playlist/", "sp": "https://open.spotify.com/playlist/"}
		if p := ok[ref.Source]; p == "" || ref.CanonicalURL != p+ref.ID {
			t.Fatalf("bad ref %+v", ref)
		}
		again, err := ParsePlaylist(ref.CanonicalURL)
		if err != nil || again != ref {
			t.Fatalf("not stable: %+v -> %+v, %v", ref, again, err)
		}
	})
}

func TestYouTubePlaylist(t *testing.T) {
	r := fakeResolver(t)
	p, err := r.Playlist(context.Background(), PlaylistRef{"yt", "PLgoodlist", "https://www.youtube.com/playlist?list=PLgoodlist"}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "My \u0007YouTube list" || len(p.Entries) != 4 {
		t.Fatalf("%+v", p)
	}
	if e := p.Entries[0]; e.Track == nil || e.Track.Key != "yt:dQw4w9WgXcQ" || e.Track.DurationS != 213 || e.Artist != "Rick Astley" || e.Track.FetchedAt != 0 {
		t.Errorf("%+v", e)
	}
	if p.Entries[1].Track != nil || p.Entries[2].Track != nil || p.Entries[1].Title != "[Deleted video]" {
		t.Errorf("unusable entries kept: %+v %+v", p.Entries[1], p.Entries[2])
	}
	if e := p.Entries[3]; e.Track == nil || e.Track.DurationS != 100 || e.Track.Uploader != "Up" {
		t.Errorf("%+v", e)
	}
	b, _ := os.ReadFile(filepath.Join(r.Home, "args"))
	want := "--ignore-config --playlist-end 201 --flat-playlist --skip-download -J -- https://www.youtube.com/playlist?list=PLgoodlist"
	if got := strings.Join(strings.Fields(string(b)), " "); got != want {
		t.Errorf("args %q", got)
	}
	if _, err := r.Playlist(context.Background(), PlaylistRef{"yt", "PLgonelist", "https://www.youtube.com/playlist?list=PLgonelist"}, 200); !errors.Is(err, ErrPlaylistUnavailable) {
		t.Errorf("gone: %v", err)
	}
	im := &Importer{YT: r}
	if p, err := im.Fetch(context.Background(), PlaylistRef{"yt", "PLgoodlist", "https://www.youtube.com/playlist?list=PLgoodlist"}, 3, nil); err != nil || len(p.Entries) != 3 || !p.Truncated {
		t.Errorf("truncation: %d %v %v", len(p.Entries), p.Truncated, err)
	}
}

func jsonReply(w http.ResponseWriter, v any) { json.NewEncoder(w).Encode(v) }

func fakeDeezer(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		track := func(title string, d int) map[string]any {
			return map[string]any{"title": title, "duration": d, "artist": map[string]any{"name": "Dz Artist"}}
		}
		switch {
		case r.URL.Path == "/playlist/1":
			jsonReply(w, map[string]any{"title": "Dz list", "nb_tracks": 3})
		case r.URL.Path == "/playlist/1/tracks" && q.Get("limit") == "100" && q.Get("index") == "0":
			jsonReply(w, map[string]any{"data": []any{track("One", 200), track("Two", 201)}, "total": 3, "next": "https://evil.example/x"})
		case r.URL.Path == "/playlist/1/tracks" && q.Get("index") == "2":
			d := track("Three", 202)
			d["isrc"] = "frz039800212"
			jsonReply(w, map[string]any{"data": []any{d}, "total": 3})
		case r.URL.Path == "/playlist/4":
			jsonReply(w, map[string]any{"error": map[string]any{"type": "Exception", "message": "Quota limit exceeded", "code": 4}})
		default:
			jsonReply(w, map[string]any{"error": map[string]any{"type": "DataException", "message": "no data", "code": 800}})
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestDeezerPlaylist(t *testing.T) {
	d := NewDeezer(fakeDeezer(t).URL)
	p, err := d.Playlist(context.Background(), "1", 200)
	if err != nil || p.Name != "Dz list" || len(p.Entries) != 3 {
		t.Fatalf("%+v %v", p, err)
	}
	if e := p.Entries[2]; e.Title != "Three" || e.Artist != "Dz Artist" || e.DurationS != 202 || e.ISRC != "FRZ039800212" {
		t.Errorf("%+v", e)
	}
	if _, err := d.Playlist(context.Background(), "404", 200); !errors.Is(err, ErrPlaylistUnavailable) {
		t.Errorf("no data: %v", err)
	}
	if _, err := d.Playlist(context.Background(), "4", 200); !errors.Is(err, ErrResolverBroken) {
		t.Errorf("quota: %v", err)
	}
	// limit 1: one page is enough to know there are more
	if p, err := (&Importer{DZ: d}).Fetch(context.Background(), PlaylistRef{Source: "dz", ID: "1"}, 1, nil); err != nil || len(p.Entries) != 1 || !p.Truncated {
		t.Errorf("%+v %v", p, err)
	}
}

func fakeSpotify(t *testing.T, tokens *atomic.Int32) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/token" {
			id, secret, _ := r.BasicAuth()
			r.ParseForm()
			if r.Method != "POST" || id != "cid" || secret != "csecret" || r.PostForm.Get("grant_type") != "client_credentials" {
				w.WriteHeader(400)
				return
			}
			tokens.Add(1)
			jsonReply(w, map[string]any{"access_token": "tok", "token_type": "Bearer", "expires_in": 3600})
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return
		}
		q := r.URL.Query()
		tr := func(name string, ms int, extra map[string]any) map[string]any {
			m := map[string]any{"name": name, "type": "track", "is_local": false, "duration_ms": ms,
				"artists": []any{map[string]any{"name": "Main"}, map[string]any{"name": "Guest"}}, "external_ids": map[string]any{"isrc": "USRC17607839"}}
			for k, v := range extra {
				m[k] = v
			}
			return map[string]any{"track": m}
		}
		switch {
		case r.URL.Path == "/v1/playlists/good" && q.Get("fields") == "name":
			jsonReply(w, map[string]any{"name": "Sp list"})
		case r.URL.Path == "/v1/playlists/good/tracks" && q.Get("offset") == "" && q.Get("fields") == spFields && q.Get("limit") == "100":
			jsonReply(w, map[string]any{"items": []any{tr("A", 200500, nil), tr("Local", 1000, map[string]any{"is_local": true}),
				tr("Episode", 1000, map[string]any{"type": "episode"}), map[string]any{"track": nil}},
				"next": srv.URL + "/v1/playlists/good/tracks?offset=100"})
		case r.URL.Path == "/v1/playlists/good/tracks" && q.Get("offset") == "100":
			jsonReply(w, map[string]any{"items": []any{tr("B", 1000, nil)}, "next": "https://evil.example/v1/playlists/good/tracks?offset=200"})
		case r.URL.Path == "/v1/playlists/blocked":
			w.WriteHeader(403)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSpotifyPlaylist(t *testing.T) {
	var tokens atomic.Int32
	srv := fakeSpotify(t, &tokens)
	s := NewSpotify("cid", "csecret", srv.URL, srv.URL)
	p, err := s.Playlist(context.Background(), "good", 200, nil)
	if err != nil || p.Name != "Sp list" || len(p.Entries) != 2 {
		t.Fatalf("%+v %v", p, err)
	}
	if e := p.Entries[0]; e.Title != "A" || e.Artist != "Main" || e.DurationS != 200 || e.ISRC != "USRC17607839" {
		t.Errorf("%+v", e)
	}
	for _, id := range []string{"blocked", "editorial"} {
		if _, err := s.Playlist(context.Background(), id, 200, nil); !errors.Is(err, ErrPlaylistUnavailable) {
			t.Errorf("%s: %v", id, err)
		}
	}
	if n := tokens.Load(); n != 1 {
		t.Errorf("token fetched %d times, want cached", n)
	}
	if bad := NewSpotify("cid", "wrong", srv.URL, srv.URL); bad != nil {
		if _, err := bad.Playlist(context.Background(), "good", 200, nil); !errors.Is(err, ErrResolverBroken) {
			t.Errorf("bad secret: %v", err)
		}
	}
	if NewSpotify("", "x", srv.URL, srv.URL) != nil {
		t.Error("spotify enabled without a client id")
	}
	if _, err := (&Importer{}).Fetch(context.Background(), PlaylistRef{Source: "sp", ID: "good"}, 10, nil); !errors.Is(err, ErrSourceDisabled) {
		t.Errorf("disabled: %v", err)
	}
}

const (
	mbRec1 = "11111111-1111-1111-1111-111111111111"
	mbRec2 = "22222222-2222-2222-2222-222222222222"
)

func fakeMB(t *testing.T, hits *atomic.Int32) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("User-Agent") != "teubby/"+Version+" ( https://github.com/Orysse/teubby )" || r.URL.Query().Get("fmt") != "json" {
			w.WriteHeader(403)
			return
		}
		rec := func(ids ...string) {
			var rs []any
			for _, id := range ids {
				rs = append(rs, map[string]any{"id": id})
			}
			jsonReply(w, map[string]any{"recordings": rs})
		}
		switch r.URL.Path {
		case "/ws/2/isrc/USRC17607839":
			rec("../evil", mbRec1, mbRec2)
		case "/ws/2/isrc/GBAAA0000001": // the YouTube link sits on the 4th recording: past the cap
			rec(mbRec1, mbRec1, mbRec1, mbRec2)
		case "/ws/2/recording/" + mbRec1:
			jsonReply(w, map[string]any{"relations": []any{map[string]any{"url": map[string]any{"resource": "https://open.spotify.com/track/x"}}}})
		case "/ws/2/recording/" + mbRec2:
			if r.URL.Query().Get("inc") != "url-rels" {
				w.WriteHeader(400)
				return
			}
			jsonReply(w, map[string]any{"relations": []any{
				map[string]any{"url": map[string]any{"resource": "https://evil.example/watch?v=dQw4w9WgXcQ"}},
				map[string]any{"url": map[string]any{"resource": "https://www.youtube.com/watch?v=dQw4w9WgXcQ"}}}})
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestMusicBrainz(t *testing.T) {
	if ua := mbUserAgent(); ua != "teubby/"+Version+" ( https://github.com/Orysse/teubby )" || strings.Contains(ua, "@") {
		t.Fatalf("user agent %q", ua)
	}
	var hits atomic.Int32
	m := NewMusicBrainz(fakeMB(t, &hits).URL)
	m.Interval = 50 * time.Millisecond
	start := time.Now()
	ref, ok := m.YouTube(context.Background(), "usrc17607839")
	if !ok || ref.ID != "dQw4w9WgXcQ" {
		t.Fatalf("%+v %v", ref, ok)
	}
	if n := hits.Load(); n != 3 || time.Since(start) < 100*time.Millisecond { // isrc + 2 recordings (bad id skipped), 50 ms apart
		t.Errorf("%d requests in %v", n, time.Since(start))
	}
	if _, ok := m.YouTube(context.Background(), "GBAAA0000001"); ok {
		t.Error("checked more than 3 recordings")
	}
	if _, ok := m.YouTube(context.Background(), "not-an-isrc"); ok {
		t.Error("invalid isrc looked up")
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"Héros (Remastered 2011)":           "heros",
		"Song - Remastered 2009":            "song",
		"Song (feat. Someone) [Radio Edit]": "song",
		"Song ft. X":                        "song",
		"L'été, encore!":                    "l ete encore",
		"Song (Live)":                       "song live",
		"Song - Live":                       "song live",
	} {
		if got := normTitle(in); got != want {
			t.Errorf("normTitle(%q) = %q, want %q", in, got, want)
		}
	}
	for c, p := range map[string]string{"Beyoncé": "Beyonce", "Daft Punk & Pharrell": "Daft Punk", "A feat. B": "A"} {
		if !sameArtist(c, p) {
			t.Errorf("sameArtist(%q, %q) false", c, p)
		}
	}
	if sameArtist("Daft Punkers", "Daft Punk") || sameArtist("x", "") {
		t.Error("loose artist match")
	}
	if !durationOK(200, 219, false) || durationOK(200, 221, false) || !durationOK(30, 35, false) || durationOK(30, 36, false) ||
		durationOK(0, 200, false) || !durationOK(0, 200, true) {
		t.Error("duration tolerance")
	}
}

// fakeYT counts Metadata and search calls around the real fake yt-dlp.
type fakeYT struct {
	*Resolver
	searches atomic.Int32
}

func (f *fakeYT) SearchTop5(ctx context.Context, q string) ([]store.Track, error) {
	f.searches.Add(1)
	return f.Resolver.SearchTop5(ctx, q)
}

func TestMatchCascade(t *testing.T) {
	var mbHits atomic.Int32
	mb := NewMusicBrainz(fakeMB(t, &mbHits).URL)
	mb.Interval = 0
	yt := &fakeYT{Resolver: fakeResolver(t)}
	im := &Importer{YT: yt, ND: NewNavidrome(ndtest.New(t).URL, ndtest.User, ndtest.Password), MB: mb}
	ctx := context.Background()

	// 1. Navidrome: title normalized, primary artist, duration within 10 %; nothing else is called.
	tr, ok := im.Match(ctx, Entry{Artist: "Artist", Title: "Song One (Remastered 2011)", DurationS: 190, ISRC: "USRC17607839"})
	if !ok || tr.Key != "nd:song1" || mbHits.Load() != 0 || yt.searches.Load() != 0 {
		t.Fatalf("nd: %+v %v mb=%d yt=%d", tr, ok, mbHits.Load(), yt.searches.Load())
	}
	// Navidrome duration too far: falls through to MusicBrainz, then a full yt-dlp resolve.
	tr, ok = im.Match(ctx, Entry{Artist: "Artist", Title: "Song One", DurationS: 300, ISRC: "USRC17607839"})
	if !ok || tr.Key != "yt:dQw4w9WgXcQ" || tr.FetchedAt == 0 || mbHits.Load() == 0 || yt.searches.Load() != 0 {
		t.Fatalf("mb: %+v %v", tr, ok)
	}
	// 3. YouTube search: penalized "live" and out-of-tolerance results are skipped.
	tr, ok = im.Match(ctx, Entry{Artist: "A", Title: "Song", DurationS: 200})
	if !ok || tr.Key != "yt:officialxxx" {
		t.Fatalf("yt: %+v %v", tr, ok)
	}
	// ...unless the source title has the word too.
	if tr, ok = im.Match(ctx, Entry{Artist: "A", Title: "Song (Live)", DurationS: 200}); !ok || tr.Key != "yt:liveversion" {
		t.Fatalf("yt live: %+v %v", tr, ok)
	}
	// 4. Nothing within tolerance: unmatched, not a random video.
	if tr, ok = im.Match(ctx, Entry{Artist: "A", Title: "Song", DurationS: 1000}); ok {
		t.Fatalf("unmatched expected: %+v", tr)
	}
	b, _ := os.ReadFile(filepath.Join(yt.Home, "args"))
	if !strings.Contains(string(b), "ytsearch5:A - Song\n") {
		t.Errorf("args %q", b)
	}
}
