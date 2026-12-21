package ws

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"teubby/internal/store"
	"teubby/internal/track"
)

const (
	recentMax = 500
	recentTTL = 10 * time.Minute
)

// recentCache remembers what recent search results need later: the permalink
// of sc results (to resolve them by key) and the coverArt id of nd results.
type recentCache struct {
	mu sync.Mutex
	m  map[string]recentEntry
}

type recentEntry struct {
	val string
	at  time.Time
}

func (c *recentCache) put(key, val string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]recentEntry{}
	}
	if _, ok := c.m[key]; !ok && len(c.m) >= recentMax {
		oldest := ""
		for k, e := range c.m {
			if now.Sub(e.at) > recentTTL {
				delete(c.m, k)
			} else if oldest == "" || e.at.Before(c.m[oldest].at) {
				oldest = k
			}
		}
		if len(c.m) >= recentMax {
			delete(c.m, oldest)
		}
	}
	c.m[key] = recentEntry{val, now}
}

func (c *recentCache) get(key string, now time.Time) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	return e.val, ok && now.Sub(e.at) <= recentTTL
}

// cleanQuery trims q and checks it is 1 to 100 runes without control characters.
func cleanQuery(q string) (string, bool) {
	q = strings.TrimSpace(q)
	n := utf8.RuneCountInString(q)
	return q, utf8.ValidString(q) && n >= 1 && n <= 100 && !strings.ContainsFunc(q, unicode.IsControl)
}

func (h *Hub) search(ctx context.Context, c *conn, m *Search) {
	q, ok := cleanQuery(m.Query)
	if !ok || (m.Source != "yt" && m.Source != "sc" && m.Source != "nd") {
		h.sendError(c, m.RequestID, ErrBadMessage)
		return
	}
	if m.Source == "nd" && h.ND == nil {
		h.sendError(c, m.RequestID, track.ErrSourceDisabled)
		return
	}
	h.exclusive(c, m.RequestID, h.searching, func() {
		var ts []store.Track
		var als []track.Album
		var err error
		if m.Source == "nd" {
			ts, als, err = h.ND.Search(ctx, q)
		} else {
			ts, err = h.Resolver.Search(ctx, m.Source, q)
		}
		if err != nil {
			h.sendError(c, m.RequestID, err)
			return
		}
		now := h.Now()
		res := make([]SearchResult, 0, len(ts))
		for _, t := range ts {
			switch t.Source {
			case "sc":
				h.recent.put(t.Key, t.CanonicalURL, now)
			case "nd":
				h.recent.put(t.Key, t.CoverID, now)
			}
			res = append(res, SearchResult{t.Key, trackView(t)})
		}
		var albums []AlbumResult
		for _, a := range als {
			thumb := ""
			if a.CoverID != "" { // the cover endpoint looks ids up here, album ids as well as song ids
				h.recent.put("nd:"+a.ID, a.CoverID, now)
				thumb = "/api/nd/cover/" + a.ID
			}
			albums = append(albums, AlbumResult{a.ID, a.Name, a.Artist, a.SongCount, a.DurationS, a.Year, thumb, a.URL})
		}
		c.enqueue(SearchResults{hdr("search_results"), m.RequestID, m.Source, res, albums})
	})
}

// trackFor returns the track of a URL, or of a key ("<source>:<id>"): from the
// tracks table when known, otherwise resolved with the same checks as a URL.
func (h *Hub) trackFor(ctx context.Context, rawURL, key string) (store.Track, error) {
	if key == "" {
		return h.resolve(ctx, rawURL)
	}
	src, id, err := track.ParseKey(key)
	if err != nil {
		return store.Track{}, err
	}
	if src == "nd" && h.ND == nil {
		return store.Track{}, track.ErrSourceDisabled
	}
	t, err := h.Store.Track(ctx, key)
	if !errors.Is(err, store.ErrNotFound) {
		return t, err
	}
	switch src {
	case "nd":
		return h.ND.Song(ctx, id)
	case "yt":
		return h.resolve(ctx, "https://www.youtube.com/watch?v="+id)
	}
	if u, ok := h.recent.get(key, h.Now()); ok { // sc: the permalink comes from a recent search
		return h.resolve(ctx, u)
	}
	return store.Track{}, store.ErrNotFound
}

// NDCover returns the coverArt id of a Navidrome song the server knows, from
// the tracks table or a recent search. ok is false otherwise or without a cover.
func (h *Hub) NDCover(ctx context.Context, id string) (string, bool) {
	if c, ok := h.recent.get("nd:"+id, h.Now()); ok && c != "" {
		return c, true
	}
	t, err := h.Store.Track(ctx, "nd:"+id)
	return t.CoverID, err == nil && t.CoverID != ""
}
