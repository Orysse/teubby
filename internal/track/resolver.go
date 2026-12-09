package track

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"teubby/internal/store"
)

var (
	ErrLive           = errors.New("live or premiere")
	ErrNotEmbeddable  = errors.New("not embeddable")
	ErrNoDuration     = errors.New("no duration")
	ErrPreviewOnly    = errors.New("soundcloud preview only")
	ErrUnavailable    = errors.New("unavailable")
	ErrTimeout        = errors.New("resolver timeout")
	ErrResolverBroken = errors.New("resolver broken")
)

const (
	maxStdout = 5 << 20
	maxStderr = 64 << 10
)

var scNumericID = regexp.MustCompile(`^[0-9]{1,20}$`)

// Resolver runs yt-dlp to fetch metadata, at most 2 calls at a time.
type Resolver struct {
	Path    string
	Home    string // HOME for yt-dlp (its cache), the service state dir
	Timeout time.Duration
	sem     chan struct{}
}

func NewResolver(path string) *Resolver {
	return &Resolver{Path: path, Home: os.Getenv("HOME"), Timeout: 20 * time.Second, sem: make(chan struct{}, 2)}
}

// capBuf keeps at most max bytes. Past that it discards, flags overflow and
// calls onOverflow so the process gets killed instead of blocking on a full pipe.
type capBuf struct {
	bytes.Buffer
	max        int
	over       bool
	onOverflow func()
}

func (c *capBuf) Write(p []byte) (int, error) {
	if room := c.max - c.Len(); len(p) > room {
		c.Buffer.Write(p[:max(room, 0)])
		if !c.over && c.onOverflow != nil {
			c.onOverflow()
		}
		c.over = true
		return len(p), nil
	}
	return c.Buffer.Write(p)
}

type ytdlpOutput struct {
	ID              json.RawMessage `json:"id"` // string for YouTube, sometimes a number for SoundCloud
	Title           string          `json:"title"`
	Uploader        string          `json:"uploader"`
	Duration        *float64        `json:"duration"`
	Thumbnail       string          `json:"thumbnail"`
	LiveStatus      string          `json:"live_status"`
	PlayableInEmbed *bool           `json:"playable_in_embed"`
	Formats         []struct {
		FormatID string `json:"format_id"`
	} `json:"formats"`
}

// Metadata resolves ref with yt-dlp. ref must come from Parse.
func (r *Resolver) Metadata(ctx context.Context, ref Ref) (store.Track, error) {
	var out ytdlpOutput
	if err := r.run(ctx, &out, []string{"--no-playlist"}, ref.CanonicalURL); err != nil {
		return store.Track{}, err
	}
	return toTrack(ref, out)
}

// run calls yt-dlp with target as its only positional argument and decodes its JSON into out.
func (r *Resolver) run(ctx context.Context, out any, opts []string, target string) error {
	ctx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	select {
	case r.sem <- struct{}{}:
		defer func() { <-r.sem }()
	case <-ctx.Done():
		return ErrTimeout
	}

	// No shell; "--" stops option parsing so a target like "-exec..." stays an argument.
	args := append(append([]string{"--ignore-config"}, opts...), "--flat-playlist", "--skip-download", "-J", "--", target)
	cmd := exec.CommandContext(ctx, r.Path, args...)
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + r.Home}
	stdout := &capBuf{max: maxStdout, onOverflow: cancel}
	stderr := &capBuf{max: maxStderr}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	runErr := cmd.Run()
	log := slog.With("url", target)
	switch {
	case stdout.over:
		log.Warn("yt-dlp output too large")
		return ErrResolverBroken
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		log.Warn("yt-dlp timeout")
		return ErrTimeout
	case runErr != nil:
		log.Warn("yt-dlp failed", "err", runErr, "stderr", stderr.String())
		if isUnavailable(stderr.String()) {
			return ErrUnavailable
		}
		return ErrResolverBroken
	}
	if err := json.Unmarshal(stdout.Bytes(), out); err != nil {
		log.Warn("yt-dlp output is not JSON", "err", err)
		return ErrResolverBroken
	}
	return nil
}

// shortcut: matches yt-dlp's English error strings, refresh when yt-dlp rewords them.
func isUnavailable(stderr string) bool {
	s := strings.ToLower(stderr)
	for _, m := range []string{"video unavailable", "private video", "has been removed", "is not available", "does not exist", "http error 404", "http error 410"} {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

func toTrack(ref Ref, out ytdlpOutput) (store.Track, error) {
	switch out.LiveStatus {
	case "is_live", "is_upcoming", "post_live":
		return store.Track{}, ErrLive
	}
	if out.PlayableInEmbed != nil && !*out.PlayableInEmbed {
		return store.Track{}, ErrNotEmbeddable
	}
	if out.Duration == nil || *out.Duration <= 0 || math.IsNaN(*out.Duration) || *out.Duration > 1e7 {
		return store.Track{}, ErrNoDuration
	}
	dur := int(math.Round(*out.Duration))
	id := strings.Trim(string(out.ID), `"`)
	t := store.Track{
		Source:       ref.Source,
		CanonicalURL: ref.CanonicalURL,
		Title:        out.Title,
		Uploader:     out.Uploader,
		DurationS:    dur,
		ThumbnailURL: out.Thumbnail,
		FetchedAt:    time.Now().Unix(),
	}
	switch ref.Source {
	case "yt":
		if id != ref.ID {
			return store.Track{}, ErrResolverBroken
		}
	case "sc":
		if !scNumericID.MatchString(id) {
			return store.Track{}, ErrResolverBroken
		}
		if dur <= 30 {
			return store.Track{}, ErrPreviewOnly
		}
		for _, f := range out.Formats {
			if strings.Contains(f.FormatID, "preview") {
				return store.Track{}, ErrPreviewOnly
			}
		}
	}
	if !strings.HasPrefix(t.ThumbnailURL, "https://") {
		t.ThumbnailURL = ""
	}
	if t.Title == "" {
		t.Title = ref.CanonicalURL
	}
	t.SourceID, t.Key = id, ref.Source+":"+id
	return t, nil
}

type ytdlpEntry struct {
	ID         json.RawMessage `json:"id"`
	URL        string          `json:"url"`
	WebpageURL string          `json:"webpage_url"`
	Title      string          `json:"title"`
	Uploader   string          `json:"uploader"`
	Channel    string          `json:"channel"`
	Duration   *float64        `json:"duration"`
	Thumbnails []struct {
		URL string `json:"url"`
	} `json:"thumbnails"`
}

type searchOutput struct {
	Title   string       `json:"title"` // the playlist title, for Playlist
	Entries []ytdlpEntry `json:"entries"`
}

var searchPrefix = map[string]string{"yt": "ytsearch10:", "sc": "scsearch10:"}

// Search returns up to 10 yt or sc results for query. Only entries whose URL
// passes Parse are kept; the tracks are not validated (embeddable, live,
// preview): adding one resolves it in full. DurationS is 0 when unknown.
func (r *Resolver) Search(ctx context.Context, source, query string) ([]store.Track, error) {
	prefix, ok := searchPrefix[source]
	if !ok {
		return nil, ErrInvalidKey
	}
	return r.search(ctx, source, prefix+query)
}

// SearchTop5 is Search for playlist matching: the first 5 YouTube results.
func (r *Resolver) SearchTop5(ctx context.Context, query string) ([]store.Track, error) {
	return r.search(ctx, "yt", "ytsearch5:"+query)
}

func (r *Resolver) search(ctx context.Context, source, target string) ([]store.Track, error) {
	var out searchOutput
	// The query sits after "--" and inside the prefix: it can never become an option.
	if err := r.run(ctx, &out, nil, target); err != nil {
		return nil, err
	}
	res := []store.Track{}
	for _, e := range out.Entries {
		if t, ok := e.track(source); ok {
			res = append(res, t)
		}
	}
	return res, nil
}

// track maps a flat entry; ok is false unless its URL passes Parse for source and matches its id.
func (e ytdlpEntry) track(source string) (store.Track, bool) {
	ref, err := Parse(e.WebpageURL)
	if err != nil {
		if ref, err = Parse(e.URL); err != nil {
			return store.Track{}, false
		}
	}
	id := strings.Trim(string(e.ID), `"`)
	if ref.Source != source || (source == "yt" && id != ref.ID) || (source == "sc" && !scNumericID.MatchString(id)) {
		return store.Track{}, false
	}
	t := store.Track{Key: source + ":" + id, Source: source, SourceID: id, CanonicalURL: ref.CanonicalURL,
		Title: e.Title, Uploader: cmp.Or(e.Uploader, e.Channel)}
	if d := e.Duration; d != nil && *d > 0 && *d < 1e7 {
		t.DurationS = int(math.Round(*d))
	}
	for _, th := range e.Thumbnails {
		if strings.HasPrefix(th.URL, "https://") {
			t.ThumbnailURL = th.URL // yt-dlp lists them smallest first
		}
	}
	if t.Title == "" {
		t.Title = t.CanonicalURL
	}
	return t, true
}

// Playlist lists a YouTube playlist with --flat-playlist: up to limit+1
// entries, so the caller can tell it was truncated. Entries keep their flat
// metadata and are NOT resolved one by one (that would be one yt-dlp call per
// track): embeddability is only checked at play time, where a failure is
// skipped as for any track. Entries without a valid id or a duration (deleted,
// private, live) get a nil Track and are reported as unmatched.
func (r *Resolver) Playlist(ctx context.Context, ref PlaylistRef, limit int) (Playlist, error) {
	var out searchOutput
	err := r.run(ctx, &out, []string{"--playlist-end", strconv.Itoa(limit + 1)}, ref.CanonicalURL)
	if errors.Is(err, ErrUnavailable) {
		return Playlist{}, ErrPlaylistUnavailable
	}
	if err != nil {
		return Playlist{}, err
	}
	p := Playlist{Name: out.Title}
	for _, e := range out.Entries {
		en := Entry{Artist: cmp.Or(e.Uploader, e.Channel), Title: e.Title}
		if t, ok := e.track("yt"); ok && t.DurationS > 0 {
			en.Track, en.DurationS = &t, t.DurationS
		}
		p.Entries = append(p.Entries, en)
	}
	return p, nil
}
