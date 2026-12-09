// Package track validates user-supplied links and resolves their metadata.
package track

import (
	"errors"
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
	if len(raw) > 2048 || strings.ContainsFunc(raw, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return Ref{}, ErrInvalidURL
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Opaque != "" {
		return Ref{}, ErrInvalidURL
	}
	if esc := strings.ToLower(u.EscapedPath()); strings.Contains(esc, "%2f") || strings.Contains(esc, "%5c") {
		return Ref{}, ErrInvalidURL
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	segs := strings.Split(strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/"), "/")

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
