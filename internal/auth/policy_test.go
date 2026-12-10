package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"teubby/internal/config"
	"teubby/internal/store"
)

func TestAccessGroups(t *testing.T) {
	e := newEnv(t)
	e.sess.Cfg.Policy.AccessGroups = []string{"lab", "staff"}
	e.idp.claims = map[string]any{"groups": []string{"other"}}
	w := e.login(t, nil)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/login?error=access_denied" || cookie(w, UserCookie) != nil {
		t.Fatalf("denied: %d %s", w.Code, w.Header().Get("Location"))
	}
	if c := cookie(w, oidcCookie); c == nil || c.MaxAge >= 0 {
		t.Fatal("oidc cookie not cleared on denial")
	}
	if _, err := e.st.User(context.Background(), "alice-sub"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("denied user stored: %v", err)
	}
	e.idp.claims = map[string]any{"groups": []string{"other", "staff"}}
	if w := e.login(t, nil); w.Header().Get("Location") != "/" || cookie(w, UserCookie) == nil {
		t.Fatalf("allowed: %d %s", w.Code, w.Header().Get("Location"))
	}
	// An admin by TEUBBY_ADMINS is never locked out by access_groups.
	e.sess.Cfg.AdminSubs = map[string]bool{"alice-sub": true}
	e.idp.claims = map[string]any{"groups": []string{}}
	if w := e.login(t, nil); cookie(w, UserCookie) == nil {
		t.Fatalf("admin denied: %s", w.Header().Get("Location"))
	}
}

func TestAdminGroupsAndClaimShapes(t *testing.T) {
	e := newEnv(t)
	e.sess.Cfg.Policy.AdminGroups = []string{"a1", "a2"}
	e.sess.Cfg.Policy.GroupsClaim = "roles"
	for _, c := range []struct {
		claims map[string]any
		want   bool
	}{
		{map[string]any{"roles": []string{"x", "a2"}}, true},
		{map[string]any{"roles": "a1"}, true},             // a single string
		{map[string]any{"roles": []any{1, "a1"}}, true},   // non-strings skipped
		{map[string]any{"groups": []string{"a1"}}, false}, // not the configured claim
		{map[string]any{"roles": 42}, false},
		{map[string]any{"roles": "x"}, false},
	} {
		e.idp.claims = c.claims
		if w := e.login(t, nil); w.Code != http.StatusFound || cookie(w, UserCookie) == nil {
			t.Fatalf("login: %d", w.Code)
		}
		u, err := e.st.User(context.Background(), "alice-sub")
		if err != nil || u.OIDCAdmin != c.want || IsAdmin(e.sess.Cfg, u) != c.want {
			t.Fatalf("%v: admin=%v want %v (%v)", c.claims, u.OIDCAdmin, c.want, err)
		}
	}
}

func TestGroupsScopeAndOnLogin(t *testing.T) {
	scope := func(p config.Policy) string {
		e := newEnv(t)
		e.sess.Cfg.Policy = p
		o, err := NewOIDC(context.Background(), e.sess)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		o.Login(w, httptest.NewRequest("GET", "/auth/login", nil))
		u, _ := url.Parse(w.Header().Get("Location"))
		return u.Query().Get("scope")
	}
	if s := scope(config.Policy{}); strings.Contains(s, "groups") {
		t.Errorf("default scope asks groups: %q", s)
	}
	for _, p := range []config.Policy{{AccessGroups: []string{"x"}}, {AdminGroups: []string{"x"}}, {Declarative: true}} {
		if s := scope(p); !slices.Contains(strings.Fields(s), "groups") {
			t.Errorf("%+v: scope %q", p, s)
		}
	}

	e := newEnv(t)
	o, _ := NewOIDC(context.Background(), e.sess)
	var got []string
	o.OnLogin = func(_ context.Context, sub string, groups []string) error { got = groups; return errors.New("boom") }
	e.mux = http.NewServeMux()
	e.mux.HandleFunc("GET /auth/login", o.Login)
	e.mux.HandleFunc("GET /auth/callback", o.Callback)
	e.idp.claims = map[string]any{"groups": []string{"g1"}}
	if w := e.login(t, nil); w.Code != http.StatusBadRequest || cookie(w, UserCookie) != nil || !slices.Equal(got, []string{"g1"}) {
		t.Fatalf("OnLogin error must fail the login: %d %v", w.Code, got)
	}
}
