// Package track validates user-supplied links and resolves their metadata.
package track

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// Ref is a validated reference. For SoundCloud, ID is "<artist>/<title>"
// until the resolver returns the numeric track id.
type Ref struct {
	Source       string // "yt" or "sc"
	ID           string
	CanonicalURL string
}

var ErrInvalidURL = errors.New("invalid url")

var (
	ytID      = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	scSegment = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)
)

var ytHosts = map[string]bool{"youtube.com": true, "www.youtube.com": true, "m.youtube.com": true, "music.youtube.com": true}
var scHosts = map[string]bool{"soundcloud.com": true, "m.soundcloud.com": true}
var scReserved = map[string]bool{"sets": true, "likes": true, "reposts": true, "tracks": true, "albums": true, "popular-tracks": true, "spotlight": true, "comments": true}

// Parse validates an untrusted URL against a strict allowlist. Nothing that
// fails here may ever reach an external tool.
func Parse(raw string) (Ref, error) {
	u, host, segs, err := splitURL(raw)
	if err != nil {
		return Ref{}, err
	}

	yt := func(id string) (Ref, error) {
		if !ytID.MatchString(id) {
			return Ref{}, ErrInvalidURL
		}
		return Ref{Source: "yt", ID: id, CanonicalURL: "https://www.youtube.com/watch?v=" + id}, nil
	}
	switch {
	case ytHosts[host]:
		switch {
		case len(segs) == 1 && segs[0] == "watch":
			q, err := url.ParseQuery(u.RawQuery)
			if err != nil || len(q["v"]) == 0 {
				return Ref{}, ErrInvalidURL
			}
			return yt(q["v"][0])
		case len(segs) == 2 && (segs[0] == "shorts" || segs[0] == "embed"):
			return yt(segs[1])
		}
	case host == "youtu.be":
		if len(segs) == 1 {
			return yt(segs[0])
		}
	case scHosts[host]:
		if len(segs) == 2 && scSegment.MatchString(segs[0]) && scSegment.MatchString(segs[1]) && !scReserved[strings.ToLower(segs[1])] {
			id := strings.ToLower(segs[0] + "/" + segs[1])
			return Ref{Source: "sc", ID: id, CanonicalURL: "https://soundcloud.com/" + id}, nil
		}
	}
	return Ref{}, ErrInvalidURL
}

// splitURL runs the checks shared by Parse and ParsePlaylist: https only, no
// credentials, port or encoded slashes. It returns the lowercased host and the path segments.
func splitURL(raw string) (u *url.URL, host string, segs []string, err error) {
	if len(raw) > 2048 || strings.ContainsFunc(raw, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return nil, "", nil, ErrInvalidURL
	}
	u, err = url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Opaque != "" {
		return nil, "", nil, ErrInvalidURL
	}
	if esc := strings.ToLower(u.EscapedPath()); strings.Contains(esc, "%2f") || strings.Contains(esc, "%5c") {
		return nil, "", nil, ErrInvalidURL
	}
	host = strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	segs = strings.Split(strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/"), "/")
	return u, host, segs, nil
}

var (
	ErrInvalidKey = errors.New("invalid track key")
	ndID          = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// ParseKey validates an untrusted track key "<source>:<source_id>". The id
// may reach yt-dlp (yt) or a Navidrome URL (nd), so each source has a strict pattern.
func ParseKey(key string) (source, id string, err error) {
	source, id, _ = strings.Cut(key, ":")
	switch {
	case source == "yt" && ytID.MatchString(id),
		source == "sc" && scNumericID.MatchString(id),
		source == "nd" && ndID.MatchString(id):
		return source, id, nil
	}
	return "", "", ErrInvalidKey
}

// ValidNDID reports whether id is a well-formed Navidrome id.
func ValidNDID(id string) bool { return ndID.MatchString(id) }

var ndLink = regexp.MustCompile(`^/(album|playlist)/([A-Za-z0-9_-]{1,64})(?:/show)?/?$`)

// ParseNDLink reads a Navidrome web link to an album or a playlist
// (<host>/app/#/album/<id>/show). Only the id is kept: it is looked up on the
// configured Navidrome, never on the link's host. ID is "album:<id>" or "playlist:<id>".
func ParseNDLink(raw string) (PlaylistRef, bool) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return PlaylistRef{}, false
	}
	m := ndLink.FindStringSubmatch(u.Fragment)
	if m == nil {
		return PlaylistRef{}, false
	}
	return PlaylistRef{"nd", m[1] + ":" + m[2], u.Scheme + "://" + u.Host + "/app/#/" + m[1] + "/" + m[2] + "/show"}, true
}

// PlaylistRef is a validated playlist link: Source is "yt", "dz", "sp" or "nd".
type PlaylistRef struct {
	Source       string
	ID           string
	CanonicalURL string
}

// Both wrap ErrInvalidURL (code invalid_url) with a clearer message.
var (
	ErrInvalidPlaylistURL = fmt.Errorf("%w: unsupported playlist link", ErrInvalidURL)
	ErrShortLink          = fmt.Errorf("%w: deezer short link", ErrInvalidURL)
)

var (
	ytListID = regexp.MustCompile(`^[A-Za-z0-9_-]{2,64}$`)
	dzID     = regexp.MustCompile(`^[0-9]{1,20}$`)
	spID     = regexp.MustCompile(`^[A-Za-z0-9]{22}$`)
	langSeg  = regexp.MustCompile(`^[a-z]{2}$`)
	spIntl   = regexp.MustCompile(`^intl-[a-z]{2}$`)
)

// MixSize caps a YouTube mix import: a mix has no end.
const MixSize = 50

// IsMix tells a YouTube mix ("RD" list) from a real playlist.
func (p PlaylistRef) IsMix() bool { return p.Source == "yt" && strings.HasPrefix(p.ID, "RD") }

// ParsePlaylist validates an untrusted playlist URL against a strict allowlist.
// YouTube "RD" lists (mixes) are generated from a seed video: yt-dlp only lists
// them from a watch URL, so the seed is the v parameter or, for RD+video id,
// the id itself. A mix without a seed is refused.
func ParsePlaylist(raw string) (PlaylistRef, error) {
	u, host, segs, err := splitURL(raw)
	if err != nil {
		return PlaylistRef{}, ErrInvalidPlaylistURL
	}
	switch {
	case ytHosts[host] && len(segs) == 1 && (segs[0] == "playlist" || segs[0] == "watch"):
		q, err := url.ParseQuery(u.RawQuery)
		if err != nil || len(q["list"]) == 0 {
			break
		}
		id := q["list"][0]
		if !ytListID.MatchString(id) {
			break
		}
		if !strings.HasPrefix(id, "RD") {
			return PlaylistRef{"yt", id, "https://www.youtube.com/playlist?list=" + id}, nil
		}
		seed := q.Get("v")
		if !ytID.MatchString(seed) {
			seed = id[2:]
		}
		if ytID.MatchString(seed) {
			return PlaylistRef{"yt", id, "https://www.youtube.com/watch?v=" + seed + "&list=" + id}, nil
		}
	case host == "deezer.com" || host == "www.deezer.com":
		if len(segs) == 3 && langSeg.MatchString(segs[0]) {
			segs = segs[1:]
		}
		if len(segs) == 2 && segs[0] == "playlist" && dzID.MatchString(segs[1]) {
			return PlaylistRef{"dz", segs[1], "https://www.deezer.com/playlist/" + segs[1]}, nil
		}
	case host == "link.deezer.com" || host == "deezer.page.link":
		return PlaylistRef{}, ErrShortLink
	case host == "open.spotify.com":
		if len(segs) == 3 && spIntl.MatchString(segs[0]) {
			segs = segs[1:]
		}
		if len(segs) == 2 && segs[0] == "playlist" && spID.MatchString(segs[1]) {
			return PlaylistRef{"sp", segs[1], "https://open.spotify.com/playlist/" + segs[1]}, nil
		}
	}
	return PlaylistRef{}, ErrInvalidPlaylistURL
}
