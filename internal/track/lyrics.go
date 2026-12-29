package track

import (
	"cmp"
	"context"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"teubby/internal/store"
)

// Line is one synced lyric line; T is seconds from the start of the track.
type Line struct {
	T    float64 `json:"t"`
	Text string  `json:"text"`
}

// Lyrics: Synced when timed lines exist, else Plain; both empty means none found.
type Lyrics struct {
	Synced []Line `json:"synced,omitempty"`
	Plain  string `json:"plain,omitempty"`
}

func (l Lyrics) empty() bool { return len(l.Synced) == 0 && strings.TrimSpace(l.Plain) == "" }

const (
	lyricsCacheMax = 500
	lyricsMaxLines = 1000
	lyricsMaxDiffS = 8 // LRCLIB result duration vs ours; YouTube videos run a bit longer
)

// LyricsFinder looks in Navidrome first (nd tracks), then LRCLIB. Results,
// misses included, are cached per track key; upstream errors are not.
type LyricsFinder struct {
	ND     *Navidrome // nil: skipped
	base   string     // LRCLIB; empty: skipped
	client *http.Client

	mu    sync.Mutex
	cache map[string]Lyrics
}

func NewLyricsFinder(lrclib string, nd *Navidrome) *LyricsFinder {
	return &LyricsFinder{ND: nd, base: strings.TrimSuffix(lrclib, "/"), client: newAPIClient(), cache: map[string]Lyrics{}}
}

// Find returns t's lyrics. shortcut: concurrent misses on one key each call
// upstream (a handful of users per room); add singleflight if that grows.
func (f *LyricsFinder) Find(ctx context.Context, t store.Track) (Lyrics, error) {
	f.mu.Lock()
	l, ok := f.cache[t.Key]
	f.mu.Unlock()
	if ok {
		return l, nil
	}
	var err error
	if t.Source == "nd" && f.ND != nil {
		l, _ = f.ND.Lyrics(ctx, t.SourceID) // logged there; an old Navidrome lacks the endpoint, so LRCLIB still gets a try
	}
	if l.empty() && f.base != "" {
		if l, err = f.lrclib(ctx, t); err != nil {
			return Lyrics{}, err
		}
	}
	f.mu.Lock()
	if len(f.cache) >= lyricsCacheMax {
		clear(f.cache)
	}
	f.cache[t.Key] = l
	f.mu.Unlock()
	return l, nil
}

type lrcResult struct {
	Duration     float64 `json:"duration"`
	Instrumental bool    `json:"instrumental"`
	PlainLyrics  string  `json:"plainLyrics"`
	SyncedLyrics string  `json:"syncedLyrics"`
}

// lrclib searches by artist and title; the first close-enough result with synced
// lyrics wins, else the first close-enough one with plain lyrics.
func (f *LyricsFinder) lrclib(ctx context.Context, t store.Track) (Lyrics, error) {
	artist, title := lyricsQuery(t)
	q := url.Values{"track_name": {title}}
	if artist != "" {
		q.Set("artist_name", artist)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", f.base+"/api/search?"+q.Encode(), nil)
	if err != nil {
		return Lyrics{}, ErrResolverBroken
	}
	req.Header.Set("User-Agent", mbUserAgent())
	var res []lrcResult
	code, err := doJSON(f.client, req, &res)
	if err != nil {
		return Lyrics{}, err
	}
	if code != http.StatusOK {
		return Lyrics{}, nil
	}
	var plain string
	for _, r := range res {
		if r.Instrumental || (t.DurationS > 0 && math.Abs(r.Duration-float64(t.DurationS)) > lyricsMaxDiffS) {
			continue
		}
		if s := parseLRC(r.SyncedLyrics); len(s) > 0 {
			return Lyrics{Synced: s}, nil
		}
		if plain == "" {
			plain = r.PlainLyrics
		}
	}
	return Lyrics{Plain: plain}, nil
}

var (
	lrcStamp   = regexp.MustCompile(`\[(\d{1,3}):(\d{1,2}(?:\.\d{1,3})?)\]`)
	brackets   = regexp.MustCompile(`\s*[(\[【][^)\]】]*[)\]】]`)
	uploaderRe = regexp.MustCompile(`(?i)\s*(- topic|vevo|official)\s*$`)
)

// parseLRC reads "[mm:ss.xx]text" lines (several stamps per line allowed);
// tag lines such as [ar:...] have no numeric stamp and are dropped.
func parseLRC(s string) []Line {
	var out []Line
	for _, raw := range strings.Split(s, "\n") {
		stamps := lrcStamp.FindAllStringSubmatchIndex(raw, -1)
		if len(stamps) == 0 {
			continue
		}
		text := strings.TrimSpace(raw[stamps[len(stamps)-1][1]:])
		for _, m := range stamps {
			mm, _ := strconv.Atoi(raw[m[2]:m[3]])
			ss, _ := strconv.ParseFloat(raw[m[4]:m[5]], 64)
			out = append(out, Line{T: float64(mm)*60 + ss, Text: text})
		}
		if len(out) >= lyricsMaxLines {
			break
		}
	}
	slices.SortStableFunc(out, func(a, b Line) int { return cmp.Compare(a.T, b.T) })
	return out
}

// lyricsQuery guesses artist and title. Navidrome tags are trusted as is; a
// YouTube title "Artist - Title (Official Video)" is split and its brackets dropped.
func lyricsQuery(t store.Track) (artist, title string) {
	if t.Source == "nd" {
		return t.Uploader, t.Title
	}
	title = strings.TrimSpace(brackets.ReplaceAllString(t.Title, ""))
	if i := strings.Index(title, "|"); i > 0 {
		title = strings.TrimSpace(title[:i])
	}
	if a, b, ok := strings.Cut(title, " - "); ok {
		return strings.TrimSpace(a), strings.TrimSpace(b)
	}
	return strings.TrimSpace(uploaderRe.ReplaceAllString(t.Uploader, "")), title
}
