package track

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"teubby/internal/track/ndtest"
)

func TestNavidrome(t *testing.T) {
	srv := ndtest.New(t)
	n := NewNavidrome(srv.URL+"/", ndtest.User, ndtest.Password)
	ctx := context.Background()
	tr, err := n.Song(ctx, "song1")
	if err != nil || tr.Key != "nd:song1" || tr.Uploader != "Artist" || tr.DurationS != 180 || tr.CoverID != "mf-song1" ||
		tr.ThumbnailURL != "/api/nd/cover/song1" || tr.CanonicalURL != srv.URL+"/app/#/song/song1" {
		t.Fatalf("%+v %v", tr, err)
	}
	if tr, err := n.Song(ctx, "nocover"); err != nil || tr.ThumbnailURL != "" || tr.CoverID != "" {
		t.Fatalf("%+v %v", tr, err)
	}
	if _, err := n.Song(ctx, "missing"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("missing: %v", err)
	}
	res, err := n.Search(ctx, "song")
	if err != nil || len(res) != 2 || res[0].Key != "nd:song1" || res[0].CoverID != "mf-song1" || res[1].Key != "nd:nocover" {
		t.Fatalf("%+v %v", res, err)
	}
	resp, err := n.Stream(ctx, "song1", "bytes=2-5")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || string(b) != "2345" {
		t.Fatalf("%d %q", resp.StatusCode, b)
	}
	if _, err := NewNavidrome(srv.URL, ndtest.User, "wrong").Song(ctx, "song1"); !errors.Is(err, ErrResolverBroken) {
		t.Fatalf("bad password: %v", err)
	}
	if NewNavidrome("", "", "") != nil {
		t.Fatal("empty base must disable the source")
	}
}

func TestNavidromeLimits(t *testing.T) {
	redirect := httptest.NewServer(http.RedirectHandler("https://elsewhere.example/", http.StatusFound))
	defer redirect.Close()
	if _, err := NewNavidrome(redirect.URL, "u", "p").Song(context.Background(), "x"); !errors.Is(err, ErrResolverBroken) {
		t.Fatalf("redirect: %v", err)
	}
	huge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(make([]byte, ndMaxJSON+10))
	}))
	defer huge.Close()
	if _, err := NewNavidrome(huge.URL, "u", "p").Search(context.Background(), "x"); !errors.Is(err, ErrResolverBroken) {
		t.Fatalf("huge: %v", err)
	}
}

func TestNavidromeGain(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	type rg = struct {
		TrackGain *float64 `json:"trackGain"`
		AlbumGain *float64 `json:"albumGain"`
	}
	for name, c := range map[string]struct {
		rg   *rg
		want float64
	}{
		"track gain":          {&rg{f(-9), f(-11)}, -5},
		"album fallback":      {&rg{nil, f(-11)}, -7},
		"absent":              {nil, -6},
		"empty object":        {&rg{}, -6},
		"clamp: never louder": {&rg{f(-1), nil}, 0},
		"clamp: -20 floor":    {&rg{f(-30), nil}, -20},
	} {
		if g := (ndSong{ReplayGain: c.rg}).gainDB(-6); *g != c.want {
			t.Errorf("%s: %v, want %v", name, *g, c.want)
		}
	}
	// End to end through getSong and search3; the default is configurable.
	n := NewNavidrome(ndtest.New(t).URL, ndtest.User, ndtest.Password)
	n.DefaultGainDB = -3
	ctx := context.Background()
	for id, want := range map[string]float64{"song1": -3.5, "html1": -8, "nocover": -3} {
		if tr, err := n.Song(ctx, id); err != nil || tr.GainDB == nil || *tr.GainDB != want {
			t.Errorf("%s: %+v %v", id, tr.GainDB, err)
		}
	}
	if res, err := n.Search(ctx, "song"); err != nil || *res[0].GainDB != -3.5 || *res[1].GainDB != -3 {
		t.Errorf("search: %v", err)
	}
}
