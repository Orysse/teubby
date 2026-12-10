package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"teubby/internal/auth"
	"teubby/internal/store"
)

func TestAPIRooms(t *testing.T) {
	h, sess := newHandler(t)
	ctx := context.Background()
	st := sess.Store
	b, _ := st.CreateRoom(ctx, "bb", "Bureau", 1)
	st.UpsertUser(ctx, store.User{Sub: "u", Name: "U"}, 1)
	st.AddMember(ctx, b.ID, "u", 1)
	st.UpsertUser(ctx, store.User{Sub: "boss", Name: "B"}, 1)
	uc, _ := sess.NewUser(ctx, "u")
	bc, _ := sess.NewUser(ctx, "boss")
	if w := get(h, "/api/rooms"); w.Code != http.StatusUnauthorized {
		t.Fatalf("no session: %d", w.Code)
	}
	for c, want := range map[*http.Cookie]string{uc: `[{"slug":"bb","name":"Bureau","role":"member"}]`,
		bc: `[{"slug":"default","name":"Salle","role":"admin"},{"slug":"bb","name":"Bureau","role":"admin"}]`} {
		if w := get(h, "/api/rooms", c); w.Code != 200 || strings.TrimSpace(w.Body.String()) != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
}

func TestAPIRoomsJoin(t *testing.T) {
	h, sess := newHandler(t)
	ctx := context.Background()
	st := sess.Store
	b, _ := st.CreateRoom(ctx, "bb", "Bureau", 1)
	two := 2
	_, code, _, err := auth.CreateRoomInvite(ctx, st, b.ID, "boss", time.Now(), 7, &two, "")
	if err != nil {
		t.Fatal(err)
	}
	_, expired, _, _ := auth.CreateRoomInvite(ctx, st, b.ID, "boss", time.Now().Add(-8*24*time.Hour), 7, nil, "")
	cookie := func(sub string) (*http.Cookie, string) {
		st.UpsertUser(ctx, store.User{Sub: sub, Name: sub}, 1)
		c, _ := sess.NewUser(ctx, sub)
		se, _ := sess.FromRequest(withCookie(c), auth.KindUser)
		return c, auth.CSRFToken(se)
	}
	post := func(body, org, csrf, ip string, c *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/rooms/join", strings.NewReader(body))
		r.RemoteAddr = ip + ":1234"
		if org != "" {
			r.Header.Set("Origin", org)
		}
		if csrf != "" {
			r.Header.Set("X-CSRF-Token", csrf)
		}
		if c != nil {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	const org = "https://teubby.example"
	uc, csrf := cookie("u")
	vc, vcsrf := cookie("v")
	wc, wcsrf := cookie("w")
	body := `{"code":"` + code + `"}`
	if w := post(body, org, csrf, "10.0.0.1", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("no session: %d", w.Code)
	}
	if w := post(body, "https://evil.example", csrf, "10.0.0.1", uc); w.Code != http.StatusForbidden {
		t.Fatalf("origin: %d", w.Code)
	}
	if w := post(body, org, vcsrf, "10.0.0.1", uc); w.Code != http.StatusForbidden { // another session's token
		t.Fatalf("csrf: %d", w.Code)
	}
	if w := post(body, org, "", "10.0.0.1", uc); w.Code != http.StatusForbidden {
		t.Fatalf("no csrf: %d", w.Code)
	}
	if w := post(`{"code":"x","extra":1}`, org, csrf, "10.0.0.1", uc); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown field: %d", w.Code)
	}
	for _, bad := range []string{`{"code":""}`, `{"code":"nope"}`, `{"code":"` + expired + `"}`} {
		if w := post(bad, org, csrf, "10.0.0.1", uc); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "invalid_invite") {
			t.Fatalf("%s: %d %s", bad, w.Code, w.Body)
		}
	}
	w := post(body, org, csrf, "10.0.0.2", uc)
	var res map[string]string
	json.Unmarshal(w.Body.Bytes(), &res)
	if w.Code != 200 || res["slug"] != "bb" {
		t.Fatalf("join: %d %s", w.Code, w.Body)
	}
	if w := post(body, org, csrf, "10.0.0.2", uc); w.Code != 200 { // already a member: no use consumed
		t.Fatalf("rejoin: %d", w.Code)
	}
	if w := post(body, org, vcsrf, "10.0.0.2", vc); w.Code != 200 { // second and last use
		t.Fatalf("second use: %d", w.Code)
	}
	if w := post(body, org, wcsrf, "10.0.0.2", wc); w.Code != http.StatusNotFound { // spent
		t.Fatalf("reuse: %d", w.Code)
	}
	for i := 0; i < 10; i++ {
		post(`{"code":"nope"}`, org, csrf, "10.0.0.3", uc)
	}
	if w := post(body, org, csrf, "10.0.0.3", uc); w.Code != http.StatusTooManyRequests {
		t.Fatalf("rate limit: %d", w.Code)
	}
}
