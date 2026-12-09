package track

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// shortcut: fixture not from real yt-dlp output, replace with a real capture
// (every testdata/*.json, especially the SoundCloud format_id names).

func fakeResolver(t *testing.T) *Resolver {
	t.Helper()
	path, err := filepath.Abs("testdata/fake-yt-dlp")
	if err != nil {
		t.Fatal(err)
	}
	r := NewResolver(path)
	r.Home = t.TempDir()
	return r
}

func mustParse(t *testing.T, raw string) Ref {
	t.Helper()
	ref, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse(%q): %v", raw, err)
	}
	return ref
}

func TestMetadataYouTube(t *testing.T) {
	r := fakeResolver(t)
	tr, err := r.Metadata(context.Background(), mustParse(t, "https://youtu.be/dQw4w9WgXcQ"))
	if err != nil {
		t.Fatal(err)
	}
	if tr.Key != "yt:dQw4w9WgXcQ" || tr.DurationS != 213 || tr.Uploader != "Rick Astley" || !strings.HasPrefix(tr.ThumbnailURL, "https://i.ytimg.com/") {
		t.Fatalf("%+v", tr)
	}
}

func TestMetadataSoundCloud(t *testing.T) {
	r := fakeResolver(t)
	tr, err := r.Metadata(context.Background(), mustParse(t, "https://soundcloud.com/Artiste/Titre"))
	if err != nil {
		t.Fatal(err)
	}
	if tr.Key != "sc:1234567890" || tr.SourceID != "1234567890" || tr.CanonicalURL != "https://soundcloud.com/artiste/titre" || tr.DurationS != 245 {
		t.Fatalf("%+v", tr)
	}
}

func TestMetadataRefusals(t *testing.T) {
	r := fakeResolver(t)
	r.Timeout = 500 * time.Millisecond
	for url, want := range map[string]error{
		"https://youtu.be/liveliveliv":           ErrLive,
		"https://youtu.be/premierexxx":           ErrLive,
		"https://youtu.be/noembedxxxx":           ErrNotEmbeddable,
		"https://youtu.be/nodurationx":           ErrNoDuration,
		"https://youtu.be/goneeeeeeee":           ErrUnavailable,
		"https://youtu.be/sleepyyyyyy":           ErrTimeout,
		"https://youtu.be/notjsonxxxx":           ErrResolverBroken,
		"https://youtu.be/hugeeeeeeee":           ErrResolverBroken,
		"https://youtu.be/crashxxxxxx":           ErrResolverBroken,
		"https://soundcloud.com/artiste/extrait": ErrPreviewOnly,
	} {
		start := time.Now()
		_, err := r.Metadata(context.Background(), mustParse(t, url))
		if !errors.Is(err, want) {
			t.Errorf("%s: err = %v, want %v", url, err, want)
		}
		if d := time.Since(start); d > 4*time.Second {
			t.Errorf("%s: took %v", url, d)
		}
	}
}

func TestDoubleDashBeforeURL(t *testing.T) {
	r := fakeResolver(t)
	if _, err := r.Metadata(context.Background(), mustParse(t, "https://www.youtube.com/watch?v=-execABCDEF")); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(r.Home, "args"))
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSpace(string(b)), "\n")
	want := []string{"--ignore-config", "--no-playlist", "--flat-playlist", "--skip-download", "-J", "--", "https://www.youtube.com/watch?v=-execABCDEF"}
	if strings.Join(args, " ") != strings.Join(want, " ") {
		t.Fatalf("args = %q", args)
	}
}

func TestConcurrencyLimit(t *testing.T) {
	r := fakeResolver(t)
	ref := mustParse(t, "https://youtu.be/slowwwwwwww")
	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := r.Metadata(context.Background(), ref); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	// Each call sleeps 0.3 s; 4 calls 2 at a time need at least 2 rounds.
	if d := time.Since(start); d < 600*time.Millisecond {
		t.Fatalf("4 calls finished in %v, more than 2 ran at once", d)
	}
}

func TestToTrackSanitizes(t *testing.T) {
	d := 100.0
	yt := Ref{Source: "yt", ID: "dQw4w9WgXcQ", CanonicalURL: "https://www.youtube.com/watch?v=dQw4w9WgXcQ"}
	if _, err := toTrack(yt, ytdlpOutput{ID: []byte(`"otherIDxxxx"`), Duration: &d}); !errors.Is(err, ErrResolverBroken) {
		t.Errorf("id mismatch: %v", err)
	}
	sc := Ref{Source: "sc", ID: "a/b", CanonicalURL: "https://soundcloud.com/a/b"}
	if _, err := toTrack(sc, ytdlpOutput{ID: []byte(`"../x"`), Duration: &d}); !errors.Is(err, ErrResolverBroken) {
		t.Errorf("non-numeric sc id: %v", err)
	}
	tr, err := toTrack(sc, ytdlpOutput{ID: []byte(`42`), Duration: &d, Thumbnail: "javascript:alert(1)"})
	if err != nil || tr.Key != "sc:42" || tr.ThumbnailURL != "" || tr.Title != sc.CanonicalURL {
		t.Errorf("%+v %v", tr, err)
	}
}

func TestSearch(t *testing.T) {
	r := fakeResolver(t)
	yt, err := r.Search(context.Background(), "yt", "rick")
	if err != nil || len(yt) != 2 {
		t.Fatalf("%+v %v", yt, err)
	}
	if g := yt[0]; g.Key != "yt:dQw4w9WgXcQ" || g.Uploader != "Rick Astley" || g.DurationS != 213 || !strings.HasSuffix(g.ThumbnailURL, "sqp=b") ||
		g.CanonicalURL != "https://www.youtube.com/watch?v=dQw4w9WgXcQ" {
		t.Errorf("%+v", g)
	}
	if yt[1].Key != "yt:liveliveliv" || yt[1].DurationS != 0 {
		t.Errorf("missing duration: %+v", yt[1])
	}
	sc, err := r.Search(context.Background(), "sc", "titre")
	if err != nil || len(sc) != 2 || sc[0].Key != "sc:1234567890" || sc[0].CanonicalURL != "https://soundcloud.com/artiste/titre" ||
		sc[0].DurationS != 245 || sc[1].Key != "sc:777" || sc[1].DurationS != 0 {
		t.Fatalf("%+v %v", sc, err)
	}
	if _, err := r.Search(context.Background(), "nd", "x"); err == nil {
		t.Error("nd accepted by the yt-dlp search")
	}
}

func TestSearchQueryIsOneArgument(t *testing.T) {
	r := fakeResolver(t)
	if _, err := r.Search(context.Background(), "yt", "--exec rm -rf /"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(r.Home, "args"))
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSpace(string(b)), "\n")
	want := []string{"--ignore-config", "--flat-playlist", "--skip-download", "-J", "--", "ytsearch10:--exec rm -rf /"}
	if strings.Join(args, "|") != strings.Join(want, "|") {
		t.Fatalf("args = %q", args)
	}
}
