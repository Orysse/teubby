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
