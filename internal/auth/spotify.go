package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"teubby/internal/store"
	"teubby/internal/track"
)

const (
	spCookie    = "teubby_sp"
	spCookieTTL = 10 * time.Minute
	spTimeout   = 15 * time.Second
	// spCookieAAD separates cookie blobs from stored tokens (AAD = user sub; OIDC subs hold no NUL).
	spCookieAAD = "\x00teubby_sp cookie"
	// SpotifyMaxPlaylists caps the spotify.playlists listing.
	SpotifyMaxPlaylists = 200
)

// ErrSpotifyNotConnected: the user has no (more) Spotify link.
var ErrSpotifyNotConnected = errors.New("spotify not connected")

// newAEAD derives the AES-256-GCM key as SHA-256(secret).
func newAEAD(secret string) cipher.AEAD {
	k := sha256.Sum256([]byte(secret))
	b, _ := aes.NewCipher(k[:]) // 32-byte key: cannot fail
	g, _ := cipher.NewGCM(b)
	return g
}

// seal returns nonce || ciphertext, with a fresh random nonce per call.
func seal(a cipher.AEAD, plain, aad []byte) []byte {
	nonce := make([]byte, a.NonceSize())
	rand.Read(nonce)
	return a.Seal(nonce, nonce, plain, aad)
}

func open(a cipher.AEAD, blob, aad []byte) ([]byte, error) {
	if len(blob) < a.NonceSize()+a.Overhead() {
		return nil, errors.New("ciphertext too short")
	}
	return a.Open(nil, blob[:a.NonceSize()], blob[a.NonceSize():], aad)
}

// SpotifyConnect links a user to their Spotify account (authorization code
// flow with PKCE S256) to read their private and collaborative playlists.
// Refresh tokens are stored encrypted; access tokens live in memory only.
// Tokens and codes are never logged.
type SpotifyConnect struct {
	Sessions *Sessions
	API      *track.Spotify
	OnChange func(sub string, lost bool) // link created or deleted; lost: Spotify refused the refresh token

	oauth  oauth2.Config
	aead   cipher.AEAD
	client *http.Client

	// shortcut: one lock for every user's refresh (no concurrent refresh can
	// race a rotation); make it per-user if many users import at once.
	mu     sync.Mutex
	tokens map[string]userToken
}

type userToken struct {
	access string
	exp    time.Time
}

// NewSpotifyConnect returns nil (disabled) without the Spotify app (api nil)
// or without a token key.
func NewSpotifyConnect(s *Sessions, api *track.Spotify, accountsBase string) *SpotifyConnect {
	cfg := s.Cfg
	if api == nil || cfg.SpotifyClientID == "" || cfg.SpotifyClientSecret == "" || cfg.TokenKey == "" {
		return nil
	}
	accountsBase = strings.TrimSuffix(accountsBase, "/")
	return &SpotifyConnect{Sessions: s, API: api, aead: newAEAD(cfg.TokenKey), tokens: map[string]userToken{},
		oauth: oauth2.Config{ClientID: cfg.SpotifyClientID, ClientSecret: cfg.SpotifyClientSecret,
			Endpoint: oauth2.Endpoint{AuthURL: accountsBase + "/authorize", TokenURL: accountsBase + "/api/token",
				AuthStyle: oauth2.AuthStyleInHeader},
			RedirectURL: cfg.PublicOrigin + "/auth/spotify/callback",
			Scopes:      []string{"playlist-read-private", "playlist-read-collaborative"}},
		client: &http.Client{Timeout: spTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

// spState is the content of the encrypted teubby_sp cookie.
type spState struct {
	State    string `json:"s"`
	Verifier string `json:"v"`
	Bind     string `json:"b"` // binding to the user session that started the flow
	Exp      int64  `json:"e"`
}

func sessionBinding(idHash []byte) string {
	h := sha256.Sum256(idHash)
	return base64.RawURLEncoding.EncodeToString(h[:])
}

func clearSPCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: spCookie, Value: "", Path: "/auth/spotify", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
}

// userSession returns the user session, or answers (login redirect or 503) and returns false.
func (sc *SpotifyConnect) userSession(w http.ResponseWriter, r *http.Request) (store.Session, bool) {
	se, err := sc.Sessions.FromRequest(r, KindUser)
	if errors.Is(err, ErrNoSession) {
		http.Redirect(w, r, "/auth/login", http.StatusFound)
		return se, false
	} else if err != nil {
		slog.Error("spotify connect: session check", "err", err)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return se, false
	}
	return se, true
}

// Login handles GET /auth/spotify/login.
func (sc *SpotifyConnect) Login(w http.ResponseWriter, r *http.Request) {
	se, ok := sc.userSession(w, r)
	if !ok {
		return
	}
	st := spState{State: randomToken(), Verifier: oauth2.GenerateVerifier(), Bind: sessionBinding(se.IDHash),
		Exp: sc.Sessions.Now().Add(spCookieTTL).Unix()}
	b, _ := json.Marshal(st)
	http.SetCookie(w, &http.Cookie{Name: spCookie, Value: base64.RawURLEncoding.EncodeToString(seal(sc.aead, b, []byte(spCookieAAD))),
		Path: "/auth/spotify", MaxAge: int(spCookieTTL / time.Second), HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, sc.oauth.AuthCodeURL(st.State, oauth2.S256ChallengeOption(st.Verifier)), http.StatusFound)
}

// Callback handles GET /auth/spotify/callback. Any failure redirects to
// /?spotify=error; the cause is only logged.
func (sc *SpotifyConnect) Callback(w http.ResponseWriter, r *http.Request) {
	clearSPCookie(w)
	se, ok := sc.userSession(w, r)
	if !ok {
		return
	}
	if err := sc.callback(r, se); err != nil {
		slog.Warn("spotify connect failed", "sub", se.UserSub, "err", err)
		http.Redirect(w, r, "/?spotify=error", http.StatusFound)
		return
	}
	slog.Info("spotify connected", "sub", se.UserSub)
	http.Redirect(w, r, "/?spotify=connected", http.StatusFound)
}

func (sc *SpotifyConnect) callback(r *http.Request, se store.Session) error {
	c, err := r.Cookie(spCookie)
	if err != nil {
		return errors.New("missing cookie")
	}
	var st spState
	blob, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return errors.New("malformed cookie")
	}
	plain, err := open(sc.aead, blob, []byte(spCookieAAD))
	if err != nil || json.Unmarshal(plain, &st) != nil {
		return errors.New("forged or corrupt cookie")
	}
	if sc.Sessions.Now().Unix() >= st.Exp {
		return errors.New("expired cookie")
	}
	if !eq(st.Bind, sessionBinding(se.IDHash)) {
		return errors.New("flow started by another session")
	}
	q := r.URL.Query()
	if !eq(q.Get("state"), st.State) {
		return errors.New("state mismatch")
	}
	if e := q.Get("error"); e != "" {
		return errors.New("provider error: " + truncate(e, 64))
	}
	code := q.Get("code")
	if code == "" {
		return errors.New("missing code")
	}
	ctx, cancel := context.WithTimeout(context.WithValue(r.Context(), oauth2.HTTPClient, sc.client), spTimeout)
	defer cancel()
	tok, err := sc.oauth.Exchange(ctx, code, oauth2.VerifierOption(st.Verifier))
	if err != nil {
		return errors.New("code exchange: " + oauthCause(err))
	}
	if tok.AccessToken == "" || tok.RefreshToken == "" {
		return errors.New("code exchange: no access or refresh token")
	}
	id, name, err := sc.API.Me(ctx, staticToken(tok.AccessToken))
	if err != nil {
		return errors.New("fetch /v1/me: " + err.Error())
	}
	sub := se.UserSub
	link := store.SpotifyLink{RefreshEnc: seal(sc.aead, []byte(tok.RefreshToken), []byte(sub)), SpotifyID: id, DisplayName: name}
	if err := sc.Sessions.Store.UpsertSpotifyLink(r.Context(), sub, link, sc.Sessions.Now().Unix()); err != nil {
		return err
	}
	sc.mu.Lock()
	sc.tokens[sub] = userToken{tok.AccessToken, tok.Expiry.Add(-time.Minute)}
	sc.mu.Unlock()
	sc.changed(sub, false)
	return nil
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// oauthCause describes a token endpoint error without its body.
func oauthCause(err error) string {
	var re *oauth2.RetrieveError
	if errors.As(err, &re) {
		if re.ErrorCode != "" {
			return truncate(re.ErrorCode, 64)
		}
		if re.Response != nil {
			return "status " + strconv.Itoa(re.Response.StatusCode)
		}
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		return "request failed: " + ue.Err.Error()
	}
	return "request failed"
}

func staticToken(tok string) track.TokenFunc {
	return func(context.Context) (string, error) { return tok, nil }
}

func (sc *SpotifyConnect) changed(sub string, lost bool) {
	if sc.OnChange != nil {
		sc.OnChange(sub, lost)
	}
}

// TokenFor returns a TokenFunc giving sub's access token.
func (sc *SpotifyConnect) TokenFor(sub string) track.TokenFunc {
	return func(ctx context.Context) (string, error) { return sc.AccessToken(ctx, sub) }
}

// AccessToken returns sub's cached access token, or refreshes it. A rotated
// refresh token is re-encrypted and stored. When Spotify refuses the refresh
// token (invalid_grant), the link is deleted and the user notified.
func (sc *SpotifyConnect) AccessToken(ctx context.Context, sub string) (string, error) {
	tok, lost, err := sc.accessToken(ctx, sub)
	if lost {
		sc.changed(sub, true)
	}
	return tok, err
}

func (sc *SpotifyConnect) accessToken(ctx context.Context, sub string) (tok string, lost bool, err error) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if t, ok := sc.tokens[sub]; ok && sc.Sessions.Now().Before(t.exp) {
		return t.access, false, nil
	}
	st := sc.Sessions.Store
	link, err := st.SpotifyLink(ctx, sub)
	if errors.Is(err, store.ErrNotFound) {
		return "", false, ErrSpotifyNotConnected
	} else if err != nil {
		return "", false, err
	}
	drop := func(why string) (string, bool, error) {
		slog.Warn("spotify link dropped", "sub", sub, "why", why)
		delete(sc.tokens, sub)
		if err := st.DeleteSpotifyLink(context.WithoutCancel(ctx), sub, link.RefreshEnc); err != nil {
			slog.Error("spotify link delete", "sub", sub, "err", err)
		}
		return "", true, ErrSpotifyNotConnected
	}
	rt, err := open(sc.aead, link.RefreshEnc, []byte(sub))
	if err != nil {
		return drop("refresh token does not decrypt (TEUBBY_TOKEN_KEY_FILE changed?)")
	}
	rctx, cancel := context.WithTimeout(context.WithValue(ctx, oauth2.HTTPClient, sc.client), spTimeout)
	defer cancel()
	t, err := sc.oauth.TokenSource(rctx, &oauth2.Token{RefreshToken: string(rt)}).Token()
	var re *oauth2.RetrieveError
	if errors.As(err, &re) && re.ErrorCode == "invalid_grant" {
		return drop("invalid_grant")
	} else if err != nil || t.AccessToken == "" {
		if err == nil {
			err = errors.New("no access token")
		}
		slog.Warn("spotify refresh failed", "sub", sub, "err", oauthCause(err))
		if ctx.Err() != nil || rctx.Err() != nil {
			return "", false, track.ErrTimeout
		}
		return "", false, track.ErrResolverBroken
	}
	// oauth2 keeps the old refresh token when Spotify does not send a new one.
	if t.RefreshToken != "" && t.RefreshToken != string(rt) {
		enc := seal(sc.aead, []byte(t.RefreshToken), []byte(sub))
		if err := st.ReplaceSpotifyRefresh(context.WithoutCancel(ctx), sub, link.RefreshEnc, enc, sc.Sessions.Now().Unix()); err != nil {
			slog.Warn("spotify: store rotated refresh token", "sub", sub, "err", err)
		}
	}
	sc.tokens[sub] = userToken{t.AccessToken, t.Expiry.Add(-time.Minute)}
	return t.AccessToken, false, nil
}

// Status reports whether sub has a link, and its Spotify display name (or id).
func (sc *SpotifyConnect) Status(ctx context.Context, sub string) (connected bool, name string, err error) {
	l, err := sc.Sessions.Store.SpotifyLink(ctx, sub)
	if errors.Is(err, store.ErrNotFound) {
		return false, "", nil
	} else if err != nil {
		return false, "", err
	}
	if l.DisplayName != "" {
		return true, l.DisplayName, nil
	}
	return true, l.SpotifyID, nil
}

// Disconnect deletes sub's link and cached token. Spotify has no API to
// revoke the grant: the user removes the app at spotify.com/account/apps.
func (sc *SpotifyConnect) Disconnect(ctx context.Context, sub string) error {
	sc.mu.Lock()
	delete(sc.tokens, sub)
	err := sc.Sessions.Store.DeleteSpotifyLink(ctx, sub, nil)
	sc.mu.Unlock()
	if err != nil {
		return err
	}
	slog.Info("spotify disconnected", "sub", sub)
	sc.changed(sub, false)
	return nil
}

// Playlists lists sub's playlists with their own token.
func (sc *SpotifyConnect) Playlists(ctx context.Context, sub string) ([]track.SpotifyPlaylist, error) {
	return sc.API.MyPlaylists(ctx, sc.TokenFor(sub), SpotifyMaxPlaylists)
}
