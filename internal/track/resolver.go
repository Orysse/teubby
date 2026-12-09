package track

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"regexp"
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
	ctx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	select {
	case r.sem <- struct{}{}:
		defer func() { <-r.sem }()
	case <-ctx.Done():
		return store.Track{}, ErrTimeout
	}

	// No shell; "--" stops option parsing so an id like "-exec..." stays an argument.
	cmd := exec.CommandContext(ctx, r.Path, "--ignore-config", "--no-playlist", "--flat-playlist", "--skip-download", "-J", "--", ref.CanonicalURL)
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + r.Home}
	stdout := &capBuf{max: maxStdout, onOverflow: cancel}
	stderr := &capBuf{max: maxStderr}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	runErr := cmd.Run()
	log := slog.With("url", ref.CanonicalURL)
	switch {
	case stdout.over:
		log.Warn("yt-dlp output too large")
		return store.Track{}, ErrResolverBroken
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		log.Warn("yt-dlp timeout")
		return store.Track{}, ErrTimeout
	case runErr != nil:
		log.Warn("yt-dlp failed", "err", runErr, "stderr", stderr.String())
		if isUnavailable(stderr.String()) {
			return store.Track{}, ErrUnavailable
		}
		return store.Track{}, ErrResolverBroken
	}
	var out ytdlpOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		log.Warn("yt-dlp output is not JSON", "err", err)
		return store.Track{}, ErrResolverBroken
	}
	return toTrack(ref, out)
}

// shortcut: matches yt-dlp's English error strings, refresh when yt-dlp rewords them.
func isUnavailable(stderr string) bool {
	s := strings.ToLower(stderr)
	for _, m := range []string{"video unavailable", "private video", "has been removed", "is not available", "http error 404", "http error 410"} {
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
