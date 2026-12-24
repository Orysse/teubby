package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"teubby/internal/config"
	"teubby/internal/store"
)

func TestLocalAccountsOff(t *testing.T) {
	h, sess := newHandlerCfg(t, config.Policy{LocalAccountsOff: true, AccountInvitesOff: true, RoomInvitesOff: true, AchievementsOff: true, Declarative: true})
	for _, path := range []string{"/auth/local/login", "/auth/local/invite", "/auth/local/register", "/auth/local/password", "/api/rooms/join"} {
		if w := do(h, "POST", path, ""); w.Code != http.StatusNotFound {
			t.Errorf("POST %s: %d, want 404", path, w.Code)
		}
	}
	if w := get(h, "/api/achievements?room=default"); w.Code != http.StatusNotFound {
		t.Errorf("achievements: %d, want 404", w.Code)
	}
	if w := get(h, "/api/prelogin?for=local"); w.Code != http.StatusNotFound {
		t.Errorf("prelogin local: %d", w.Code)
	}
	if w := get(h, "/api/prelogin"); w.Code != 200 {
		t.Errorf("prelogin player: %d", w.Code)
	}
	// An existing local session is no session; OIDC sessions are unaffected.
	ctx := context.Background()
	sess.Store.UpsertUser(ctx, store.User{Sub: "local:x", Name: "X"}, 1)
	lc, _ := sess.NewUser(ctx, "local:x")
	w := get(h, "/api/session", lc)
	var body struct {
		Error    string
		Features map[string]any
	}
	json.Unmarshal(w.Body.Bytes(), &body)
	want := map[string]any{"local_accounts": false, "account_invites": false, "room_invites": false, "achievements": false, "rooms_mode": "declarative", "spotify": false, "navidrome": false}
	if w.Code != http.StatusUnauthorized || body.Error != "unauthorized" || len(body.Features) != len(want) {
		t.Fatalf("local session: %d %s", w.Code, w.Body)
	}
	for k, v := range want {
		if body.Features[k] != v {
			t.Errorf("features[%s] = %v, want %v", k, body.Features[k], v)
		}
	}
	if w := get(h, "/api/rooms", lc); w.Code != http.StatusUnauthorized {
		t.Fatalf("local /api/rooms: %d", w.Code)
	}
	sess.Store.UpsertUser(ctx, store.User{Sub: "u", Name: "U"}, 1)
	uc, _ := sess.NewUser(ctx, "u")
	if w := get(h, "/api/session", uc); w.Code != 200 {
		t.Fatalf("oidc session: %d", w.Code)
	}
}

func TestAccountInvitesOff(t *testing.T) {
	h, _ := newHandlerCfg(t, config.Policy{AccountInvitesOff: true})
	for path, want := range map[string]int{"/auth/local/invite": 404, "/auth/local/register": 404, "/auth/local/login": 403, "/auth/local/password": 401, "/api/rooms/join": 401} {
		if w := do(h, "POST", path, ""); w.Code != want {
			t.Errorf("POST %s: %d, want %d", path, w.Code, want)
		}
	}
}
