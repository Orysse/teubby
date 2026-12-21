package track

import (
	"context"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"teubby/internal/store"
)

// YouTube is what the importer needs from yt-dlp (*Resolver in production).
type YouTube interface {
	Metadata(ctx context.Context, ref Ref) (store.Track, error)
	SearchTop5(ctx context.Context, query string) ([]store.Track, error)
	Playlist(ctx context.Context, ref PlaylistRef, limit int) (Playlist, error)
}

// Importer fetches playlists and matches their entries to playable tracks.
// ND and MB may be nil (step skipped); SP is nil when Spotify is not configured.
type Importer struct {
	YT YouTube
	ND *Navidrome
	MB *MusicBrainz
	DZ *Deezer
	SP *Spotify
}

// Fetch returns at most limit entries, in playlist order. spToken, when not
// nil, reads a Spotify playlist with that user token instead of the app token.
func (im *Importer) Fetch(ctx context.Context, ref PlaylistRef, limit int, spToken TokenFunc) (Playlist, error) {
	var p Playlist
	var err error
	mix := ref.IsMix()
	if mix {
		limit = min(limit, MixSize)
	}
	switch {
	case ref.Source == "yt":
		p, err = im.YT.Playlist(ctx, ref, limit)
	case ref.Source == "dz" && im.DZ != nil:
		p, err = im.DZ.Playlist(ctx, ref.ID, limit)
	case ref.Source == "sp" && im.SP != nil:
		p, err = im.SP.Playlist(ctx, ref.ID, limit, spToken)
	case ref.Source == "nd" && im.ND != nil:
		p, err = im.ND.Playlist(ctx, ref.ID, limit)
	default:
		return p, ErrSourceDisabled
	}
	if err != nil {
		return p, err
	}
	if len(p.Entries) == 0 {
		return p, ErrPlaylistUnavailable
	}
	if len(p.Entries) > limit {
		p.Entries, p.Truncated = p.Entries[:limit], !mix // a mix is always longer: not worth a warning
	}
	return p, nil
}

// Match finds a playable track for e: Navidrome, then MusicBrainz by ISRC,
// then a YouTube search filtered by duration. ok is false when nothing fits:
// a random video is never taken. Upstream errors only skip their step.
func (im *Importer) Match(ctx context.Context, e Entry) (store.Track, bool) {
	if im.ND != nil {
		ts, err := im.ND.search(ctx, e.Artist+" "+e.Title, "10")
		for _, t := range ts {
			if normTitle(t.Title) == normTitle(e.Title) && sameArtist(t.Uploader, e.Artist) && durationOK(e.DurationS, t.DurationS, true) {
				return t, true
			}
		}
		if err != nil {
			slog.Warn("import: navidrome match failed", "err", err)
		}
	}
	if im.MB != nil && e.ISRC != "" {
		if ref, ok := im.MB.YouTube(ctx, e.ISRC); ok {
			t, err := im.YT.Metadata(ctx, ref)
			if err == nil {
				return t, true
			}
			slog.Info("import: musicbrainz link not playable", "id", ref.ID, "err", err)
		}
	}
	ts, err := im.YT.SearchTop5(ctx, e.Artist+" - "+e.Title)
	if err != nil {
		slog.Warn("import: youtube search failed", "err", err)
		return store.Track{}, false
	}
	src := " " + fold(e.Title) + " "
	slices.SortStableFunc(ts, func(a, b store.Track) int { return penalty(a.Title, src) - penalty(b.Title, src) })
	for _, t := range ts {
		if durationOK(e.DurationS, t.DurationS, false) {
			return t, true
		}
	}
	return store.Track{}, false
}

// durationOK: within ±10 % or ±5 s, whichever is larger. unknownOK decides
// when either duration is unknown.
func durationOK(want, got int, unknownOK bool) bool {
	if want <= 0 || got <= 0 {
		return unknownOK
	}
	return abs(want-got) <= max(5, want/10)
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

var penalized = []string{"live", "cover", "karaoke", "remix", "sped up", "8d", "1 hour", "loop"}

// penalty is 1 when title has a penalized word that the source title (folded, space-padded) lacks.
func penalty(title, src string) int {
	t := " " + fold(title) + " "
	for _, w := range penalized {
		if strings.Contains(t, " "+w+" ") && !strings.Contains(src, " "+w+" ") {
			return 1
		}
	}
	return 0
}

// shortcut: Latin accents only, use golang.org/x/text/unicode/norm if non-Latin titles miss.
var accents = strings.NewReplacer(
	"à", "a", "á", "a", "â", "a", "ã", "a", "ä", "a", "å", "a", "æ", "ae", "ç", "c",
	"è", "e", "é", "e", "ê", "e", "ë", "e", "ì", "i", "í", "i", "î", "i", "ï", "i",
	"ñ", "n", "ò", "o", "ó", "o", "ô", "o", "õ", "o", "ö", "o", "ø", "o", "œ", "oe",
	"ù", "u", "ú", "u", "û", "u", "ü", "u", "ý", "y", "ÿ", "y", "ß", "ss")

// fold lowercases, strips accents and turns punctuation into single spaces.
func fold(s string) string {
	s = accents.Replace(strings.ToLower(s))
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ")
}

var (
	featRe    = regexp.MustCompile(`\s*[(\[]?\b(feat\.?|ft\.|featuring)\s.*$`)
	versionRe = regexp.MustCompile(`\s*[(\[][^)\]]*\b(remaster(ed)?|mono|stereo|deluxe|version|edit|anniversary|bonus)\b[^)\]]*[)\]]`)
	dashRe    = regexp.MustCompile(`\s+-\s+[^-]*\b(remaster(ed)?|mono|stereo|version|edit|anniversary)\b.*$`)
)

// normTitle drops "feat." parts and "(Remastered 2011)" / " - Radio Edit" style suffixes, then folds.
func normTitle(s string) string {
	s = strings.ToLower(s)
	s = featRe.ReplaceAllString(s, "")
	s = versionRe.ReplaceAllString(s, "")
	return fold(dashRe.ReplaceAllString(s, ""))
}

// sameArtist: the candidate's normalized artist is the source's primary artist,
// possibly followed by others ("A & B", "A, B").
func sameArtist(candidate, primary string) bool {
	c, p := fold(featRe.ReplaceAllString(strings.ToLower(candidate), "")), fold(featRe.ReplaceAllString(strings.ToLower(primary), ""))
	return p != "" && (c == p || strings.HasPrefix(c, p+" "))
}
