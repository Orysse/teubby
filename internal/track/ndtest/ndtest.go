// Package ndtest is a fake Navidrome (Subsonic API) for tests.
package ndtest

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

const (
	User     = "teubby"
	Password = "s3cret"
	Audio    = "0123456789abcdefghij" // body of every stream
)

// Songs known to the fake. "html1" has a cover that is not an image.
var Songs = map[string]map[string]any{
	"song1": {"id": "song1", "title": "Song One", "artist": "Artist", "duration": 180, "coverArt": "mf-song1",
		"replayGain": map[string]any{"trackGain": -7.5, "albumGain": -9, "trackPeak": 0.98, "albumPeak": 1}},
	"nocover": {"id": "nocover", "title": "No Cover", "artist": "Artist", "duration": 60},
	"html1":   {"id": "html1", "title": "Bad Cover", "artist": "Artist", "duration": 60, "coverArt": "mf-html1", "replayGain": map[string]any{"albumGain": -12}},
}

// Album is the only album: two songs, a cover.
var Album = map[string]any{"id": "al1", "name": "First", "artist": "Artist", "coverArt": "al-al1", "songCount": 2, "duration": 240, "year": 2001,
	"song": []any{Songs["song1"], Songs["nocover"]}}

func reply(w http.ResponseWriter, body map[string]any) {
	body["status"] = "ok"
	json.NewEncoder(w).Encode(map[string]any{"subsonic-response": body})
}

func fail(w http.ResponseWriter, code int) {
	json.NewEncoder(w).Encode(map[string]any{"subsonic-response": map[string]any{"status": "failed", "error": map[string]any{"code": code, "message": "x"}}})
}

// New starts the fake. Requests with bad token auth get Subsonic error 40.
func New(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		sum := md5.Sum([]byte(Password + q.Get("s")))
		if q.Get("u") != User || q.Get("t") != hex.EncodeToString(sum[:]) || len(q.Get("s")) < 8 ||
			q.Get("v") != "1.16.1" || q.Get("c") != "teubby" || q.Get("f") != "json" {
			fail(w, 40)
			return
		}
		switch r.URL.Path {
		case "/rest/getSong":
			if s, ok := Songs[q.Get("id")]; ok {
				reply(w, map[string]any{"song": s})
				return
			}
			fail(w, 70)
		case "/rest/search3":
			if (q.Get("songCount") != "20" && q.Get("songCount") != "10") || (q.Get("albumCount") != "0" && q.Get("albumCount") != "6") || q.Get("artistCount") != "0" {
				fail(w, 10)
				return
			}
			reply(w, map[string]any{"searchResult3": map[string]any{"album": []any{Album, map[string]any{"id": "../x", "name": "Bad", "songCount": 1}},
				"song": []any{Songs["song1"], Songs["nocover"],
					map[string]any{"id": "../evil", "title": "Bad id"}}}})
		case "/rest/getAlbum":
			if q.Get("id") != "al1" {
				fail(w, 70)
				return
			}
			reply(w, map[string]any{"album": Album})
		case "/rest/getPlaylist":
			if q.Get("id") != "pl1" {
				fail(w, 70)
				return
			}
			reply(w, map[string]any{"playlist": map[string]any{"id": "pl1", "name": "Mix", "entry": []any{Songs["nocover"]}}})
		case "/rest/stream":
			if _, ok := Songs[q.Get("id")]; !ok || q.Get("format") != "raw" {
				fail(w, 70)
				return
			}
			w.Header().Set("Content-Type", "audio/mpeg")
			w.Header().Set("X-Upstream-Secret", "leak")
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader([]byte(Audio)))
		case "/rest/getCoverArt":
			switch q.Get("id") {
			case "mf-song1":
				w.Header().Set("Content-Type", "image/jpeg")
				w.Write([]byte("JPEG"))
			case "mf-html1":
				w.Header().Set("Content-Type", "text/html")
				w.Write([]byte("<script>"))
			default:
				fail(w, 70)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}
