package track

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"teubby/internal/store"
)

func TestParseLRC(t *testing.T) {
	got := parseLRC("[ar:Someone]\n[00:12.50]Hello\n[01:02.00][00:05.1]Again\nno stamp")
	want := []Line{{5.1, "Again"}, {12.5, "Hello"}, {62, "Again"}}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("line %d: got %v want %v", i, got[i], want[i])
		}
	}
}

func TestLyricsQuery(t *testing.T) {
	for _, c := range []struct{ title, uploader, artist, track string }{
		{"Daft Punk - One More Time (Official Video)", "DaftPunkVEVO", "Daft Punk", "One More Time"},
		{"One More Time [HD] | Lyrics", "Daft Punk - Topic", "Daft Punk", "One More Time"},
	} {
		a, ti := lyricsQuery(store.Track{Source: "yt", Title: c.title, Uploader: c.uploader})
		if a != c.artist || ti != c.track {
			t.Errorf("%q: got %q / %q", c.title, a, ti)
		}
	}
}

func TestLyricsFinderLRCLIB(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/api/search" || r.URL.Query().Get("track_name") != "One More Time" || r.URL.Query().Get("artist_name") != "Daft Punk" {
			t.Errorf("unexpected request %s", r.URL)
		}
		w.Write([]byte(`[{"duration":400,"syncedLyrics":"[00:01.00]wrong song"},{"duration":322,"plainLyrics":"plain"},{"duration":320,"syncedLyrics":"[00:02.00]One more time"}]`))
	}))
	defer srv.Close()
	f := NewLyricsFinder(srv.URL, nil)
	tr := store.Track{Key: "yt:FGBhQbmPwH8", Source: "yt", Title: "Daft Punk - One More Time", DurationS: 324}
	for range 2 {
		l, err := f.Find(context.Background(), tr)
		if err != nil || len(l.Synced) != 1 || l.Synced[0].Text != "One more time" {
			t.Fatalf("got %+v, %v", l, err)
		}
	}
	if calls != 1 {
		t.Fatalf("cache: %d upstream calls", calls)
	}
}
