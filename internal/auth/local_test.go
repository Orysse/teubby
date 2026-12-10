package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"teubby/internal/config"
	"teubby/internal/store"
)

var prodParams = hashParams

// TestMain makes argon2id cheap; TestArgonProductionParams checks the real values.
func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	hashParams = argonParams{Memory: 64, Time: 1, Threads: 1}
	os.Exit(m.Run())
}

const (
	testOrigin = "https://teubby.example"
	testPre    = "pre-token"
	goodPW     = "correct horse battery"
)

type lenv struct {
	*env
	local  *Local
	ipSeq  atomic.Int64
	logout [][]byte
	mu     sync.Mutex
}

func newLocalEnv(t *testing.T) *lenv {
	e := &lenv{env: newEnv(t)}
	e.local = NewLocal(e.sess, e.sess.Cfg.TrustedProxies)
	for _, l := range []*Limiter{e.local.LoginLimiter, e.local.RegisterLimiter, e.local.InviteLimiter, e.local.FailBudget} {
		l.Now = func() time.Time { return e.now }
	}
	e.sess.OnLogout = func(h []byte) { e.mu.Lock(); e.logout = append(e.logout, h); e.mu.Unlock() }
	e.mux.HandleFunc("POST /auth/local/login", e.local.Login)
	e.mux.HandleFunc("POST /auth/local/invite", e.local.Invite)
	e.mux.HandleFunc("POST /auth/local/register", e.local.Register)
	e.mux.HandleFunc("POST /auth/local/password", e.local.Password)
	return e
}

// req describes one POST; zero values mean "valid".
type req struct {
	ip, origin, csrfHeader, csrfCookie string
	noOrigin, noCSRF                   bool
	cookies                            []*http.Cookie
}

func (e *lenv) nextIP() string {
	return fmt.Sprintf("10.1.%d.%d:1", e.ipSeq.Add(1)/250, e.ipSeq.Load()%250+1)
}

func (e *lenv) post(path string, body any, o req) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	r := httptest.NewRequest("POST", path, strings.NewReader(string(b)))
	r.Header.Set("Content-Type", "application/json")
	if o.ip == "" {
		o.ip = e.nextIP()
	}
	r.RemoteAddr = o.ip
	if !o.noOrigin {
		r.Header.Set("Origin", cmp(o.origin, testOrigin))
	}
	if !o.noCSRF {
		r.Header.Set("X-CSRF-Token", cmp(o.csrfHeader, testPre))
		if o.csrfCookie != "-" {
			r.AddCookie(&http.Cookie{Name: localPreCookie, Value: cmp(o.csrfCookie, testPre)})
		}
	}
	for _, c := range o.cookies {
		r.AddCookie(c)
	}
	return e.serve(r)
}

func cmp(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func errCode(w *httptest.ResponseRecorder) string {
	var m map[string]any
	json.Unmarshal(w.Body.Bytes(), &m)
	s, _ := m["error"].(string)
	return s
}

func (e *lenv) invite(t *testing.T, days int, maxUses *int) (int64, string) {
	t.Helper()
	id, tok, _, err := CreateInvite(context.Background(), e.st, "admin-sub", e.now, days, maxUses, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	return id, tok
}

func reg(code, user, name, pw string) map[string]string {
	return map[string]string{"code": code, "username": user, "display_name": name, "password": pw}
}

func (e *lenv) register(t *testing.T, user string) *http.Cookie {
	t.Helper()
	_, code := e.invite(t, 7, nil)
	w := e.post("/auth/local/register", reg(code, user, "Name "+user, goodPW), req{})
	if w.Code != http.StatusCreated || cookie(w, UserCookie) == nil {
		t.Fatalf("register %s: %d %s", user, w.Code, w.Body)
	}
	return cookie(w, UserCookie)
}

func (e *lenv) login(user, pw string, o req) *httptest.ResponseRecorder {
	return e.post("/auth/local/login", map[string]string{"username": user, "password": pw}, o)
}

func (e *lenv) valid(c *http.Cookie) bool {
	_, err := e.sess.Check(context.Background(), HashToken(c.Value), KindUser)
	return err == nil
}

// --- argon2id ---

func TestArgonProductionParams(t *testing.T) {
	if prodParams != (argonParams{Memory: 64 * 1024, Time: 3, Threads: 1}) {
		t.Fatalf("production params %+v", prodParams)
	}
	if testing.Short() {
		t.Skip("64 MiB hash")
	}
	hashParams = prodParams
	defer func() { hashParams = argonParams{Memory: 64, Time: 1, Threads: 1} }()
	h, err := HashPassword(context.Background(), goodPW)
	if err != nil || !strings.HasPrefix(h, "$argon2id$v=19$m=65536,t=3,p=1$") {
		t.Fatalf("%q %v", h, err)
	}
	_, salt, key, _ := parsePHC(h)
	if len(salt) != 16 || len(key) != 32 {
		t.Fatalf("salt %d key %d", len(salt), len(key))
	}
}

func TestHashVerify(t *testing.T) {
	ctx := context.Background()
	h, err := HashPassword(ctx, goodPW)
	if err != nil {
		t.Fatal(err)
	}
	if h2, _ := HashPassword(ctx, goodPW); h2 == h {
		t.Fatal("salt not random")
	}
	if ok, rehash, err := VerifyPassword(ctx, h, goodPW); !ok || rehash || err != nil {
		t.Fatalf("verify: %v %v %v", ok, rehash, err)
	}
	for _, pw := range []string{"", "correct horse batterY", goodPW + " "} {
		if ok, _, _ := VerifyPassword(ctx, h, pw); ok {
			t.Errorf("%q accepted", pw)
		}
	}
}

func TestParsePHC(t *testing.T) {
	salt, key := "c2FsdHNhbHRzYWx0c2FsdA", "a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2U"
	good := "$argon2id$v=19$m=64,t=1,p=1$" + salt + "$" + key
	if p, s, k, err := parsePHC(good); err != nil || p != (argonParams{64, 1, 1}) || len(s) != 16 || len(k) != 29 {
		t.Fatalf("good: %+v %d %d %v", p, len(s), len(k), err)
	}
	for _, bad := range []string{
		"", "plain", "$argon2i$v=19$m=64,t=1,p=1$" + salt + "$" + key, // wrong variant
		"$argon2id$v=16$m=64,t=1,p=1$" + salt + "$" + key,       // wrong version
		"$argon2id$v=19$m=64,t=1$" + salt + "$" + key,           // missing p
		"$argon2id$v=19$m=64,t=1,p=1,x=2$" + salt + "$" + key,   // trailing junk
		"$argon2id$v=19$m=1048576,t=1,p=1$" + salt + "$" + key,  // 1 GiB: refused
		"$argon2id$v=19$m=64,t=100,p=1$" + salt + "$" + key,     // too many passes
		"$argon2id$v=19$m=64,t=1,p=0$" + salt + "$" + key,       // no lanes
		"$argon2id$v=19$m=64,t=1,p=1$" + salt + "$!!",           // bad base64
		"$argon2id$v=19$m=64,t=1,p=1$" + salt + "$a2V5",         // key too short
		"$argon2id$v=19$m=64,t=1,p=1$" + salt + "$" + key + "$", // extra field
	} {
		if _, _, _, err := parsePHC(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
		if ok, _, err := VerifyPassword(context.Background(), bad, goodPW); ok || err == nil {
			t.Errorf("verify accepted %q", bad)
		}
	}
}

func TestRehashOnOldParams(t *testing.T) {
	ctx := context.Background()
	old := argonParams{Memory: 32, Time: 1, Threads: 1}
	salt := []byte("0123456789abcdef")
	h := formatPHC(old, salt, derive(goodPW, salt, old, keyLen))
	ok, rehash, err := VerifyPassword(ctx, h, goodPW)
	if !ok || !rehash || err != nil {
		t.Fatalf("old params: ok=%v rehash=%v %v", ok, rehash, err)
	}
	if ok, rehash, _ := VerifyPassword(ctx, h, "wrong password!"); ok || rehash {
		t.Fatal("wrong password must not ask for a rehash")
	}

	// end to end: the login upgrades the stored hash to the current parameters
	e := newLocalEnv(t)
	e.register(t, "alice")
	a, _ := e.st.LocalAccountByUsername(ctx, "alice")
	if err := e.st.SetPasswordHash(ctx, a.Sub, h, 1); err != nil {
		t.Fatal(err)
	}
	if w := e.login("alice", goodPW, req{}); w.Code != http.StatusNoContent {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	a, _ = e.st.LocalAccountByUsername(ctx, "alice")
	if p, _, _, _ := parsePHC(a.PasswordHash); p != hashParams {
		t.Fatalf("not rehashed: %s", a.PasswordHash)
	}
	if w := e.login("alice", goodPW, req{}); w.Code != http.StatusNoContent {
		t.Fatalf("login after rehash: %d", w.Code)
	}
}

func TestVerifyIsConstantTime(t *testing.T) {
	calls := 0
	ctEqual = func(a, b []byte) int { calls++; return realCT(a, b) }
	defer func() { ctEqual = realCT }()
	h, _ := HashPassword(context.Background(), goodPW)
	VerifyPassword(context.Background(), h, goodPW)
	VerifyPassword(context.Background(), h, "nope nope nope")
	if calls != 2 {
		t.Fatalf("ConstantTimeCompare used %d times, want 2", calls)
	}
}

var realCT = ctEqual

func TestHashSemaphoreBusy(t *testing.T) {
	e := newLocalEnv(t)
	e.register(t, "alice")
	hashWait = 20 * time.Millisecond
	defer func() { hashWait = 2 * time.Second }()
	hashSem <- struct{}{}
	hashSem <- struct{}{}
	for _, u := range []string{"alice", "nobody"} { // known and unknown users alike
		if w := e.login(u, goodPW, req{}); w.Code != http.StatusServiceUnavailable || errCode(w) != "busy" {
			t.Errorf("%s saturated: %d %s", u, w.Code, w.Body)
		}
	}
	<-hashSem
	<-hashSem
	if w := e.login("alice", goodPW, req{}); w.Code != http.StatusNoContent {
		t.Fatalf("after release: %d", w.Code)
	}
}

// --- registration ---

func TestRegisterHappyPath(t *testing.T) {
	e := newLocalEnv(t)
	ctx := context.Background()
	one := 2
	id, code := e.invite(t, 7, &one)
	if w := e.post("/auth/local/invite", map[string]string{"code": code}, req{}); w.Code != 200 || !strings.Contains(w.Body.String(), `"valid":true`) || !strings.Contains(w.Body.String(), `"expires_at"`) {
		t.Fatalf("invite check: %d %s", w.Code, w.Body)
	}
	w := e.post("/auth/local/register", reg(code, "  Alice.B  ", "  Alice B ", goodPW), req{})
	sc := cookie(w, UserCookie)
	if w.Code != http.StatusCreated || sc == nil || !sc.HttpOnly || !sc.Secure || sc.SameSite != http.SameSiteLaxMode || !e.valid(sc) {
		t.Fatalf("register: %d %s %+v", w.Code, w.Body, sc)
	}
	if c := cookie(w, localPreCookie); c == nil || c.MaxAge >= 0 {
		t.Fatal("pre-login cookie not cleared")
	}
	a, err := e.st.LocalAccountByUsername(ctx, "alice.b")
	if err != nil || !strings.HasPrefix(a.Sub, "local:") || len(a.Sub) != len("local:")+36 || !strings.HasPrefix(a.PasswordHash, "$argon2id$") {
		t.Fatalf("account %+v %v", a, err)
	}
	if strings.Contains(a.PasswordHash, goodPW) {
		t.Fatal("password stored in clear")
	}
	u, _ := e.st.User(ctx, a.Sub)
	if u.Name != "Alice B" || IsAdmin(e.sess.Cfg, u) {
		t.Fatalf("user %+v", u)
	}
	is, _ := e.st.ListInvites(ctx)
	if len(is) != 1 || is[0].ID != id || is[0].Uses != 1 {
		t.Fatalf("invites %+v", is)
	}
	// the username is case-insensitive and unique
	if w := e.post("/auth/local/register", reg(code, "ALICE.B", "Other", goodPW), req{}); w.Code != http.StatusConflict || errCode(w) != "username_taken" {
		t.Fatalf("duplicate: %d %s", w.Code, w.Body)
	}
	if is, _ := e.st.ListInvites(ctx); is[0].Uses != 1 {
		t.Fatal("refused registration consumed a use")
	}
}

func TestRegisterInvalidInvites(t *testing.T) {
	e := newLocalEnv(t)
	ctx := context.Background()
	one := 1
	_, expired := e.invite(t, 1, nil)
	revokedID, revoked := e.invite(t, 7, nil)
	e.st.RevokeInvite(ctx, revokedID, e.now.Unix())
	_, used := e.invite(t, 7, &one)
	if w := e.post("/auth/local/register", reg(used, "first", "First", goodPW), req{}); w.Code != http.StatusCreated {
		t.Fatalf("first use: %d %s", w.Code, w.Body)
	}
	e.now = e.now.Add(24*time.Hour + time.Second)
	for name, code := range map[string]string{"expired": expired, "revoked": revoked, "used up": used, "unknown": "nope", "empty": ""} {
		if w := e.post("/auth/local/register", reg(code, "user-"+strings.ReplaceAll(name, " ", ""), "X", goodPW), req{}); w.Code != http.StatusBadRequest || errCode(w) != "invalid_invite" {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
		if w := e.post("/auth/local/invite", map[string]string{"code": code}, req{}); w.Code != 404 || strings.TrimSpace(w.Body.String()) != `{"valid":false}` {
			t.Errorf("%s check: %d %s", name, w.Code, w.Body)
		}
	}
	// username_taken is only reported to holders of a valid invite
	if w := e.post("/auth/local/register", reg("nope", "first", "X", goodPW), req{}); errCode(w) != "invalid_invite" {
		t.Errorf("taken username with bad invite: %s", w.Body)
	}
}

func TestRegisterConcurrentSingleUse(t *testing.T) {
	e := newLocalEnv(t)
	one := 1
	_, code := e.invite(t, 7, &one)
	const n = 8
	var wg sync.WaitGroup
	codes := make([]int, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i] = e.post("/auth/local/register", reg(code, fmt.Sprintf("racer%d", i), fmt.Sprintf("R%d", i), goodPW), req{}).Code
		}()
	}
	wg.Wait()
	created := 0
	for _, c := range codes {
		if c == http.StatusCreated {
			created++
		} else if c != http.StatusBadRequest {
			t.Errorf("unexpected status %d", c)
		}
	}
	as, _ := e.st.ListLocalAccounts(context.Background())
	is, _ := e.st.ListInvites(context.Background())
	if created != 1 || len(as) != 1 || is[0].Uses != 1 {
		t.Fatalf("created=%d accounts=%d uses=%d (%v)", created, len(as), is[0].Uses, codes)
	}
}

func TestRegisterInputRules(t *testing.T) {
	e := newLocalEnv(t)
	_, code := e.invite(t, 7, nil)
	long := strings.Repeat("a", 32)
	for _, c := range []struct {
		user, name, pw, want string
	}{
		{"ab", "N", goodPW, "invalid_username"},
		{long + "b", "N", goodPW, "invalid_username"}, // 33
		{"_abc", "N", goodPW, "invalid_username"},
		{".abc", "N", goodPW, "invalid_username"},
		{"a bc", "N", goodPW, "invalid_username"},
		{"abc@d", "N", goodPW, "invalid_username"},
		{"élise", "N", goodPW, "invalid_username"},
		{"admin", "N", goodPW, "invalid_username"},
		{"ROOT", "N", goodPW, "invalid_username"},
		{"teubby", "N", goodPW, "invalid_username"},
		{"system", "N", goodPW, "invalid_username"},
		{"bob", "", goodPW, "invalid_display_name"},
		{"bob", "   ", goodPW, "invalid_display_name"},
		{"bob", strings.Repeat("é", 41), goodPW, "invalid_display_name"},
		{"bob", "bad\x07name", goodPW, "invalid_display_name"},
		{"bob", "line\nbreak", goodPW, "invalid_display_name"},
		{"bob", "N", "short", "weak_password"},
		{"bob", "N", "123456789", "weak_password"},              // 9
		{"bob", "N", strings.Repeat("😀", 9), "weak_password"},   // 36 bytes, 9 runes
		{"bob", "N", strings.Repeat("x", 129), "weak_password"}, // 129 runes
		{"bob1234567", "N", "BOB1234567", "weak_password"},      // the username
		{"bob", "N", "password123", "weak_password"},            // deny-list
		{"bob", "N", "AzertyUiop", "weak_password"},             // deny-list, any case
		{"bob", "N", "1234567890", "weak_password"},             // deny-list
	} {
		w := e.post("/auth/local/register", reg(code, c.user, c.name, c.pw), req{})
		if w.Code != http.StatusBadRequest || errCode(w) != c.want {
			t.Errorf("%q/%q/%q: %d %s, want %s", c.user, c.name, c.pw, w.Code, w.Body, c.want)
		}
	}
	for i, c := range []struct{ user, name, pw string }{
		{"abc", "Ab", strings.Repeat("é", 10)}, // 10 runes (20 bytes) is enough
		{long, strings.Repeat("é", 40), strings.Repeat("x", 128)},
		{"a.b-c_d9", "Zoé 🎧", "no composition rules at all"},
	} {
		if w := e.post("/auth/local/register", reg(code, c.user, c.name, c.pw), req{}); w.Code != http.StatusCreated {
			t.Errorf("valid #%d: %d %s", i, w.Code, w.Body)
		}
	}
	// malformed bodies
	for _, body := range []any{map[string]any{"code": code, "extra": 1}, "string"} {
		if w := e.post("/auth/local/register", body, req{}); w.Code != http.StatusBadRequest || errCode(w) != "bad_request" {
			t.Errorf("body %v: %d %s", body, w.Code, w.Body)
		}
	}
	big := reg(code, "bigbody", "N", strings.Repeat("x", 5000))
	if w := e.post("/auth/local/register", big, req{}); w.Code != http.StatusBadRequest {
		t.Errorf("5 KB body: %d", w.Code)
	}
}

// --- login ---

func TestLocalLogin(t *testing.T) {
	e := newLocalEnv(t)
	e.register(t, "alice")
	w := e.login(" Alice ", goodPW, req{})
	if w.Code != http.StatusNoContent || cookie(w, UserCookie) == nil || !e.valid(cookie(w, UserCookie)) {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	wrong := e.login("alice", "wrong password", req{})
	before := hashRuns.Load()
	unknown := e.login("nobody", "wrong password", req{})
	if hashRuns.Load()-before != 1 {
		t.Fatalf("unknown user ran %d hashes, want 1", hashRuns.Load()-before)
	}
	before = hashRuns.Load()
	e.login("alice", "wrong password", req{})
	if hashRuns.Load()-before != 1 {
		t.Fatalf("known user ran %d hashes", hashRuns.Load()-before)
	}
	for name, w := range map[string]*httptest.ResponseRecorder{"wrong": wrong, "unknown": unknown} {
		if w.Code != http.StatusUnauthorized || strings.TrimSpace(w.Body.String()) != `{"error":"invalid_credentials"}` || cookie(w, UserCookie) != nil {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if wrong.Body.String() != unknown.Body.String() {
		t.Error("unknown and wrong bodies differ")
	}
}

func TestLockFor(t *testing.T) {
	for n, want := range map[int]time.Duration{1: 0, 4: 0, 5: 15 * time.Minute, 6: 0, 10: 30 * time.Minute, 15: time.Hour,
		35: 16 * time.Hour, 40: 24 * time.Hour, 45: 24 * time.Hour, 5000: 24 * time.Hour} {
		if got := lockFor(n); got != want {
			t.Errorf("lockFor(%d) = %v want %v", n, got, want)
		}
	}
}

func TestLockout(t *testing.T) {
	e := newLocalEnv(t)
	e.register(t, "alice")
	const src = "10.5.5.5"
	a := req{ip: src + ":1"}
	fail := func(n int) {
		for range n {
			if w := e.login("alice", "wrong password", a); w.Code != 401 {
				t.Fatalf("fail: %d", w.Code)
			}
		}
	}
	entry := func() lockout {
		e.local.locks.mu.Lock()
		defer e.local.locks.mu.Unlock()
		return e.local.locks.m[lockKey("alice", src)]
	}
	lockedFor := func() time.Duration { return entry().until.Sub(e.now).Round(time.Minute) }
	fail(4)
	if lockedFor() > 0 {
		t.Fatal("locked after 4 failures")
	}
	fail(1)
	if d := lockedFor(); d != 15*time.Minute {
		t.Fatalf("first lock %v", d)
	}
	// source A is locked: the right password gets the same answer, and still costs a hash
	wrongW := e.login("alice", "wrong password", a)
	before := hashRuns.Load()
	w := e.login("alice", goodPW, a)
	if w.Code != 401 || w.Body.String() != wrongW.Body.String() || cookie(w, UserCookie) != nil || hashRuns.Load()-before != 1 {
		t.Fatalf("locked login: %d %s hashes=%d", w.Code, w.Body, hashRuns.Load()-before)
	}
	// attempts while locked are not counted
	if n := entry().fails; n != 5 {
		t.Fatalf("failures while locked counted: %d", n)
	}
	// source B (another IP) with the right password still gets in, and does not unlock A
	if w := e.login("alice", goodPW, req{ip: "10.6.6.6:1"}); w.Code != http.StatusNoContent {
		t.Fatalf("other source: %d %s", w.Code, w.Body)
	}
	if lockedFor() != 15*time.Minute {
		t.Fatal("other source's login unlocked A")
	}
	e.now = e.now.Add(15*time.Minute + time.Second)
	fail(5) // the lock doubles
	if d := lockedFor(); d != 30*time.Minute {
		t.Fatalf("second lock %v", d)
	}
	e.now = e.now.Add(31 * time.Minute)
	if w := e.login("alice", goodPW, a); w.Code != http.StatusNoContent {
		t.Fatalf("after lock: %d", w.Code)
	}
	if entry().fails != 0 {
		t.Fatal("not reset on success")
	}
	fail(4)
	if lockedFor() > 0 {
		t.Fatal("counter not reset")
	}
}

func TestLockoutsBounded(t *testing.T) {
	var lo lockouts
	now := time.Unix(1e9, 0)
	for i := range limitEntries + 1 {
		lo.fail(fmt.Sprint(i), now.Add(time.Duration(i)*time.Millisecond))
	}
	if _, ok := lo.m["0"]; len(lo.m) != limitEntries || ok {
		t.Fatalf("not bounded: %d entries, oldest kept %v", len(lo.m), ok)
	}
	for range lockAfter {
		lo.fail("x", now)
	}
	lo.fail("y", now.Add(lockMax+time.Hour)) // purges every entry a day old and unlocked
	if len(lo.m) != 1 {
		t.Fatalf("not purged: %d entries", len(lo.m))
	}
}

func TestLoginFailBudget(t *testing.T) {
	e := newLocalEnv(t)
	e.register(t, "alice")
	e.local.FailBudget = NewLimiterN(3, time.Minute)
	e.local.FailBudget.Now = func() time.Time { return e.now }
	for range 3 { // from 3 different IPs
		if w := e.login("alice", "wrong password", req{}); w.Code != 401 {
			t.Fatalf("fail: %d", w.Code)
		}
	}
	before := hashRuns.Load()
	if w := e.login("alice", goodPW, req{}); w.Code != http.StatusTooManyRequests || errCode(w) != "rate_limited" || hashRuns.Load() != before {
		t.Fatalf("budget spent: %d %s hashes=%d", w.Code, w.Body, hashRuns.Load()-before)
	}
	e.now = e.now.Add(time.Minute)
	if w := e.login("alice", goodPW, req{}); w.Code != http.StatusNoContent {
		t.Fatalf("after a minute: %d", w.Code)
	}
}

func TestPasswordChangeOwnHashSlot(t *testing.T) {
	e := newLocalEnv(t)
	a := e.register(t, "alice")
	hashWait = 20 * time.Millisecond
	defer func() { hashWait = 2 * time.Second }()
	hashSem <- struct{}{} // unauthenticated traffic holds both slots
	hashSem <- struct{}{}
	defer func() { <-hashSem; <-hashSem }()
	if w := e.login("alice", goodPW, req{}); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("login with full slots: %d", w.Code)
	}
	if w := e.changePW(a, e.csrfOf(t, a), testOrigin, goodPW, "a brand new passphrase"); w.Code != http.StatusNoContent {
		t.Fatalf("password change starved: %d %s", w.Code, w.Body)
	}
}

func TestLocalRateLimits(t *testing.T) {
	e := newLocalEnv(t)
	e.register(t, "alice")
	ip := "10.9.9.9:1"
	for i := range 10 {
		if w := e.login("nobody", "wrong password", req{ip: ip}); w.Code != 401 {
			t.Fatalf("login %d: %d", i, w.Code)
		}
	}
	if w := e.login("alice", goodPW, req{ip: ip}); w.Code != http.StatusTooManyRequests || errCode(w) != "rate_limited" {
		t.Fatalf("11th login: %d %s", w.Code, w.Body)
	}
	e.now = e.now.Add(time.Minute)
	if w := e.login("alice", goodPW, req{ip: ip}); w.Code != http.StatusNoContent {
		t.Fatalf("after a minute: %d", w.Code)
	}

	// registration: 5 per hour per IP (attempts that reach the invite check)
	ip = "10.8.8.8:1"
	for i := range 5 {
		if w := e.post("/auth/local/register", reg("bad", fmt.Sprintf("user%d", i), "N", goodPW), req{ip: ip}); errCode(w) != "invalid_invite" {
			t.Fatalf("register %d: %d %s", i, w.Code, w.Body)
		}
	}
	_, code := e.invite(t, 7, nil)
	if w := e.post("/auth/local/register", reg(code, "late", "N", goodPW), req{ip: ip}); w.Code != http.StatusTooManyRequests || errCode(w) != "rate_limited" {
		t.Fatalf("6th register: %d %s", w.Code, w.Body)
	}
	e.now = e.now.Add(59 * time.Minute)
	if w := e.post("/auth/local/register", reg(code, "late", "N", goodPW), req{ip: ip}); w.Code != http.StatusTooManyRequests {
		t.Fatalf("within the hour: %d", w.Code)
	}
	e.now = e.now.Add(time.Minute)
	if w := e.post("/auth/local/register", reg(code, "late", "N", goodPW), req{ip: ip}); w.Code != http.StatusCreated {
		t.Fatalf("after an hour: %d %s", w.Code, w.Body)
	}

	// invite checks
	ip = "10.7.7.7:1"
	for i := range 11 {
		w := e.post("/auth/local/invite", map[string]string{"code": "x"}, req{ip: ip})
		if (i < 10 && w.Code != 404) || (i == 10 && w.Code != http.StatusTooManyRequests) {
			t.Fatalf("invite check %d: %d", i, w.Code)
		}
	}
}

func TestLocalCSRFAndOrigin(t *testing.T) {
	e := newLocalEnv(t)
	e.register(t, "alice")
	_, code := e.invite(t, 7, nil)
	for name, o := range map[string]req{
		"no csrf":        {noCSRF: true},
		"no cookie":      {csrfCookie: "-"},
		"mismatch":       {csrfHeader: "other"},
		"no origin":      {noOrigin: true},
		"bad origin":     {origin: "https://evil.example"},
		"origin w/ path": {origin: testOrigin + "/"},
		"http origin":    {origin: "http://teubby.example"},
	} {
		if w := e.login("alice", goodPW, o); w.Code != http.StatusForbidden || cookie(w, UserCookie) != nil {
			t.Errorf("login %s: %d", name, w.Code)
		}
		if w := e.post("/auth/local/register", reg(code, "mallory", "M", goodPW), o); w.Code != http.StatusForbidden {
			t.Errorf("register %s: %d", name, w.Code)
		}
		if w := e.post("/auth/local/invite", map[string]string{"code": code}, o); w.Code != http.StatusForbidden {
			t.Errorf("invite %s: %d", name, w.Code)
		}
	}
	// the player pre-login cookie is not accepted here
	r := httptest.NewRequest("POST", "/auth/local/login", strings.NewReader(`{"username":"alice","password":"`+goodPW+`"}`))
	r.Header.Set("Origin", testOrigin)
	r.Header.Set("X-CSRF-Token", testPre)
	r.AddCookie(&http.Cookie{Name: preLoginCookie, Value: testPre})
	if w := e.serve(r); w.Code != http.StatusForbidden {
		t.Errorf("player csrf cookie accepted: %d", w.Code)
	}
}

// --- sessions ---

func TestLoginRotatesSession(t *testing.T) {
	e := newLocalEnv(t)
	old := e.register(t, "alice")
	w := e.login("alice", goodPW, req{cookies: []*http.Cookie{old}})
	nc := cookie(w, UserCookie)
	if w.Code != http.StatusNoContent || nc == nil || nc.Value == old.Value {
		t.Fatalf("login: %d", w.Code)
	}
	if e.valid(old) || !e.valid(nc) {
		t.Fatal("old session survived the login")
	}
	if len(e.logout) != 1 || string(e.logout[0]) != string(HashToken(old.Value)) {
		t.Fatal("old session's sockets not closed")
	}
	// registering while logged in (e.g. as an OIDC user) rotates too
	oidc := e.userCookie(t, "oidc-user")
	_, code := e.invite(t, 7, nil)
	w = e.post("/auth/local/register", reg(code, "bob", "Bob", goodPW), req{cookies: []*http.Cookie{oidc}})
	if w.Code != http.StatusCreated || e.valid(oidc) {
		t.Fatalf("register rotation: %d valid=%v", w.Code, e.valid(oidc))
	}
}

func (e *lenv) changePW(c *http.Cookie, csrf, origin, cur, nw string) *httptest.ResponseRecorder {
	b, _ := json.Marshal(map[string]string{"current_password": cur, "new_password": nw})
	r := httptest.NewRequest("POST", "/auth/local/password", strings.NewReader(string(b)))
	r.RemoteAddr = e.nextIP()
	r.Header.Set("Origin", origin)
	r.Header.Set("X-CSRF-Token", csrf)
	if c != nil {
		r.AddCookie(c)
	}
	return e.serve(r)
}

func (e *lenv) csrfOf(t *testing.T, c *http.Cookie) string {
	se, err := e.sess.Check(context.Background(), HashToken(c.Value), KindUser)
	if err != nil {
		t.Fatal(err)
	}
	return CSRFToken(se)
}

func TestPasswordChange(t *testing.T) {
	e := newLocalEnv(t)
	a := e.register(t, "alice")
	b := cookie(e.login("alice", goodPW, req{}), UserCookie)
	const newPW = "a brand new passphrase"
	tok := e.csrfOf(t, a)
	for name, w := range map[string]*httptest.ResponseRecorder{
		"no session": e.changePW(nil, tok, testOrigin, goodPW, newPW),
		"no csrf":    e.changePW(a, "", testOrigin, goodPW, newPW),
		"other csrf": e.changePW(a, e.csrfOf(t, b), testOrigin, goodPW, newPW),
		"pre csrf":   e.changePW(a, testPre, testOrigin, goodPW, newPW),
		"bad origin": e.changePW(a, tok, "https://evil.example", goodPW, newPW),
		"wrong curr": e.changePW(a, tok, testOrigin, "wrong password", newPW),
		"weak new":   e.changePW(a, tok, testOrigin, goodPW, "password123"),
	} {
		want := map[string]int{"no session": 401, "wrong curr": 401, "weak new": 400}[name]
		if want == 0 {
			want = 403
		}
		if w.Code != want {
			t.Errorf("%s: %d %s, want %d", name, w.Code, w.Body, want)
		}
	}
	if !e.valid(a) || !e.valid(b) {
		t.Fatal("refused changes must not touch sessions")
	}
	w := e.changePW(a, tok, testOrigin, goodPW, newPW)
	nc := cookie(w, UserCookie)
	if w.Code != http.StatusNoContent || nc == nil {
		t.Fatalf("change: %d %s", w.Code, w.Body)
	}
	if e.valid(a) || e.valid(b) || !e.valid(nc) {
		t.Fatalf("sessions after change: a=%v b=%v new=%v", e.valid(a), e.valid(b), e.valid(nc))
	}
	if w := e.login("alice", goodPW, req{}); w.Code != 401 {
		t.Fatal("old password still works")
	}
	if w := e.login("alice", newPW, req{}); w.Code != http.StatusNoContent {
		t.Fatal("new password refused")
	}
	// an OIDC user has no local password
	o := e.userCookie(t, "oidc-user")
	if w := e.changePW(o, e.csrfOf(t, o), testOrigin, goodPW, newPW); w.Code != http.StatusForbidden {
		t.Fatalf("oidc user: %d", w.Code)
	}
}

// --- admin rights ---

func TestLocalNeverAdmin(t *testing.T) {
	e := newLocalEnv(t)
	e.register(t, "alice")
	a, _ := e.st.LocalAccountByUsername(context.Background(), "alice")
	cfg := config.Config{AdminSubs: map[string]bool{a.Sub: true}, AdminEmails: map[string]bool{"a@example.com": true}}
	u := store.User{Sub: a.Sub, OIDCAdmin: true, Email: "a@example.com", EmailVerified: true}
	if IsAdmin(cfg, u) {
		t.Fatal("local account is admin")
	}
	if !IsAdmin(cfg, store.User{Sub: "oidc", OIDCAdmin: true}) {
		t.Fatal("oidc admin refused")
	}
}

func TestOIDCSubjectInLocalNamespaceRefused(t *testing.T) {
	e := newEnv(t)
	e.idp.claims = map[string]any{"sub": "local:00000000-0000-4000-8000-000000000000"}
	if w := e.login(t, nil); w.Code != http.StatusBadRequest || cookie(w, UserCookie) != nil {
		t.Fatalf("local: subject accepted: %d", w.Code)
	}
}

func TestDisplayNameRules(t *testing.T) {
	for _, bad := range []string{"evil\u202egnp", "zero\u200bwidth", "bom\ufeff", "tab\there"} {
		if _, ok := CleanDisplayName(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
	e := newLocalEnv(t)
	e.register(t, "alice") // display name "Name alice"
	_, code := e.invite(t, 7, nil)
	if w := e.post("/auth/local/register", reg(code, "mallory", "  name ALICE ", goodPW), req{}); w.Code != http.StatusConflict || errCode(w) != "display_name_taken" {
		t.Fatalf("duplicate display name: %d %s", w.Code, w.Body)
	}
	if w := e.post("/auth/local/register", reg(code, "mallory", "Mallory", goodPW), req{}); w.Code != http.StatusCreated {
		t.Fatalf("distinct name: %d %s", w.Code, w.Body)
	}
}
