package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"teubby/internal/config"
	"teubby/internal/store"
	"teubby/internal/store/storetest"
)

var b64 = base64.RawURLEncoding

// fakeIdP is a minimal OIDC provider signing RS256 id_tokens with a generated key.
type fakeIdP struct {
	srv       *httptest.Server
	key       *rsa.PrivateKey
	mu        sync.Mutex
	challenge string
	claims    map[string]any // overrides applied to the default claims
}

func newIdP(t *testing.T) *fakeIdP {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeIdP{key: key}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"issuer": p.srv.URL, "authorization_endpoint": p.srv.URL + "/authorize", "token_endpoint": p.srv.URL + "/token",
			"jwks_uri": p.srv.URL + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "k1",
			"n": b64.EncodeToString(key.N.Bytes()), "e": b64.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		p.mu.Lock()
		ok := b64.EncodeToString(sum[:]) == p.challenge
		p.mu.Unlock()
		if !ok || r.PostForm.Get("code") != "the-code" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "token_type": "Bearer", "expires_in": 3600, "id_token": p.sign(t)})
	})
	p.srv = httptest.NewServer(mux)
	t.Cleanup(p.srv.Close)
	return p
}

func (p *fakeIdP) sign(t *testing.T) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	claims := map[string]any{
		"iss": p.srv.URL, "aud": "teubby", "sub": "alice-sub", "name": "Alice",
		"email": "alice@example.com", "email_verified": true,
		"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
	}
	for k, v := range p.claims {
		claims[k] = v
	}
	h, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": "k1"})
	c, _ := json.Marshal(claims)
	input := b64.EncodeToString(h) + "." + b64.EncodeToString(c)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, p.key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return input + "." + b64.EncodeToString(sig)
}

type env struct {
	st    *store.Store
	sess  *Sessions
	now   time.Time
	mux   *http.ServeMux
	idp   *fakeIdP
	limit *Limiter
}

func newEnv(t *testing.T) *env {
	st, err := store.Connect(context.Background(), storetest.PostgresURL(t), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := &env{st: st, now: time.Now()}
	e.idp = newIdP(t)
	cfg := config.Config{PublicOrigin: "https://teubby.example", OIDCIssuer: e.idp.srv.URL, OIDCClientID: "teubby", OIDCClientSecret: "s",
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}}
	e.sess = &Sessions{Store: st, Cfg: cfg, Now: func() time.Time { return e.now }}
	o, err := NewOIDC(context.Background(), e.sess)
	if err != nil {
		t.Fatal(err)
	}
	e.limit = NewLimiter()
	e.limit.Now = func() time.Time { return e.now }
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	e.mux = http.NewServeMux()
	e.mux.HandleFunc("GET /auth/login", o.Login)
	e.mux.HandleFunc("GET /auth/callback", o.Callback)
	e.mux.HandleFunc("POST /auth/logout", e.sess.Logout)
	e.mux.Handle("GET /user", e.sess.RequireUser(ok))
	e.mux.Handle("GET /player", e.sess.RequirePlayer(ok))
	e.mux.HandleFunc("GET /player/login", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(SetPreLoginCSRF(w))) })
	pl := &PlayerLogin{Sessions: e.sess, Limiter: e.limit, Trusted: cfg.TrustedProxies}
	e.mux.Handle("POST "+PlayerLoginPath, pl)
	e.mux.Handle("POST "+LegacyPlayerLoginPath, pl)
	return e
}

func (e *env) serve(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	return w
}

func cookie(w *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// login runs the OIDC flow; tamper may alter the callback query before it is sent.
func (e *env) login(t *testing.T, tamper func(q url.Values)) *httptest.ResponseRecorder {
	t.Helper()
	w := e.serve(httptest.NewRequest("GET", "/auth/login", nil))
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil || w.Code != http.StatusFound {
		t.Fatalf("login redirect: %d %v", w.Code, err)
	}
	q := loc.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("nonce") == "" || q.Get("state") == "" || !strings.Contains(q.Get("scope"), "email") {
		t.Fatalf("bad auth url %s", loc)
	}
	e.idp.mu.Lock()
	e.idp.challenge = q.Get("code_challenge")
	if _, set := e.idp.claims["nonce"]; !set {
		if e.idp.claims == nil {
			e.idp.claims = map[string]any{}
		}
		e.idp.claims["nonce"] = q.Get("nonce")
	}
	e.idp.mu.Unlock()
	cb := url.Values{"code": {"the-code"}, "state": {q.Get("state")}}
	if tamper != nil {
		tamper(cb)
	}
	r := httptest.NewRequest("GET", "/auth/callback?"+cb.Encode(), nil)
	r.AddCookie(cookie(w, oidcCookie))
	return e.serve(r)
}

func TestLoginFlow(t *testing.T) {
	e := newEnv(t)
	w := e.login(t, nil)
	sc := cookie(w, UserCookie)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/" || sc == nil {
		t.Fatalf("callback: %d %s", w.Code, w.Body)
	}
	if !sc.HttpOnly || !sc.Secure || sc.SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookie flags %+v", sc)
	}
	if c := cookie(w, oidcCookie); c == nil || c.MaxAge >= 0 {
		t.Fatal("oidc cookie not deleted")
	}
	u, err := e.st.User(context.Background(), "alice-sub")
	if err != nil || u.Name != "Alice" || !u.EmailVerified {
		t.Fatalf("user %+v %v", u, err)
	}
	// only the hash of the session id is stored
	if _, err := e.st.SessionByHash(context.Background(), []byte(sc.Value)); err == nil {
		t.Fatal("raw session id stored")
	}
	r := httptest.NewRequest("GET", "/user", nil)
	r.AddCookie(sc)
	if w := e.serve(r); w.Code != 200 {
		t.Fatalf("session refused: %d", w.Code)
	}
}

func TestLoginRejections(t *testing.T) {
	for name, c := range map[string]struct {
		claims map[string]any
		tamper func(url.Values)
	}{
		"state":    {tamper: func(q url.Values) { q.Set("state", "forged") }},
		"nonce":    {claims: map[string]any{"nonce": "forged"}},
		"expired":  {claims: map[string]any{"exp": time.Now().Add(-time.Minute).Unix()}},
		"audience": {claims: map[string]any{"aud": "someone-else"}},
		"code":     {tamper: func(q url.Values) { q.Set("code", "other") }},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.idp.claims = c.claims
			w := e.login(t, c.tamper)
			if w.Code != http.StatusBadRequest || cookie(w, UserCookie) != nil {
				t.Fatalf("accepted: %d", w.Code)
			}
			if strings.Contains(w.Body.String(), "nonce") || strings.Contains(w.Body.String(), "state") {
				t.Fatalf("error leaks cause: %q", w.Body)
			}
		})
	}
	// missing oidc cookie
	e := newEnv(t)
	if w := e.serve(httptest.NewRequest("GET", "/auth/callback?code=the-code&state=x", nil)); w.Code != http.StatusBadRequest {
		t.Fatalf("no cookie: %d", w.Code)
	}
}

func TestIsAdmin(t *testing.T) {
	cfg := config.Config{AdminSubs: map[string]bool{"root": true}, AdminEmails: map[string]bool{"boss@example.com": true}}
	if !IsAdmin(cfg, store.User{Sub: "root"}) {
		t.Error("sub admin refused")
	}
	if !IsAdmin(cfg, store.User{Sub: "x", Email: "Boss@Example.com", EmailVerified: true}) {
		t.Error("verified email admin refused")
	}
	if IsAdmin(cfg, store.User{Sub: "x", Email: "boss@example.com", EmailVerified: false}) {
		t.Error("unverified email accepted as admin")
	}
	// Removed from config: no admin, without logging in again.
	cfg.AdminSubs = map[string]bool{}
	if IsAdmin(cfg, store.User{Sub: "root"}) {
		t.Error("removed admin still admin")
	}
}

func (e *env) userCookie(t *testing.T, sub string) *http.Cookie {
	t.Helper()
	if err := e.st.UpsertUser(context.Background(), store.User{Sub: sub, Name: sub}, 1); err != nil {
		t.Fatal(err)
	}
	c, err := e.sess.NewUser(context.Background(), sub)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSessionAbsoluteExpiry(t *testing.T) {
	e := newEnv(t)
	c := e.userCookie(t, "u")
	get := func() int {
		r := httptest.NewRequest("GET", "/user", nil)
		r.AddCookie(c)
		return e.serve(r).Code
	}
	start := e.now
	for d := 0; d < 30; d++ { // used daily: the sliding expiry keeps it alive...
		e.now = start.Add(time.Duration(d)*24*time.Hour + time.Hour)
		if code := get(); code != 200 {
			t.Fatalf("day %d: %d", d, code)
		}
	}
	e.now = start.Add(30 * 24 * time.Hour) // ...but never past 30 days
	if code := get(); code != http.StatusUnauthorized {
		t.Fatalf("after 30 days: %d", code)
	}
	// idle for more than 7 days
	c = e.userCookie(t, "v")
	e.now = e.now.Add(7*24*time.Hour + time.Second)
	if code := get(); code != http.StatusUnauthorized {
		t.Fatalf("idle 7 days: %d", code)
	}
}

func (e *env) playerToken(t *testing.T) (int64, string) {
	t.Helper()
	id, tok, err := CreatePlayer(context.Background(), e.st, "salle", 1, e.now)
	if err != nil {
		t.Fatal(err)
	}
	return id, tok
}

func (e *env) playerLogin(remote, xff, csrfCookie, csrfForm, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", PlayerLoginPath, strings.NewReader(url.Values{"csrf": {csrfForm}, "token": {token}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.RemoteAddr = remote
	if xff != "" {
		r.Header.Set("X-Forwarded-For", xff)
	}
	if csrfCookie != "" {
		r.AddCookie(&http.Cookie{Name: preLoginCookie, Value: csrfCookie})
	}
	return e.serve(r)
}

func TestPlayerLoginAndKinds(t *testing.T) {
	e := newEnv(t)
	id, tok := e.playerToken(t)
	w := e.playerLogin("10.0.0.1:1", "", "pre", "pre", tok)
	pc := cookie(w, PlayerCookie)
	if w.Code != http.StatusSeeOther || pc == nil || pc.SameSite != http.SameSiteStrictMode {
		t.Fatalf("player login: %d %s", w.Code, w.Body)
	}
	uc := e.userCookie(t, "u")
	for _, c := range []struct {
		path   string
		cookie *http.Cookie
		want   int
	}{
		{"/player", pc, 200},
		{"/user", uc, 200},
		{"/user", pc, 401},
		{"/player", uc, 401},
		// session ids swapped between cookie names: kinds are still not interchangeable
		{"/user", &http.Cookie{Name: UserCookie, Value: pc.Value}, 401},
		{"/player", &http.Cookie{Name: PlayerCookie, Value: uc.Value}, 401},
	} {
		r := httptest.NewRequest("GET", c.path, nil)
		r.AddCookie(c.cookie)
		if w := e.serve(r); w.Code != c.want {
			t.Errorf("%s with %s: %d want %d", c.path, c.cookie.Name, w.Code, c.want)
		}
	}
	// pages redirect instead of 401
	r := httptest.NewRequest("GET", "/player", nil)
	r.Header.Set("Accept", "text/html")
	if w := e.serve(r); w.Code != http.StatusFound || w.Header().Get("Location") != "/player/login" {
		t.Fatalf("redirect: %d %s", w.Code, w.Header().Get("Location"))
	}
	// revoked: existing session and new logins refused
	if err := e.st.RevokePlayer(context.Background(), id, e.now.Unix()); err != nil {
		t.Fatal(err)
	}
	r = httptest.NewRequest("GET", "/player", nil)
	r.AddCookie(pc)
	if w := e.serve(r); w.Code != 401 {
		t.Fatalf("revoked session: %d", w.Code)
	}
	if w := e.playerLogin("10.0.0.2:1", "", "pre", "pre", tok); w.Code != 401 {
		t.Fatalf("revoked login: %d", w.Code)
	}
}

func TestPlayerLoginCSRF(t *testing.T) {
	e := newEnv(t)
	_, tok := e.playerToken(t)
	for name, w := range map[string]*httptest.ResponseRecorder{
		"absent":  e.playerLogin("10.0.0.1:1", "", "", "", tok),
		"wrong":   e.playerLogin("10.0.0.2:1", "", "pre", "other", tok),
		"no form": e.playerLogin("10.0.0.3:1", "", "pre", "", tok),
	} {
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if w := e.serve(httptest.NewRequest("GET", "/player/login", nil)); cookie(w, preLoginCookie) == nil || cookie(w, preLoginCookie).Value != w.Body.String() {
		t.Fatal("pre-login csrf cookie not set")
	}
}

func TestLogoutCSRF(t *testing.T) {
	e := newEnv(t)
	closed := 0
	e.sess.OnLogout = func([]byte) { closed++ }
	c := e.userCookie(t, "u")
	se, _ := e.sess.Check(context.Background(), HashToken(c.Value), KindUser)
	post := func(csrf string) int {
		r := httptest.NewRequest("POST", "/auth/logout", strings.NewReader("csrf="+url.QueryEscape(csrf)))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(c)
		return e.serve(r).Code
	}
	if post("") != http.StatusForbidden || post("forged") != http.StatusForbidden {
		t.Fatal("logout without valid csrf accepted")
	}
	if post(CSRFToken(se)) != http.StatusSeeOther || closed != 1 {
		t.Fatal("logout failed")
	}
	if _, err := e.sess.Check(context.Background(), HashToken(c.Value), KindUser); err == nil {
		t.Fatal("session survived logout")
	}
}

func TestRateLimit(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 5; i++ {
		if w := e.playerLogin("10.0.0.9:1", "", "pre", "pre", "bad"); w.Code != 401 {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	if w := e.playerLogin("10.0.0.9:1", "", "pre", "pre", "bad"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("6th attempt: %d", w.Code)
	}
	// a forged X-Forwarded-For from an untrusted peer does not reset the limit
	if w := e.playerLogin("10.0.0.9:1", "1.2.3.4", "pre", "pre", "bad"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("forged XFF: %d", w.Code)
	}
	e.now = e.now.Add(time.Minute)
	if w := e.playerLogin("10.0.0.9:1", "", "pre", "pre", "bad"); w.Code != 401 {
		t.Fatalf("after window: %d", w.Code)
	}
}

func TestClientIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}
	for _, c := range []struct{ remote, xff, want string }{
		{"203.0.113.5:1234", "1.2.3.4", "203.0.113.5"}, // untrusted peer: XFF ignored
		{"127.0.0.1:1234", "1.1.1.1, 2.2.2.2", "2.2.2.2"},
		{"127.0.0.1:1234", "", "127.0.0.1"},
		{"127.0.0.1:1234", "garbage", "127.0.0.1"},
		{"[::ffff:127.0.0.1]:1", "9.9.9.9", "9.9.9.9"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if got := ClientIP(r, trusted); got != c.want {
			t.Errorf("ClientIP(%s, %q) = %s want %s", c.remote, c.xff, got, c.want)
		}
	}
}

func TestLimiterIPv6Prefix(t *testing.T) {
	l := NewLimiter()
	for i := 0; i < limitHits; i++ {
		l.Allow(fmt.Sprintf("2001:db8:1:2::%x", i+1)) // same /64, different addresses
	}
	if l.Allow("2001:db8:1:2:ffff::9") {
		t.Fatal("same /64 must share its budget")
	}
	if !l.Allow("2001:db8:1:3::1") {
		t.Fatal("other /64 must not be limited")
	}
}

func TestLimiterTableFull(t *testing.T) {
	l := NewLimiter()
	now := time.Unix(1e9, 0)
	l.Now = func() time.Time { return now }
	// one /48 tries each of its 65,536 /64s: the block limit stops it
	for i := range 1 << 16 {
		l.Allow(fmt.Sprintf("2001:db8:7:%x::1", i))
	}
	if l.Allow("2001:db8:7:abcd::2") {
		t.Fatal("the /48 must be limited")
	}
	if !l.Allow("192.0.2.1") {
		t.Fatal("an unrelated IPv4 must not be blocked")
	}
	// a full table evicts the stalest keys instead of refusing new ones
	for i := range limitEntries {
		now = now.Add(time.Millisecond)
		l.Allow(fmt.Sprintf("10.%d.%d.1", i>>8, i&255))
	}
	if len(l.hits) > limitEntries || !l.Allow("198.51.100.1") {
		t.Fatalf("full table: %d entries", len(l.hits))
	}
	for i := range blockMul * limitHits { // an IPv4 /24 is limited too
		if !l.Allow(fmt.Sprintf("203.0.113.%d", i+1)) {
			t.Fatalf("/24 hit %d refused", i)
		}
	}
	if l.Allow("203.0.113.200") {
		t.Fatal("the /24 must be limited")
	}
}

func TestAdminGroupClaim(t *testing.T) {
	e := newEnv(t)
	e.sess.Cfg.AdminGroup = "admins"
	for _, c := range []struct {
		groups []string
		want   bool
	}{{[]string{"users", "admins"}, true}, {[]string{"users"}, false}, {nil, false}} {
		e.idp.claims = map[string]any{"groups": c.groups}
		if w := e.login(t, nil); w.Code != http.StatusFound {
			t.Fatalf("login: %d", w.Code)
		}
		u, err := e.st.User(context.Background(), "alice-sub")
		if err != nil || u.OIDCAdmin != c.want || IsAdmin(e.sess.Cfg, u) != c.want {
			t.Fatalf("groups %v: admin=%v want %v (%v)", c.groups, u.OIDCAdmin, c.want, err)
		}
	}
}
