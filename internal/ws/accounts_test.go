package ws

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"teubby/internal/auth"
	"teubby/internal/config"
	"teubby/internal/store"
)

// localUser creates a local account through an invite and returns its sub and a session cookie.
func (e *env) localUser(t *testing.T, username string) (string, *http.Cookie) {
	t.Helper()
	ctx := context.Background()
	_, tok, _, err := auth.CreateInvite(ctx, e.st, "boss", e.now, 7, nil, "for "+username, 1)
	if err != nil {
		t.Fatal(err)
	}
	sub := "local:" + username
	if err := e.st.RegisterLocal(ctx, auth.HashToken(tok), store.LocalAccount{Sub: sub, Username: username, PasswordHash: "x"}, "L-"+username, e.now.Unix()); err != nil {
		t.Fatal(err)
	}
	c, err := e.sess.NewUser(ctx, sub)
	if err != nil {
		t.Fatal(err)
	}
	return sub, c
}

func paced(t *testing.T, c *websocket.Conn, msg string) {
	t.Helper()
	send(t, c, msg)
	time.Sleep(120 * time.Millisecond) // stay under 10 messages per second
}

func TestAdminCommandsForbidden(t *testing.T) {
	// the local user is listed by sub in TEUBBY_ADMINS: still not an admin
	e := newEnvCfg(t, func(c *config.Config) { c.AdminSubs = map[string]bool{"local:eve": true} })
	_, lc := e.localUser(t, "eve")
	victim, _ := e.localUser(t, "victim")
	for _, cookie := range []*http.Cookie{e.userCookie(t, "bob"), lc} {
		c := e.mustDial(t, "/ws/client?room=default", cookie)
		if st := readType(t, c, "state"); st["me"].(map[string]any)["is_admin"] != false {
			t.Fatal("non-admin shown as admin")
		}
		for _, m := range []string{
			`{"v":1,"type":"invite.create","request_id":"a","days":7,"max_uses":null}`,
			`{"v":1,"type":"invite.list","request_id":"a"}`,
			`{"v":1,"type":"invite.revoke","request_id":"a","id":1}`,
			`{"v":1,"type":"account.list","request_id":"a"}`,
			`{"v":1,"type":"account.delete","request_id":"a","sub":"` + victim + `"}`,
		} {
			paced(t, c, m)
			if r := readType(t, c, "error"); r["code"] != "forbidden" || r["request_id"] != "a" {
				t.Fatalf("%s: %v", m, r)
			}
		}
	}
	if _, err := e.st.LocalAccountBySub(context.Background(), victim); err != nil {
		t.Fatal("victim deleted by a non-admin")
	}
}

func TestInviteCommands(t *testing.T) {
	e := newEnvCfg(t, func(c *config.Config) { c.AdminSubs = map[string]bool{"boss": true} })
	c := e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "boss"))
	for _, bad := range []string{
		`{"v":1,"type":"invite.create","request_id":"b","days":0,"max_uses":null}`,
		`{"v":1,"type":"invite.create","request_id":"b","days":91,"max_uses":null}`,
		`{"v":1,"type":"invite.create","request_id":"b","max_uses":0}`,
		`{"v":1,"type":"invite.create","request_id":"b","max_uses":1001}`,
		`{"v":1,"type":"invite.create","request_id":"b","max_uses":null,"note":"` + strings.Repeat("n", 61) + `"}`,
		`{"v":1,"type":"invite.create","request_id":"b","max_uses":null,"note":"a\u0007b"}`,
		`{"v":1,"type":"account.delete","request_id":"b","sub":"boss"}`, // OIDC accounts cannot be deleted
	} {
		paced(t, c, bad)
		if r := readType(t, c, "error"); r["code"] != "bad_request" || r["request_id"] != "b" {
			t.Fatalf("%s: %v", bad, r)
		}
	}
	paced(t, c, `{"v":1,"type":"invite.create","request_id":"c","max_uses":3,"note":" team "}`)
	m := readType(t, c, "invite_created")
	u, err := url.Parse(m["url"].(string))
	q, _ := url.ParseQuery(u.Fragment)
	code := q.Get("code")
	if err != nil || m["request_id"] != "c" || !strings.HasPrefix(m["url"].(string), origin+"/join#code=") || len(code) != 43 || m["max_uses"] != float64(3) {
		t.Fatalf("%v", m)
	}
	if exp := int64(m["expires_at"].(float64)); exp < time.Now().Add(7*24*time.Hour-time.Minute).Unix() || exp > time.Now().Add(7*24*time.Hour).Unix() {
		t.Fatalf("default expiry %d", exp)
	}
	if _, err := e.st.ValidInvite(context.Background(), auth.HashToken(code), e.now.Unix()); err != nil {
		t.Fatal("token does not match the stored hash")
	}
	paced(t, c, `{"v":1,"type":"invite.list","request_id":"l"}`)
	inv := readType(t, c, "invites")["invites"].([]any)[0].(map[string]any)
	if inv["created_by_name"] != "N-boss" || inv["uses"] != float64(0) || inv["revoked"] != false || inv["note"] != "team" || inv["max_uses"] != float64(3) {
		t.Fatalf("%v", inv)
	}
	for k := range inv {
		if strings.Contains(k, "token") || strings.Contains(k, "hash") || strings.Contains(k, "code") {
			t.Fatalf("list leaks %s", k)
		}
	}
	paced(t, c, `{"v":1,"type":"invite.revoke","request_id":"r","id":`+itoa(int64(inv["id"].(float64)))+`}`)
	if inv := readType(t, c, "invites")["invites"].([]any)[0].(map[string]any); inv["revoked"] != true {
		t.Fatalf("%v", inv)
	}
	if _, err := e.st.ValidInvite(context.Background(), auth.HashToken(code), e.now.Unix()); err == nil {
		t.Fatal("revoked invite still valid")
	}
	paced(t, c, `{"v":1,"type":"invite.revoke","request_id":"r2","id":999}`)
	if r := readType(t, c, "error"); r["code"] != "not_found" {
		t.Fatalf("%v", r)
	}
}

func TestAccountDelete(t *testing.T) {
	e := newEnvCfg(t, func(c *config.Config) { c.AdminSubs = map[string]bool{"boss": true} })
	ctx := context.Background()
	sub, lc := e.localUser(t, "zoe")
	_, other := e.localUser(t, "other")
	u := e.mustDial(t, "/ws/client?room=default", lc)
	u2 := e.mustDial(t, "/ws/client?room=default", lc) // second tab
	paced(t, u, `{"v":1,"type":"queue.add","request_id":"q","url":"https://youtu.be/dQw4w9WgXcQ"}`)
	paced(t, u, `{"v":1,"type":"folder.create","request_id":"f","name":"Mine"}`)
	if err := e.st.UpsertSpotifyLink(ctx, sub, store.SpotifyLink{RefreshEnc: []byte("x"), SpotifyID: "s"}, 1); err != nil {
		t.Fatal(err)
	}
	admin := e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "boss"))
	inRotation := func(st map[string]any) bool {
		for _, r := range st["rotation"].([]any) {
			if r.(map[string]any)["sub"] == sub {
				return true
			}
		}
		return false
	}
	for st := readType(t, admin, "state"); !inRotation(st); st = readType(t, admin, "state") {
	}
	paced(t, admin, `{"v":1,"type":"account.list","request_id":"l"}`)
	if as := readType(t, admin, "accounts")["accounts"].([]any); len(as) != 2 || as[1].(map[string]any)["username"] != "zoe" || as[1].(map[string]any)["invite_note"] != "for zoe" || as[1].(map[string]any)["display_name"] != "L-zoe" {
		t.Fatalf("%v", as)
	}

	paced(t, admin, `{"v":1,"type":"account.delete","request_id":"d","sub":"`+sub+`"}`)
	if as := readType(t, admin, "accounts"); as["request_id"] != "d" || len(as["accounts"].([]any)) != 1 {
		t.Fatalf("%v", as)
	}
	for _, c := range []*websocket.Conn{u, u2} {
		if s := closeStatus(c, 3*time.Second); s != StatusRevoked {
			t.Fatalf("socket close %d, want 4003", s)
		}
	}
	for st := readType(t, admin, "state"); inRotation(st); st = readType(t, admin, "state") {
	}
	if _, err := e.st.User(ctx, sub); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("user row: %v", err)
	}
	if _, err := e.st.LocalAccountBySub(ctx, sub); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("account: %v", err)
	}
	if _, err := e.sess.Check(ctx, auth.HashToken(lc.Value), auth.KindUser); err == nil {
		t.Fatal("session survived")
	}
	if q, _ := e.st.QueueOf(ctx, 1, sub); len(q) != 0 {
		t.Fatalf("queue %v", q)
	}
	if fs, _ := e.st.Folders(ctx, sub); len(fs) != 0 {
		t.Fatalf("folders %v", fs)
	}
	if _, err := e.st.SpotifyLink(ctx, sub); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("spotify link: %v", err)
	}
	if rot, _ := e.st.Rotation(ctx, 1); len(rot) != 0 {
		t.Fatalf("rotation %v", rot)
	}
	// the other local account is untouched; a deleted session cannot reconnect
	if _, err := e.sess.Check(ctx, auth.HashToken(other.Value), auth.KindUser); err != nil {
		t.Fatal("other account's session deleted")
	}
	if _, resp, err := e.dial("/ws/client?room=default", lc, origin); err == nil || status(resp) != http.StatusUnauthorized {
		t.Fatalf("reconnect: %d", status(resp))
	}
	paced(t, admin, `{"v":1,"type":"account.delete","request_id":"d2","sub":"`+sub+`"}`)
	if r := readType(t, admin, "error"); r["code"] != "not_found" {
		t.Fatalf("%v", r)
	}
}
