package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"teubby/internal/auth"
	"teubby/internal/config"
	"teubby/internal/store"
	"teubby/internal/ws"
)

func newHandler(t *testing.T) (http.Handler, *auth.Sessions) {
	return newHandlerCfg(t, config.Policy{})
}

func newHandlerCfg(t *testing.T, p config.Policy) (http.Handler, *auth.Sessions) {
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := config.Config{PublicOrigin: "https://teubby.example", PublicHost: "teubby.example", AdminSubs: map[string]bool{"boss": true}, Policy: p}
	sess := &auth.Sessions{Store: st, Cfg: cfg, Now: time.Now}
	// OIDC stays nil: discovery needs a provider and its routes are covered in internal/auth.
	return New(Deps{Cfg: cfg, Store: st, Sessions: sess, PlayerLogin: &auth.PlayerLogin{Sessions: sess, Limiter: auth.NewLimiter()}, Local: auth.NewLocal(sess, nil),
		Hub: ws.NewHub(cfg, st, sess, nil)}), sess
}

func do(h http.Handler, method, path string, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func get(h http.Handler, path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	return do(h, "GET", path, "", cookies...)
}

func TestRoutes(t *testing.T) {
	h, _ := newHandler(t)
	// The pages and static files belong to the front image (front/).
	for _, path := range []string{"/nope", "/", "/player", "/player/login", "/static/teubby.css"} {
		if w := get(h, path); w.Code != 404 && w.Code != 405 {
			t.Errorf("GET %s: %d, want 404/405", path, w.Code)
		}
	}
	// POST /player/login is routed (403: no CSRF), not 405/404
	if w := do(h, "POST", "/player/login", "token=x"); w.Code != http.StatusForbidden {
		t.Errorf("POST /player/login: %d", w.Code)
	}
	if w := do(h, "POST", "/api/session", ""); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /api/session: %d", w.Code)
	}
}

func TestAPISession(t *testing.T) {
	h, sess := newHandler(t)
	ctx := context.Background()
	check := func(name string, w *httptest.ResponseRecorder, code int, want map[string]any) {
		t.Helper()
		if w.Code != code || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("%s: %d %v", name, w.Code, w.Header())
		}
		var got map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if want != nil && !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v, want %v", name, got, want)
		}
	}

	feats := map[string]any{"local_accounts": true, "account_invites": true, "room_invites": true, "rooms_mode": "ui", "spotify": false, "navidrome": false}
	check("none", get(h, "/api/session"), http.StatusUnauthorized, map[string]any{"error": "unauthorized", "features": feats})
	check("bogus cookie", get(h, "/api/session", &http.Cookie{Name: auth.UserCookie, Value: "x"}), http.StatusUnauthorized, nil)

	sess.Store.UpsertUser(ctx, store.User{Sub: "u", Name: "U"}, 1)
	uc, _ := sess.NewUser(ctx, "u")
	se, err := sess.FromRequest(withCookie(uc), auth.KindUser)
	if err != nil {
		t.Fatal(err)
	}
	check("user", get(h, "/api/session", uc), 200, map[string]any{"kind": "user", "csrf": auth.CSRFToken(se), "local": false, "is_admin": false, "features": feats})
	sess.Store.UpsertUser(ctx, store.User{Sub: "boss", Name: "B"}, 1)
	bc, _ := sess.NewUser(ctx, "boss")
	bs, _ := sess.FromRequest(withCookie(bc), auth.KindUser)
	check("admin", get(h, "/api/session", bc), 200, map[string]any{"kind": "user", "csrf": auth.CSRFToken(bs), "local": false, "is_admin": true, "features": feats})

	id, _, _ := auth.CreatePlayer(ctx, sess.Store, "salle", 1, time.Now())
	pc, _ := sess.NewPlayer(ctx, id)
	check("player", get(h, "/api/session", pc), 200, map[string]any{"kind": "player"})
	// A player cookie sent under the user cookie name is not a user session.
	check("player as user", get(h, "/api/session", &http.Cookie{Name: auth.UserCookie, Value: pc.Value}), http.StatusUnauthorized, nil)
}

func withCookie(c *http.Cookie) *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(c)
	return r
}

func TestPreloginRoundTrip(t *testing.T) {
	h, sess := newHandler(t)
	_, tok, err := auth.CreatePlayer(context.Background(), sess.Store, "salle", 1, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	w := get(h, "/api/prelogin")
	var body struct{ CSRF string }
	json.Unmarshal(w.Body.Bytes(), &body)
	var pre *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == "teubby_csrf_pre" {
			pre = c
		}
	}
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || pre == nil || body.CSRF == "" || pre.Value != body.CSRF ||
		pre.Path != "/player/login" || !pre.HttpOnly || !pre.Secure || pre.SameSite != http.SameSiteStrictMode {
		t.Fatalf("prelogin: %d %v %+v", w.Code, body, pre)
	}

	form := func(csrf string) string { return url.Values{"csrf": {csrf}, "token": {tok}}.Encode() }
	if w := do(h, "POST", "/player/login", form("other"), pre); w.Code != http.StatusForbidden {
		t.Errorf("mismatched csrf: %d", w.Code)
	}
	if w := do(h, "POST", "/player/login", form(body.CSRF)); w.Code != http.StatusForbidden {
		t.Errorf("missing cookie: %d", w.Code)
	}
	w = do(h, "POST", "/player/login", form(body.CSRF), pre)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/player" {
		t.Fatalf("login: %d %s", w.Code, w.Header().Get("Location"))
	}
	var pc *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == auth.PlayerCookie {
			pc = c
		}
	}
	if pc == nil {
		t.Fatal("no player cookie")
	}
	if w := get(h, "/api/session", pc); w.Code != 200 || !strings.Contains(w.Body.String(), `"kind":"player"`) {
		t.Errorf("session after login: %d %s", w.Code, w.Body)
	}
}

func TestSecurityHeaders(t *testing.T) {
	h, _ := newHandler(t)
	for _, path := range []string{"/nope", "/healthz", "/api/session", "/api/prelogin"} {
		hd := get(h, path).Header()
		if csp := hd.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "frame-ancestors 'none'") {
			t.Errorf("%s CSP %q", path, csp)
		}
		if hd.Get("X-Content-Type-Options") != "nosniff" || hd.Get("Referrer-Policy") != "strict-origin-when-cross-origin" || hd.Get("Strict-Transport-Security") == "" {
			t.Errorf("%s headers %v", path, hd)
		}
	}
}

func TestHealthz(t *testing.T) {
	h, sess := newHandler(t)
	sess.Store.UpsertUser(context.Background(), store.User{Sub: "secret-sub", Name: "Secret Name", Email: "secret@example.com"}, 1)
	w := get(h, "/healthz")
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, `"db_ok":true`) || !strings.Contains(body, `"player_online":false`) ||
		!strings.Contains(body, `"player_stalled"`) || !strings.Contains(body, `"consecutive_failures":0`) {
		t.Fatalf("%d %s", w.Code, body)
	}
	for _, leak := range []string{"secret", "version", "Secret"} {
		if strings.Contains(body, leak) {
			t.Errorf("healthz leaks %q: %s", leak, body)
		}
	}
}

func TestLocalAccountRoundTrip(t *testing.T) {
	h, sess := newHandler(t)
	ctx := context.Background()
	if w := get(h, "/api/prelogin?for=bogus"); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown for: %d", w.Code)
	}
	w := get(h, "/api/prelogin?for=local")
	var body struct{ CSRF string }
	json.Unmarshal(w.Body.Bytes(), &body)
	var pre *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == "teubby_csrf_local" {
			pre = c
		}
	}
	if w.Code != 200 || pre == nil || pre.Value != body.CSRF || pre.Path != "/auth/local" || !pre.HttpOnly || !pre.Secure || pre.SameSite != http.SameSiteStrictMode {
		t.Fatalf("prelogin local: %d %+v", w.Code, pre)
	}
	_, code, _, err := auth.CreateInvite(ctx, sess.Store, "admin", time.Now(), 7, nil, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	ir := httptest.NewRequest("POST", "/auth/local/invite", strings.NewReader(`{"code":"`+code+`"}`))
	ir.Header.Set("Origin", "https://teubby.example")
	ir.Header.Set("X-CSRF-Token", body.CSRF)
	ir.AddCookie(pre)
	iw := httptest.NewRecorder()
	h.ServeHTTP(iw, ir)
	if iw.Code != 200 {
		t.Fatalf("invite check: %d", iw.Code)
	}
	r := httptest.NewRequest("POST", "/auth/local/register", strings.NewReader(
		`{"code":"`+code+`","username":"Zoe","display_name":"Zoé","password":"long enough passphrase"}`))
	r.Header.Set("Origin", "https://teubby.example")
	r.Header.Set("X-CSRF-Token", body.CSRF)
	r.AddCookie(pre)
	rw := httptest.NewRecorder()
	h.ServeHTTP(rw, r)
	var uc *http.Cookie
	for _, c := range rw.Result().Cookies() {
		if c.Name == auth.UserCookie {
			uc = c
		}
	}
	if rw.Code != http.StatusCreated || uc == nil {
		t.Fatalf("register: %d %s", rw.Code, rw.Body)
	}
	if w := get(h, "/api/session", uc); w.Code != 200 || !strings.Contains(w.Body.String(), `"local":true`) || !strings.Contains(w.Body.String(), `"username":"zoe"`) || !strings.Contains(w.Body.String(), `"is_admin":false`) {
		t.Fatalf("session: %d %s", w.Code, w.Body)
	}
	// the other local routes are mounted (403/401 without CSRF or session, not 404/405)
	for path, want := range map[string]int{"/auth/local/login": 403, "/auth/local/password": 401} {
		if w := do(h, "POST", path, ""); w.Code != want {
			t.Errorf("POST %s: %d want %d", path, w.Code, want)
		}
	}
}
