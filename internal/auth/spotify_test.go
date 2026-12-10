package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"teubby/internal/store"
	"teubby/internal/track"
)

const privPlaylist = "0123456789abcdefghijkl" // readable with a user token only

// fakeSpotify serves accounts.spotify.com and api.spotify.com.
type fakeSpotify struct {
	srv         *httptest.Server
	mu          sync.Mutex
	challenge   string
	valid       map[string]bool // refresh tokens Spotify accepts
	rotate      bool            // answer refreshes with a new refresh token
	n           int             // tokens issued
	codeChecked int             // authorization_code requests
}

func newFakeSpotify(t *testing.T) *fakeSpotify {
	f := &fakeSpotify{valid: map[string]bool{}}
	reply := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.URL.Path == "/api/token" {
			id, secret, _ := r.BasicAuth()
			r.ParseForm()
			fv := r.PostForm.Get
			if r.Method != "POST" || id != "cid" || secret != "csec" {
				reply(w, 401, map[string]string{"error": "invalid_client"})
				return
			}
			f.n++
			at := "user-at-" + string(rune('0'+f.n))
			switch fv("grant_type") {
			case "client_credentials":
				reply(w, 200, map[string]any{"access_token": "app-tok", "token_type": "Bearer", "expires_in": 3600})
			case "authorization_code":
				f.codeChecked++
				sum := sha256.Sum256([]byte(fv("code_verifier")))
				if fv("code") != "good-code" || b64.EncodeToString(sum[:]) != f.challenge ||
					fv("redirect_uri") != "https://teubby.example/auth/spotify/callback" {
					reply(w, 400, map[string]string{"error": "invalid_grant"})
					return
				}
				f.valid["rt-1"] = true
				reply(w, 200, map[string]any{"access_token": at, "refresh_token": "rt-1", "token_type": "Bearer", "expires_in": 3600})
			case "refresh_token":
				rt := fv("refresh_token")
				if !f.valid[rt] {
					reply(w, 400, map[string]string{"error": "invalid_grant", "error_description": "Refresh token revoked"})
					return
				}
				res := map[string]any{"access_token": at, "token_type": "Bearer", "expires_in": 3600}
				if f.rotate {
					delete(f.valid, rt)
					f.valid["rt-2"] = true
					res["refresh_token"] = "rt-2"
				}
				reply(w, 200, res)
			}
			return
		}
		user := strings.HasPrefix(r.Header.Get("Authorization"), "Bearer user-at-")
		if !user && r.Header.Get("Authorization") != "Bearer app-tok" {
			w.WriteHeader(401)
			return
		}
		pl := func(id, name, owner string, total int, public any) map[string]any {
			return map[string]any{"id": id, "name": name, "owner": map[string]any{"id": "oid", "display_name": owner},
				"tracks": map[string]any{"total": total}, "public": public}
		}
		switch {
		case r.URL.Path == "/v1/me" && user:
			reply(w, 200, map[string]any{"id": "spuser", "display_name": "Sp User"})
		case r.URL.Path == "/v1/me/playlists" && user && r.URL.Query().Get("offset") == "":
			reply(w, 200, map[string]any{"items": []any{pl(privPlaylist, "Mine", "Me", 12, false),
				pl("bad/id", "Bad", "x", 1, true), nil, pl("abcdefghijklmnopqrstuv", "Collab", "", 3, nil)},
				"next": f.srv.URL + "/v1/me/playlists?offset=50"})
		case r.URL.Path == "/v1/me/playlists" && user:
			reply(w, 200, map[string]any{"items": []any{pl("ABCDEFGHIJKLMNOPQRSTUV", "Public", "Bob", 40, true)},
				"next": "https://evil.example/v1/me/playlists?offset=100"})
		case r.URL.Path == "/v1/playlists/"+privPlaylist && user:
			reply(w, 200, map[string]any{"name": "Private"})
		case r.URL.Path == "/v1/playlists/"+privPlaylist+"/tracks" && user:
			reply(w, 200, map[string]any{"items": []any{map[string]any{"track": map[string]any{"name": "Secret song", "type": "track",
				"duration_ms": 200000, "artists": []any{map[string]any{"name": "A"}}}}}})
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

type spEnv struct {
	*env
	sp      *fakeSpotify
	sc      *SpotifyConnect
	mu      sync.Mutex
	changes []string
}

func newSpEnv(t *testing.T) *spEnv {
	e := &spEnv{env: newEnv(t), sp: newFakeSpotify(t)}
	e.sess.Cfg.SpotifyClientID, e.sess.Cfg.SpotifyClientSecret, e.sess.Cfg.TokenKey = "cid", "csec", "key-secret"
	e.sc = NewSpotifyConnect(e.sess, track.NewSpotify("cid", "csec", e.sp.srv.URL, e.sp.srv.URL), e.sp.srv.URL+"/")
	e.sc.OnChange = func(sub string, lost bool) {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.changes = append(e.changes, sub+map[bool]string{true: ":lost", false: ""}[lost])
	}
	e.mux.HandleFunc("GET /auth/spotify/login", e.sc.Login)
	e.mux.HandleFunc("GET /auth/spotify/callback", e.sc.Callback)
	return e
}

func get(path string, cs ...*http.Cookie) *http.Request {
	r := httptest.NewRequest("GET", path, nil)
	for _, c := range cs {
		r.AddCookie(c)
	}
	return r
}

// start runs /auth/spotify/login and returns the authorize URL and the cookie.
func (e *spEnv) start(t *testing.T, session *http.Cookie) (*url.URL, *http.Cookie) {
	t.Helper()
	w := e.serve(get("/auth/spotify/login", session))
	loc, err := url.Parse(w.Header().Get("Location"))
	c := cookie(w, spCookie)
	if w.Code != http.StatusFound || err != nil || c == nil {
		t.Fatalf("login: %d %v", w.Code, err)
	}
	e.sp.mu.Lock()
	e.sp.challenge = loc.Query().Get("code_challenge")
	e.sp.mu.Unlock()
	return loc, c
}

// finish calls the callback and checks the cookie is deleted; it returns the redirect target.
func (e *spEnv) finish(t *testing.T, q url.Values, cs ...*http.Cookie) string {
	t.Helper()
	w := e.serve(get("/auth/spotify/callback?"+q.Encode(), cs...))
	if c := cookie(w, spCookie); c == nil || c.MaxAge >= 0 || c.Path != "/auth/spotify" {
		t.Fatalf("cookie not deleted: %+v", c)
	}
	return w.Header().Get("Location")
}

func (e *spEnv) connect(t *testing.T, session *http.Cookie) {
	t.Helper()
	loc, c := e.start(t, session)
	if got := e.finish(t, url.Values{"code": {"good-code"}, "state": {loc.Query().Get("state")}}, session, c); got != "/?spotify=connected" {
		t.Fatalf("callback -> %s", got)
	}
}

func TestSpotifyLogin(t *testing.T) {
	e := newSpEnv(t)
	if w := e.serve(get("/auth/spotify/login")); w.Code != http.StatusFound || w.Header().Get("Location") != "/auth/login" || cookie(w, spCookie) != nil {
		t.Fatalf("no session: %d %s", w.Code, w.Header().Get("Location"))
	}
	loc, c := e.start(t, e.userCookie(t, "alice"))
	q := loc.Query()
	if loc.Scheme+"://"+loc.Host+loc.Path != e.sp.srv.URL+"/authorize" || q.Get("client_id") != "cid" || q.Get("response_type") != "code" ||
		q.Get("redirect_uri") != "https://teubby.example/auth/spotify/callback" || q.Get("scope") != "playlist-read-private playlist-read-collaborative" ||
		len(q.Get("state")) < 32 || len(q.Get("code_challenge")) < 43 || q.Get("code_challenge_method") != "S256" {
		t.Fatalf("authorize url %s", loc)
	}
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/auth/spotify" || c.MaxAge != 600 {
		t.Fatalf("cookie flags %+v", c)
	}
	if strings.Contains(c.Value, q.Get("state")) {
		t.Fatal("cookie holds the state in clear")
	}
}

func TestSpotifyCallbackHappy(t *testing.T) {
	e := newSpEnv(t)
	e.connect(t, e.userCookie(t, "alice"))
	l, err := e.st.SpotifyLink(context.Background(), "alice")
	if err != nil || l.SpotifyID != "spuser" || l.DisplayName != "Sp User" {
		t.Fatalf("%+v %v", l, err)
	}
	if bytes.Contains(l.RefreshEnc, []byte("rt-1")) {
		t.Fatal("refresh token stored in clear")
	}
	if rt, err := open(e.sc.aead, l.RefreshEnc, []byte("alice")); err != nil || string(rt) != "rt-1" {
		t.Fatalf("decrypt: %q %v", rt, err)
	}
	if _, err := open(e.sc.aead, l.RefreshEnc, []byte("bob")); err == nil {
		t.Fatal("blob opens under another user's AAD")
	}
	if ok, name, err := e.sc.Status(context.Background(), "alice"); !ok || name != "Sp User" || err != nil {
		t.Fatalf("status %v %q %v", ok, name, err)
	}
	if tok, err := e.sc.AccessToken(context.Background(), "alice"); err != nil || tok != "user-at-1" {
		t.Fatalf("cached token %q %v", tok, err)
	}
	if len(e.changes) != 1 || e.changes[0] != "alice" {
		t.Fatalf("changes %v", e.changes)
	}
}

func TestSpotifyCallbackRejections(t *testing.T) {
	e := newSpEnv(t)
	alice := e.userCookie(t, "alice")
	for name, run := range map[string]func() string{
		"state mismatch": func() string {
			_, c := e.start(t, alice)
			return e.finish(t, url.Values{"code": {"good-code"}, "state": {"forged"}}, alice, c)
		},
		"another session": func() string {
			loc, c := e.start(t, alice)
			other := e.userCookie(t, "alice") // same user, new session
			return e.finish(t, url.Values{"code": {"good-code"}, "state": {loc.Query().Get("state")}}, other, c)
		},
		"another user": func() string {
			loc, c := e.start(t, alice)
			return e.finish(t, url.Values{"code": {"good-code"}, "state": {loc.Query().Get("state")}}, e.userCookie(t, "bob"), c)
		},
		"tampered cookie": func() string {
			loc, c := e.start(t, alice)
			b, _ := b64.DecodeString(c.Value)
			b[len(b)/2] ^= 1 // still valid base64: the AEAD must catch it
			c.Value = b64.EncodeToString(b)
			return e.finish(t, url.Values{"code": {"good-code"}, "state": {loc.Query().Get("state")}}, alice, c)
		},
		"no cookie": func() string {
			loc, _ := e.start(t, alice)
			return e.finish(t, url.Values{"code": {"good-code"}, "state": {loc.Query().Get("state")}}, alice)
		},
		"access denied": func() string {
			loc, c := e.start(t, alice)
			return e.finish(t, url.Values{"error": {"access_denied"}, "state": {loc.Query().Get("state")}}, alice, c)
		},
		"bad code": func() string {
			loc, c := e.start(t, alice)
			return e.finish(t, url.Values{"code": {"other"}, "state": {loc.Query().Get("state")}}, alice, c)
		},
	} {
		e.sp.mu.Lock()
		e.sp.codeChecked = 0
		e.sp.mu.Unlock()
		if got := run(); got != "/?spotify=error" {
			t.Errorf("%s: -> %s", name, got)
		}
		if name != "bad code" && e.sp.codeChecked != 0 {
			t.Errorf("%s: code exchanged anyway", name)
		}
		if _, err := e.st.SpotifyLink(context.Background(), "alice"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: link stored", name)
		}
	}
	// No session: back to login, cookie still deleted.
	w := e.serve(get("/auth/spotify/callback?state=x&code=good-code"))
	if c := cookie(w, spCookie); w.Header().Get("Location") != "/auth/login" || c == nil || c.MaxAge >= 0 {
		t.Fatalf("no session: %s %+v", w.Header().Get("Location"), c)
	}
	// Expired flow (cookie older than 10 min).
	loc, c := e.start(t, alice)
	e.now = e.now.Add(11 * 60e9)
	if got := e.finish(t, url.Values{"code": {"good-code"}, "state": {loc.Query().Get("state")}}, alice, c); got != "/?spotify=error" {
		t.Fatalf("expired: %s", got)
	}
}

func (e *spEnv) dropCache(sub string) {
	e.sc.mu.Lock()
	delete(e.sc.tokens, sub)
	e.sc.mu.Unlock()
}

func TestSpotifyRefresh(t *testing.T) {
	e := newSpEnv(t)
	ctx := context.Background()
	e.connect(t, e.userCookie(t, "alice"))
	e.sp.mu.Lock()
	e.sp.rotate = true
	e.sp.mu.Unlock()
	e.dropCache("alice")
	if tok, err := e.sc.AccessToken(ctx, "alice"); err != nil || tok != "user-at-2" {
		t.Fatalf("refresh: %q %v", tok, err)
	}
	l, _ := e.st.SpotifyLink(ctx, "alice")
	if rt, err := open(e.sc.aead, l.RefreshEnc, []byte("alice")); err != nil || string(rt) != "rt-2" {
		t.Fatalf("rotated token not stored: %q %v", rt, err)
	}
	e.dropCache("alice")
	if tok, err := e.sc.AccessToken(ctx, "alice"); err != nil || tok != "user-at-3" {
		t.Fatalf("refresh with the rotated token: %q %v", tok, err)
	}

	// Spotify revokes the grant: invalid_grant deletes the link and tells the user.
	e.sp.mu.Lock()
	e.sp.valid = map[string]bool{}
	e.sp.mu.Unlock()
	e.dropCache("alice")
	if _, err := e.sc.AccessToken(ctx, "alice"); !errors.Is(err, ErrSpotifyNotConnected) {
		t.Fatalf("invalid_grant: %v", err)
	}
	if _, err := e.st.SpotifyLink(ctx, "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("link kept after invalid_grant")
	}
	if last := e.changes[len(e.changes)-1]; last != "alice:lost" {
		t.Fatalf("changes %v", e.changes)
	}
	if _, err := e.sc.AccessToken(ctx, "nobody"); !errors.Is(err, ErrSpotifyNotConnected) {
		t.Fatalf("no link: %v", err)
	}
}

func TestSpotifyPlaylistsAndImport(t *testing.T) {
	e := newSpEnv(t)
	ctx := context.Background()
	if _, err := e.sc.Playlists(ctx, "alice"); !errors.Is(err, ErrSpotifyNotConnected) {
		t.Fatalf("not connected: %v", err)
	}
	e.connect(t, e.userCookie(t, "alice"))
	ps, err := e.sc.Playlists(ctx, "alice")
	want := []track.SpotifyPlaylist{{ID: privPlaylist, Name: "Mine", Owner: "Me", Tracks: 12},
		{ID: "abcdefghijklmnopqrstuv", Name: "Collab", Owner: "oid", Tracks: 3},
		{ID: "ABCDEFGHIJKLMNOPQRSTUV", Name: "Public", Owner: "Bob", Tracks: 40, Public: true}}
	if err != nil || len(ps) != len(want) {
		t.Fatalf("%+v %v", ps, err)
	}
	for i := range want {
		if ps[i] != want[i] {
			t.Errorf("%d: %+v, want %+v", i, ps[i], want[i])
		}
	}
	if ps, err := e.sc.API.MyPlaylists(ctx, e.sc.TokenFor("alice"), 2); err != nil || len(ps) != 2 {
		t.Fatalf("cap: %+v %v", ps, err)
	}

	im := &track.Importer{SP: e.sc.API}
	ref := track.PlaylistRef{Source: "sp", ID: privPlaylist}
	if _, err := im.Fetch(ctx, ref, 10, nil); !errors.Is(err, track.ErrPlaylistUnavailable) {
		t.Fatalf("app token reads a private playlist: %v", err)
	}
	if p, err := im.Fetch(ctx, ref, 10, e.sc.TokenFor("alice")); err != nil || p.Name != "Private" || len(p.Entries) != 1 || p.Entries[0].Title != "Secret song" {
		t.Fatalf("user token: %+v %v", p, err)
	}

	if err := e.sc.Disconnect(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if ok, _, _ := e.sc.Status(ctx, "alice"); ok {
		t.Fatal("still connected")
	}
	if _, err := e.sc.AccessToken(ctx, "alice"); !errors.Is(err, ErrSpotifyNotConnected) {
		t.Fatalf("cached token survived disconnect: %v", err)
	}
}

func TestSpotifyConnectDisabled(t *testing.T) {
	e := newEnv(t)
	api := track.NewSpotify("cid", "csec", "http://x", "http://x")
	e.sess.Cfg.SpotifyClientID, e.sess.Cfg.SpotifyClientSecret = "cid", "csec"
	if NewSpotifyConnect(e.sess, api, "http://x") != nil {
		t.Fatal("enabled without a token key")
	}
	e.sess.Cfg.TokenKey = "k"
	if NewSpotifyConnect(e.sess, nil, "http://x") != nil {
		t.Fatal("enabled without the Spotify app")
	}
}

func TestTokenCrypto(t *testing.T) {
	a := newAEAD("secret")
	b1, b2 := seal(a, []byte("refresh"), []byte("alice")), seal(a, []byte("refresh"), []byte("alice"))
	if bytes.Equal(b1, b2) {
		t.Fatal("nonce reused")
	}
	if p, err := open(a, b1, []byte("alice")); err != nil || string(p) != "refresh" {
		t.Fatalf("round trip: %q %v", p, err)
	}
	if _, err := open(a, b1, []byte("bob")); err == nil {
		t.Fatal("wrong AAD accepted")
	}
	if _, err := open(newAEAD("other"), b1, []byte("alice")); err == nil {
		t.Fatal("wrong key accepted")
	}
	if _, err := open(a, b1[:5], []byte("alice")); err == nil {
		t.Fatal("short blob accepted")
	}
}

// cancelAfter cancels the caller's context once the token endpoint has answered.
type cancelAfter struct{ cancel func() }

func (c cancelAfter) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := http.DefaultTransport.RoundTrip(r)
	if err == nil {
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		res.Body = io.NopCloser(bytes.NewReader(b))
	}
	c.cancel()
	return res, err
}

func TestSpotifyRotationSurvivesCancel(t *testing.T) {
	e := newSpEnv(t)
	e.connect(t, e.userCookie(t, "alice"))
	e.sp.mu.Lock()
	e.sp.rotate = true
	e.sp.mu.Unlock()
	e.dropCache("alice")
	ctx, cancel := context.WithCancel(context.Background())
	e.sc.client.Transport = cancelAfter{cancel}
	if tok, err := e.sc.AccessToken(ctx, "alice"); err != nil || tok == "" {
		t.Fatalf("refresh: %q %v", tok, err)
	}
	l, _ := e.st.SpotifyLink(context.Background(), "alice")
	if rt, err := open(e.sc.aead, l.RefreshEnc, []byte("alice")); err != nil || string(rt) != "rt-2" {
		t.Fatalf("rotated token lost when the request was canceled: %q %v", rt, err)
	}
}
