package track

import (
	"cmp"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"teubby/internal/store"
)

// ErrSourceDisabled: the nd source is used while Navidrome is not configured.
var ErrSourceDisabled = errors.New("source disabled")

const (
	ndMaxJSON  = 1 << 20
	ndTimeout  = 10 * time.Second
	ndAPIVer   = "1.16.1"
	ndClientID = "teubby"
)

// Navidrome talks to a Navidrome server through the Subsonic API with a
// service account. Request URLs carry the auth token: never log them.
type Navidrome struct {
	base, user, password string
	client               *http.Client
	DefaultGainDB        float64 // gain of songs without ReplayGain data
}

// NewNavidrome returns nil when base is empty: the nd source is disabled.
func NewNavidrome(base, user, password string) *Navidrome {
	if base == "" {
		return nil
	}
	return &Navidrome{base: strings.TrimSuffix(base, "/"), user: user, password: password, DefaultGainDB: -6, client: &http.Client{
		Transport: &http.Transport{
			DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: ndTimeout,
			IdleConnTimeout:       90 * time.Second,
			MaxIdleConnsPerHost:   4,
		},
		// No redirects at all: the token must never be sent anywhere else.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// BaseURL is the configured server URL, without trailing slash.
func (n *Navidrome) BaseURL() string { return n.base }

// get sends GET /rest/<endpoint> with token auth: t = md5(password + salt), a fresh salt per request.
func (n *Navidrome) get(ctx context.Context, endpoint string, q url.Values, header http.Header) (*http.Response, error) {
	salt := make([]byte, 8)
	rand.Read(salt)
	s := hex.EncodeToString(salt)
	sum := md5.Sum([]byte(n.password + s))
	q.Set("u", n.user)
	q.Set("t", hex.EncodeToString(sum[:]))
	q.Set("s", s)
	q.Set("v", ndAPIVer)
	q.Set("c", ndClientID)
	q.Set("f", "json")
	req, err := http.NewRequestWithContext(ctx, "GET", n.base+"/rest/"+endpoint+"?"+q.Encode(), nil)
	if err != nil {
		return nil, ErrResolverBroken
	}
	for k, v := range header {
		req.Header[k] = v
	}
	resp, err := n.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // url.Error prints the URL, token included
		}
		slog.Warn("navidrome request failed", "endpoint", endpoint, "err", err)
		if ctx.Err() != nil {
			return nil, ErrTimeout
		}
		return nil, ErrResolverBroken
	}
	return resp, nil
}

type ndSong struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Artist   string `json:"artist"`
	Duration int    `json:"duration"`
	CoverArt string `json:"coverArt"`
	// OpenSubsonic. The peaks are not read: we only ever attenuate, so nothing can clip.
	ReplayGain *struct {
		TrackGain *float64 `json:"trackGain"`
		AlbumGain *float64 `json:"albumGain"`
	} `json:"replayGain"`
}

// gainDB aligns ReplayGain 2 (-18 LUFS) with YouTube (about -14 LUFS): the
// track gain + 4 dB, else the album gain + 4 dB, else def; clamped to [-20, 0].
func (s ndSong) gainDB(def float64) *float64 {
	g := def
	if rg := s.ReplayGain; rg != nil && rg.TrackGain != nil {
		g = *rg.TrackGain + 4
	} else if rg != nil && rg.AlbumGain != nil {
		g = *rg.AlbumGain + 4
	}
	g = min(max(g, -20), 0)
	return &g
}

// ndList is an album (songs in song) or a playlist (songs in entry).
type ndList struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Artist    string   `json:"artist"`
	CoverArt  string   `json:"coverArt"`
	SongCount int      `json:"songCount"`
	Duration  int      `json:"duration"`
	Year      int      `json:"year"`
	Song      []ndSong `json:"song"`
	Entry     []ndSong `json:"entry"`
}

// Album is an album search result. CoverID is for the cover endpoint, keyed by the album id.
type Album struct {
	ID, Name, Artist, CoverID, URL string
	SongCount, DurationS, Year     int
}

type ndResponse struct {
	R struct {
		Status string `json:"status"`
		Error  struct {
			Code int `json:"code"`
		} `json:"error"`
		Song          *ndSong `json:"song"`
		Album         *ndList `json:"album"`
		Playlist      *ndList `json:"playlist"`
		LyricsList    *struct {
			StructuredLyrics []struct {
				Synced bool    `json:"synced"`
				Offset float64 `json:"offset"` // ms
				Line   []struct {
					Start float64 `json:"start"` // ms
					Value string  `json:"value"`
				} `json:"line"`
			} `json:"structuredLyrics"`
		} `json:"lyricsList"`
		SearchResult3 struct {
			Song  []ndSong `json:"song"`
			Album []ndList `json:"album"`
		} `json:"searchResult3"`
	} `json:"subsonic-response"`
}

func (n *Navidrome) getJSON(ctx context.Context, endpoint string, q url.Values) (ndResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, ndTimeout)
	defer cancel()
	var out ndResponse
	resp, err := n.get(ctx, endpoint, q, nil)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, ndMaxJSON+1))
	switch {
	case err != nil:
		slog.Warn("navidrome read failed", "endpoint", endpoint, "err", err)
		return out, ErrResolverBroken
	case resp.StatusCode != http.StatusOK || len(b) > ndMaxJSON || json.Unmarshal(b, &out) != nil:
		slog.Warn("navidrome bad response", "endpoint", endpoint, "status", resp.StatusCode, "bytes", len(b))
		return out, ErrResolverBroken
	case out.R.Status != "ok":
		slog.Warn("navidrome error", "endpoint", endpoint, "code", out.R.Error.Code)
		if out.R.Error.Code == 70 { // data not found
			return out, ErrUnavailable
		}
		return out, ErrResolverBroken
	}
	return out, nil
}

// toTrack maps a song; ok is false for ids that do not pass ValidNDID.
func (n *Navidrome) toTrack(s ndSong) (store.Track, bool) {
	if !ValidNDID(s.ID) {
		return store.Track{}, false
	}
	t := store.Track{Key: "nd:" + s.ID, Source: "nd", SourceID: s.ID, CanonicalURL: n.base + "/app/#/song/" + s.ID,
		Title: s.Title, Uploader: s.Artist, DurationS: max(s.Duration, 0), FetchedAt: time.Now().Unix(),
		GainDB: s.gainDB(n.DefaultGainDB)}
	if s.CoverArt != "" {
		t.CoverID, t.ThumbnailURL = s.CoverArt, "/api/nd/cover/"+s.ID
	}
	if t.Title == "" {
		t.Title = s.ID
	}
	return t, true
}

// Song resolves a song id (validated with ValidNDID) through getSong.
func (n *Navidrome) Song(ctx context.Context, id string) (store.Track, error) {
	out, err := n.getJSON(ctx, "getSong", url.Values{"id": {id}})
	if err != nil {
		return store.Track{}, err
	}
	if out.R.Song == nil || out.R.Song.ID != id {
		return store.Track{}, ErrResolverBroken
	}
	t, _ := n.toTrack(*out.R.Song)
	if t.DurationS <= 0 {
		return store.Track{}, ErrNoDuration
	}
	return t, nil
}

// Search returns up to 20 songs and 6 albums; CoverID is set for the cover endpoint.
func (n *Navidrome) Search(ctx context.Context, query string) ([]store.Track, []Album, error) {
	return n.searchN(ctx, query, "20", "6")
}

func (n *Navidrome) search(ctx context.Context, query, count string) ([]store.Track, error) {
	ts, _, err := n.searchN(ctx, query, count, "0")
	return ts, err
}

func (n *Navidrome) searchN(ctx context.Context, query, songs, albums string) ([]store.Track, []Album, error) {
	out, err := n.getJSON(ctx, "search3", url.Values{"query": {query}, "songCount": {songs}, "albumCount": {albums}, "artistCount": {"0"}})
	if err != nil {
		return nil, nil, err
	}
	res := []store.Track{}
	for _, s := range out.R.SearchResult3.Song {
		if t, ok := n.toTrack(s); ok {
			res = append(res, t)
		}
	}
	var als []Album
	for _, a := range out.R.SearchResult3.Album {
		if ValidNDID(a.ID) && a.SongCount > 0 {
			als = append(als, Album{a.ID, cmp.Or(a.Name, a.ID), a.Artist, a.CoverArt, n.base + "/app/#/album/" + a.ID + "/show",
				a.SongCount, max(a.Duration, 0), a.Year})
		}
	}
	return res, als, nil
}

// Playlist reads an album or a playlist (id "album:<id>" or "playlist:<id>",
// from ParseNDLink): up to limit+1 entries, each already a playable track.
// Playlists are those the service account can see (its own and public ones).
func (n *Navidrome) Playlist(ctx context.Context, id string, limit int) (Playlist, error) {
	kind, id, _ := strings.Cut(id, ":")
	endpoint := map[string]string{"album": "getAlbum", "playlist": "getPlaylist"}[kind]
	if endpoint == "" || !ValidNDID(id) {
		return Playlist{}, ErrInvalidPlaylistURL
	}
	out, err := n.getJSON(ctx, endpoint, url.Values{"id": {id}})
	if errors.Is(err, ErrUnavailable) {
		return Playlist{}, ErrPlaylistUnavailable
	} else if err != nil {
		return Playlist{}, err
	}
	l := cmp.Or(out.R.Album, out.R.Playlist)
	if l == nil {
		return Playlist{}, ErrPlaylistUnavailable
	}
	p := Playlist{Name: l.Name}
	if kind == "album" && l.Artist != "" {
		p.Name = l.Artist + " – " + l.Name
	}
	for i, s := range append(l.Song, l.Entry...) {
		if i > limit {
			break
		}
		en := Entry{Artist: s.Artist, Title: s.Title, DurationS: s.Duration}
		if t, ok := n.toTrack(s); ok && t.DurationS > 0 {
			en.Track = &t
		}
		p.Entries = append(p.Entries, en)
	}
	return p, nil
}

// Stream opens rest/stream for a song id, forwarding rangeHeader. The caller closes the body.
func (n *Navidrome) Stream(ctx context.Context, id, rangeHeader string) (*http.Response, error) {
	h := http.Header{}
	if rangeHeader != "" {
		h.Set("Range", rangeHeader)
	}
	return n.get(ctx, "stream", url.Values{"id": {id}, "format": {"raw"}}, h)
}

// Cover opens rest/getCoverArt at 300 px. The caller bounds ctx and closes the body.
func (n *Navidrome) Cover(ctx context.Context, coverID string) (*http.Response, error) {
	return n.get(ctx, "getCoverArt", url.Values{"id": {coverID}, "size": {"300"}}, nil)
}

// Lyrics reads the song's embedded or sidecar lyrics (OpenSubsonic
// getLyricsBySongId), synced ones first. Unknown song or no lyrics: empty, nil.
func (n *Navidrome) Lyrics(ctx context.Context, id string) (Lyrics, error) {
	out, err := n.getJSON(ctx, "getLyricsBySongId", url.Values{"id": {id}})
	if errors.Is(err, ErrUnavailable) {
		return Lyrics{}, nil
	}
	if err != nil || out.R.LyricsList == nil {
		return Lyrics{}, err
	}
	var plain []string
	for _, s := range out.R.LyricsList.StructuredLyrics {
		if s.Synced {
			var l Lyrics
			for _, ln := range s.Line[:min(len(s.Line), lyricsMaxLines)] {
				l.Synced = append(l.Synced, Line{T: max(ln.Start+s.Offset, 0) / 1000, Text: ln.Value})
			}
			if len(l.Synced) > 0 {
				return l, nil
			}
		}
		for _, ln := range s.Line {
			plain = append(plain, ln.Value)
		}
		if len(plain) > 0 {
			break
		}
	}
	return Lyrics{Plain: strings.Join(plain[:min(len(plain), lyricsMaxLines)], "\n")}, nil
}
