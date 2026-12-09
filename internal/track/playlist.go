package track

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"teubby/internal/store"
)

// ErrPlaylistUnavailable: the playlist does not exist, is private, or (Spotify)
// is an editorial or algorithmic playlist that new apps cannot read.
var ErrPlaylistUnavailable = errors.New("playlist unavailable")

// Version goes into the MusicBrainz User-Agent; nix/package.nix sets it from VERSION.
var Version = "dev"

const (
	apiMaxBody = 5 << 20
	apiTimeout = 15 * time.Second
)

// Entry is one playlist track. YouTube entries carry their Track (nil when the
// video is unusable); Deezer and Spotify entries go through Importer.Match.
type Entry struct {
	Artist, Title string
	DurationS     int
	ISRC          string
	Track         *store.Track
}

type Playlist struct {
	Name      string
	Entries   []Entry
	Truncated bool // the playlist had more entries than the limit
}

var isrcRe = regexp.MustCompile(`^[A-Z]{2}[A-Z0-9]{3}[0-9]{7}$`)

func cleanISRC(s string) string {
	if s = strings.ToUpper(s); isrcRe.MatchString(s) {
		return s
	}
	return ""
}

// newAPIClient: overall timeout, and redirects only within the same host.
func newAPIClient() *http.Client {
	return &http.Client{Timeout: apiTimeout, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 || req.URL.Host != via[0].URL.Host || req.URL.Scheme != via[0].URL.Scheme {
			return http.ErrUseLastResponse
		}
		return nil
	}}
}

// doJSON sends req and, on 200, decodes a body of at most 5 MB into out (a
// narrow struct). Other statuses are returned with a nil error for the caller
// to map. Only the host and path are logged: never the headers (tokens).
func doJSON(c *http.Client, req *http.Request, out any) (int, error) {
	log := slog.With("host", req.URL.Host, "path", req.URL.Path)
	resp, err := c.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		log.Warn("api request failed", "err", err)
		if req.Context().Err() != nil {
			return 0, ErrTimeout
		}
		return 0, ErrResolverBroken
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, apiMaxBody+1))
	if err != nil || len(b) > apiMaxBody {
		log.Warn("api read failed or body too large", "err", err, "bytes", len(b))
		return resp.StatusCode, ErrResolverBroken
	}
	if resp.StatusCode != http.StatusOK {
		log.Warn("api status", "status", resp.StatusCode)
		return resp.StatusCode, nil
	}
	if err := json.Unmarshal(b, out); err != nil {
		log.Warn("api answer is not the expected JSON", "err", err)
		return resp.StatusCode, ErrResolverBroken
	}
	return resp.StatusCode, nil
}

// --- Deezer (public API, no key) ---

type Deezer struct {
	base   string
	client *http.Client
}

func NewDeezer(base string) *Deezer {
	return &Deezer{base: strings.TrimSuffix(base, "/"), client: newAPIClient()}
}

type dzError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// get decodes path into out. Deezer answers errors with 200 and an "error" object.
func (d *Deezer) get(ctx context.Context, path string, q url.Values, out any) error {
	var e struct {
		Error *dzError `json:"error"`
	}
	var raw json.RawMessage
	req, err := http.NewRequestWithContext(ctx, "GET", d.base+path+"?"+q.Encode(), nil)
	if err != nil {
		return ErrResolverBroken
	}
	status, err := doJSON(d.client, req, &raw)
	switch {
	case err != nil:
		return err
	case status != http.StatusOK:
		return ErrResolverBroken
	case json.Unmarshal(raw, &e) == nil && e.Error != nil:
		slog.Warn("deezer error", "path", path, "code", e.Error.Code, "message", e.Error.Message)
		if e.Error.Code == 800 { // "no data": unknown or private playlist
			return ErrPlaylistUnavailable
		}
		return ErrResolverBroken
	case json.Unmarshal(raw, out) != nil:
		return ErrResolverBroken
	}
	return nil
}

// Playlist returns the playlist title and up to limit+1 entries (so the caller
// can tell it was truncated). Track objects carry "isrc" (checked against the
// live API), so Deezer entries go through the MusicBrainz step too.
func (d *Deezer) Playlist(ctx context.Context, id string, limit int) (Playlist, error) {
	var head struct {
		Title string `json:"title"`
	}
	if err := d.get(ctx, "/playlist/"+id, url.Values{}, &head); err != nil {
		return Playlist{}, err
	}
	p := Playlist{Name: head.Title}
	for index := 0; len(p.Entries) <= limit; {
		var page struct {
			Data []struct {
				Title    string `json:"title"`
				Duration int    `json:"duration"`
				ISRC     string `json:"isrc"`
				Artist   struct {
					Name string `json:"name"`
				} `json:"artist"`
			} `json:"data"`
			Next string `json:"next"`
		}
		if err := d.get(ctx, "/playlist/"+id+"/tracks", url.Values{"limit": {"100"}, "index": {strconv.Itoa(index)}}, &page); err != nil {
			return Playlist{}, err
		}
		for _, t := range page.Data {
			p.Entries = append(p.Entries, Entry{Artist: t.Artist.Name, Title: t.Title, DurationS: max(t.Duration, 0), ISRC: cleanISRC(t.ISRC)})
		}
		if len(page.Data) == 0 || page.Next == "" {
			break
		}
		index += len(page.Data) // our own paging: Deezer's "next" URL is never followed
	}
	return p, nil
}

// --- Spotify (Web API, client credentials) ---

type Spotify struct {
	id, secret    string
	accounts, api string
	client        *http.Client

	mu    sync.Mutex
	token string // never logged
	exp   time.Time
}

// NewSpotify returns nil when id or secret is empty: Spotify imports are disabled.
func NewSpotify(id, secret, accountsBase, apiBase string) *Spotify {
	if id == "" || secret == "" {
		return nil
	}
	return &Spotify{id: id, secret: secret, accounts: strings.TrimSuffix(accountsBase, "/"),
		api: strings.TrimSuffix(apiBase, "/"), client: newAPIClient()}
}

// bearer returns the cached app token, fetching a new one when it is about to expire.
func (s *Spotify) bearer(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token != "" && time.Now().Before(s.exp) {
		return s.token, nil
	}
	req, err := http.NewRequestWithContext(ctx, "POST", s.accounts+"/api/token",
		strings.NewReader(url.Values{"grant_type": {"client_credentials"}}.Encode()))
	if err != nil {
		return "", ErrResolverBroken
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(s.id, s.secret)
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if status, err := doJSON(s.client, req, &out); err != nil || status != http.StatusOK || out.AccessToken == "" {
		return "", orBroken(err)
	}
	s.token, s.exp = out.AccessToken, time.Now().Add(time.Duration(out.ExpiresIn)*time.Second-time.Minute)
	return s.token, nil
}

func orBroken(err error) error {
	if err != nil {
		return err
	}
	return ErrResolverBroken
}

// TokenFunc returns a bearer token (a user's Spotify access token).
type TokenFunc func(context.Context) (string, error)

// get sends GET u with tok, or with the app token when tok is nil.
func (s *Spotify) get(ctx context.Context, u string, out any, tok TokenFunc) error {
	app := tok == nil
	if app {
		tok = s.bearer
	}
	bearer, err := tok(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return ErrResolverBroken
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	status, err := doJSON(s.client, req, out)
	switch {
	case err != nil:
		return err
	case status == http.StatusNotFound || status == http.StatusForbidden:
		return ErrPlaylistUnavailable // editorial and algorithmic playlists are blocked for new apps
	case status == http.StatusUnauthorized && app:
		s.mu.Lock()
		s.token = ""
		s.mu.Unlock()
		return ErrResolverBroken
	case status != http.StatusOK:
		return ErrResolverBroken
	}
	return nil
}

const spFields = "items(track(name,artists(name),duration_ms,external_ids(isrc),is_local,type)),next"

// Playlist returns the name and up to limit+1 tracks; local files and episodes are skipped.
func (s *Spotify) Playlist(ctx context.Context, id string, limit int, tok TokenFunc) (Playlist, error) {
	var head struct {
		Name string `json:"name"`
	}
	if err := s.get(ctx, s.api+"/v1/playlists/"+id+"?fields=name", &head, tok); err != nil {
		return Playlist{}, err
	}
	p := Playlist{Name: head.Name}
	next := s.api + "/v1/playlists/" + id + "/tracks?" + url.Values{"fields": {spFields}, "limit": {"100"}}.Encode()
	for next != "" && len(p.Entries) <= limit {
		var page struct {
			Items []struct {
				Track *struct {
					Name    string `json:"name"`
					Artists []struct {
						Name string `json:"name"`
					} `json:"artists"`
					DurationMS  int `json:"duration_ms"`
					ExternalIDs struct {
						ISRC string `json:"isrc"`
					} `json:"external_ids"`
					IsLocal bool   `json:"is_local"`
					Type    string `json:"type"`
				} `json:"track"`
			} `json:"items"`
			Next string `json:"next"`
		}
		if err := s.get(ctx, next, &page, tok); err != nil {
			return Playlist{}, err
		}
		for _, it := range page.Items {
			t := it.Track
			if t == nil || t.IsLocal || t.Type != "track" {
				continue
			}
			e := Entry{Title: t.Name, DurationS: max(t.DurationMS, 0) / 1000, ISRC: cleanISRC(t.ExternalIDs.ISRC)}
			if len(t.Artists) > 0 {
				e.Artist = t.Artists[0].Name
			}
			p.Entries = append(p.Entries, e)
		}
		if next = page.Next; !s.sameHost(next) {
			break
		}
	}
	return p, nil
}

// sameHost reports whether a "next" link is non-empty and stays on the API
// host: the bearer token must not be sent anywhere else.
func (s *Spotify) sameHost(next string) bool {
	if next == "" {
		return false
	}
	api, _ := url.Parse(s.api)
	if u, err := url.Parse(next); err != nil || u.Scheme != api.Scheme || u.Host != api.Host {
		slog.Warn("spotify: next link leaves the API host, stopping")
		return false
	}
	return true
}

// Me returns the Spotify user id and display name of an access token.
func (s *Spotify) Me(ctx context.Context, tok TokenFunc) (id, name string, err error) {
	var me struct {
		ID          string `json:"id"`
		DisplayName string `json:"display_name"`
	}
	if err := s.get(ctx, s.api+"/v1/me", &me, tok); err != nil {
		return "", "", err
	}
	if me.ID == "" {
		return "", "", ErrResolverBroken
	}
	return me.ID, me.DisplayName, nil
}

type SpotifyPlaylist struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Owner  string `json:"owner"`
	Tracks int    `json:"tracks"`
	Public bool   `json:"public"`
}

// MyPlaylists lists the user's own, followed and collaborative playlists
// (GET /v1/me/playlists), at most limit; entries without a valid id are skipped.
func (s *Spotify) MyPlaylists(ctx context.Context, tok TokenFunc, limit int) ([]SpotifyPlaylist, error) {
	out := []SpotifyPlaylist{}
	next := s.api + "/v1/me/playlists?limit=50"
	for next != "" && len(out) < limit {
		var page struct {
			Items []*struct {
				ID    string `json:"id"`
				Name  string `json:"name"`
				Owner struct {
					ID          string `json:"id"`
					DisplayName string `json:"display_name"`
				} `json:"owner"`
				Tracks struct {
					Total int `json:"total"`
				} `json:"tracks"`
				Items struct { // newer name of "tracks" in the Web API
					Total int `json:"total"`
				} `json:"items"`
				Public *bool `json:"public"`
			} `json:"items"`
			Next string `json:"next"`
		}
		if err := s.get(ctx, next, &page, tok); err != nil {
			return nil, err
		}
		for _, p := range page.Items {
			if p == nil || !spID.MatchString(p.ID) || len(out) >= limit {
				continue
			}
			owner := p.Owner.DisplayName
			if owner == "" {
				owner = p.Owner.ID
			}
			out = append(out, SpotifyPlaylist{p.ID, p.Name, owner, max(p.Tracks.Total, p.Items.Total, 0), p.Public != nil && *p.Public})
		}
		if next = page.Next; !s.sameHost(next) {
			break
		}
	}
	return out, nil
}

// --- MusicBrainz (ISRC -> YouTube link) ---

type MusicBrainz struct {
	base     string
	client   *http.Client
	Interval time.Duration // minimum gap between requests, shared by every job

	mu   sync.Mutex
	next time.Time
}

func NewMusicBrainz(base string) *MusicBrainz {
	return &MusicBrainz{base: strings.TrimSuffix(base, "/"), client: newAPIClient(), Interval: time.Second}
}

// UserAgent is generic on purpose: no personal contact data.
func mbUserAgent() string {
	return "teubby/" + Version + " ( https://github.com/Orysse/teubby-back )"
}

var mbUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (m *MusicBrainz) get(ctx context.Context, path, inc string, out any) error {
	m.mu.Lock()
	at := time.Now()
	if m.next.After(at) {
		at = m.next
	}
	m.next = at.Add(m.Interval)
	m.mu.Unlock()
	select {
	case <-time.After(time.Until(at)):
	case <-ctx.Done():
		return ErrTimeout
	}
	q := url.Values{"fmt": {"json"}}
	if inc != "" {
		q.Set("inc", inc)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", m.base+path+"?"+q.Encode(), nil)
	if err != nil {
		return ErrResolverBroken
	}
	req.Header.Set("User-Agent", mbUserAgent())
	req.Header.Set("Accept", "application/json")
	if status, err := doJSON(m.client, req, out); err != nil || status != http.StatusOK {
		return orBroken(err) // 404: unknown ISRC
	}
	return nil
}

// YouTube returns a YouTube video linked to a recording with this ISRC,
// checking at most 3 recordings.
func (m *MusicBrainz) YouTube(ctx context.Context, isrc string) (Ref, bool) {
	if isrc = cleanISRC(isrc); isrc == "" {
		return Ref{}, false
	}
	var res struct {
		Recordings []struct {
			ID string `json:"id"`
		} `json:"recordings"`
	}
	if m.get(ctx, "/ws/2/isrc/"+isrc, "", &res) != nil {
		return Ref{}, false
	}
	for i, r := range res.Recordings {
		if i == 3 {
			break
		}
		if !mbUUID.MatchString(r.ID) {
			continue
		}
		var rec struct {
			Relations []struct {
				URL struct {
					Resource string `json:"resource"`
				} `json:"url"`
			} `json:"relations"`
		}
		if m.get(ctx, "/ws/2/recording/"+r.ID, "url-rels", &rec) != nil {
			continue
		}
		for _, rel := range rec.Relations {
			if ref, err := Parse(rel.URL.Resource); err == nil && ref.Source == "yt" {
				return ref, true
			}
		}
	}
	return Ref{}, false
}
