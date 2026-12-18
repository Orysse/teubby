package ws

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"teubby/internal/auth"
	"teubby/internal/config"
	"teubby/internal/store"
	"teubby/internal/store/storetest"
	"teubby/internal/track"
	"teubby/internal/track/ndtest"
)

func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	os.Exit(m.Run())
}

const origin = "http://localhost:8080"

type fakeResolver struct{}

func (fakeResolver) Metadata(_ context.Context, ref track.Ref) (store.Track, error) {
	if ref.Source == "sc" {
		return store.Track{Key: "sc:42", Source: "sc", SourceID: "42", CanonicalURL: ref.CanonicalURL, Title: "S", DurationS: 200, FetchedAt: time.Now().Unix()}, nil
	}
	return store.Track{Key: "yt:" + ref.ID, Source: "yt", SourceID: ref.ID, CanonicalURL: ref.CanonicalURL, Title: "T", DurationS: 700, FetchedAt: time.Now().Unix()}, nil
}

// Search returns one result per source; the sc one resolves to sc:42 through its permalink.
func (fakeResolver) Search(_ context.Context, source, query string) ([]store.Track, error) {
	if source == "sc" {
		return []store.Track{{Key: "sc:42", Source: "sc", SourceID: "42", CanonicalURL: "https://soundcloud.com/a/b", Title: query}}, nil
	}
	return []store.Track{{Key: "yt:dQw4w9WgXcQ", Source: "yt", SourceID: "dQw4w9WgXcQ", CanonicalURL: "https://www.youtube.com/watch?v=dQw4w9WgXcQ", Title: query}}, nil
}

type env struct {
	st   *store.Store
	sess *auth.Sessions
	hub  *Hub
	srv  *httptest.Server
	now  time.Time
}

func newEnv(t *testing.T) *env { return newEnvCfg(t, nil) }

func newEnvCfg(t *testing.T, tweak func(*config.Config)) *env {
	st, err := store.Connect(context.Background(), storetest.PostgresURL(t), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{PublicOrigin: origin, PublicHost: "localhost:8080", PresenceGrace: time.Minute,
		StartTimeout: time.Minute, StallTimeout: time.Minute, FailureBreaker: 3, PlayerReload: time.Hour, LongTrackWarn: 600 * time.Second, MaxQueue: 30, MaxFolders: 20, MaxFolderItems: 200}
	if tweak != nil {
		tweak(&cfg)
	}
	e := &env{st: st, now: time.Now()}
	e.sess = &auth.Sessions{Store: st, Cfg: cfg, Now: func() time.Time { return e.now }}
	e.hub = NewHub(cfg, st, e.sess, fakeResolver{})
	ctx, cancel := context.WithCancel(context.Background())
	if err := e.hub.StartRooms(ctx); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ws/client", e.hub.ServeClient)
	mux.HandleFunc("GET /ws/player", e.hub.ServePlayer)
	e.srv = httptest.NewServer(mux)
	t.Cleanup(func() {
		e.hub.CloseAll()
		e.srv.Close()
		e.hub.StopRooms()
		cancel()
		st.Close()
	})
	return e
}

func (e *env) userCookie(t *testing.T, sub string) *http.Cookie {
	t.Helper()
	if err := e.st.UpsertUser(context.Background(), store.User{Sub: sub, Name: "N-" + sub}, 1); err != nil {
		t.Fatal(err)
	}
	if err := e.st.AddMember(context.Background(), 1, sub, 1); err != nil { // the default room
		t.Fatal(err)
	}
	c, err := e.sess.NewUser(context.Background(), sub)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (e *env) playerCookie(t *testing.T) (int64, *http.Cookie) {
	t.Helper()
	id, _, err := auth.CreatePlayer(context.Background(), e.st, "salle", 1, e.now)
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.sess.NewPlayer(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return id, c
}

func (e *env) dial(path string, c *http.Cookie, org string) (*websocket.Conn, *http.Response, error) {
	h := http.Header{}
	if org != "" {
		h.Set("Origin", org)
	}
	if c != nil {
		h.Set("Cookie", c.Name+"="+c.Value)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.srv.URL, "http")+path, &websocket.DialOptions{HTTPHeader: h})
}

func (e *env) mustDial(t *testing.T, path string, c *http.Cookie) *websocket.Conn {
	t.Helper()
	ws, _, err := e.dial(path, c, origin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.CloseNow() })
	return ws
}

func send(t *testing.T, c *websocket.Conn, msg string) {
	t.Helper()
	if err := c.Write(context.Background(), websocket.MessageText, []byte(msg)); err != nil {
		t.Fatal(err)
	}
}

// readType reads until a message of the given type arrives.
func readType(t *testing.T, c *websocket.Conn, typ string) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("waiting for %s: %v", typ, err)
		}
		var m map[string]any
		json.Unmarshal(b, &m)
		if m["type"] == typ {
			return m
		}
	}
}

// readQueue reads states until one carries my_queue (it is left out when unchanged).
func readQueue(t *testing.T, c *websocket.Conn) []any {
	t.Helper()
	for {
		if q, ok := readType(t, c, "state")["my_queue"].([]any); ok {
			return q
		}
	}
}

// closeStatus reads until the connection closes and returns the close code.
func closeStatus(c *websocket.Conn, timeout time.Duration) websocket.StatusCode {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	for {
		if _, _, err := c.Read(ctx); err != nil {
			return websocket.CloseStatus(err)
		}
	}
}

func status(resp *http.Response) int {
	if resp == nil {
		return 0
	}
	return resp.StatusCode
}

func TestOpenChecks(t *testing.T) {
	e := newEnv(t)
	uc := e.userCookie(t, "alice")
	_, pc := e.playerCookie(t)
	for name, c := range map[string]struct {
		path   string
		cookie *http.Cookie
		origin string
		want   int
	}{
		"no session":            {"/ws/client", nil, origin, 401},
		"foreign origin":        {"/ws/client", uc, "https://evil.example", 403},
		"no origin":             {"/ws/client", uc, "", 403},
		"player on client":      {"/ws/client", pc, origin, 401},
		"user on player":        {"/ws/player", uc, origin, 401},
		"player id in user jar": {"/ws/client", &http.Cookie{Name: auth.UserCookie, Value: pc.Value}, origin, 401},
	} {
		_, resp, err := e.dial(c.path, c.cookie, c.origin)
		if err == nil || status(resp) != c.want {
			t.Errorf("%s: err=%v status=%d want %d", name, err, status(resp), c.want)
		}
	}
}

// The test server's Host is 127.0.0.1:port, not the public host: this is the
// proxy case, accepted because Origin matches the public origin exactly.
func TestProxyHostAcceptedAndFullState(t *testing.T) {
	e := newEnv(t)
	c := e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "alice"))
	st := readType(t, c, "state")
	me := st["me"].(map[string]any)
	if me["sub"] != "alice" || st["v"] != float64(1) || st["rotation"] == nil || st["my_queue"] == nil || st["room"] == nil {
		t.Fatalf("state %v", st)
	}
}

func TestQueueAddAndLongTrackNotice(t *testing.T) {
	e := newEnv(t)
	c := e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "alice"))
	send(t, c, `{"v":1,"type":"queue.add","request_id":"r1","url":"https://youtu.be/dQw4w9WgXcQ"}`)
	// state and notice may arrive in either order
	var gotNotice, gotQueue bool
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for !gotNotice || !gotQueue {
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("notice=%v queue=%v: %v", gotNotice, gotQueue, err)
		}
		var m map[string]any
		json.Unmarshal(b, &m)
		switch m["type"] {
		case "notice":
			gotNotice = true
		case "state":
			q, _ := m["my_queue"].([]any) // absent when unchanged
			gotQueue = gotQueue || len(q) == 1
		}
	}
	send(t, c, `{"v":1,"type":"queue.add","request_id":"r2","url":"https://evil.example/x"}`)
	if m := readType(t, c, "error"); m["code"] != "invalid_url" || m["request_id"] != "r2" {
		t.Fatalf("error %v", m)
	}
}

func TestBadMessages(t *testing.T) {
	e := newEnv(t)
	c := e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "alice"))
	send(t, c, `{"v":1,"type":"nope","request_id":"a"}`)
	if m := readType(t, c, "error"); m["code"] != "bad_request" || m["request_id"] != "a" {
		t.Fatalf("%v", m)
	}
	send(t, c, `{"v":1,"type":"leave","extra":1}`)
	if m := readType(t, c, "error"); m["code"] != "bad_request" {
		t.Fatalf("unknown field accepted: %v", m)
	}
	send(t, c, `{"v":1,"type":"started","play_id":"x"}`) // player message on a client socket
	if m := readType(t, c, "error"); m["code"] != "bad_request" {
		t.Fatalf("%v", m)
	}
	send(t, c, `{"v":2,"type":"leave"}`)
	if m := readType(t, c, "error"); m["code"] != "incompatible_version" {
		t.Fatalf("%v", m)
	}
	if s := closeStatus(c, 5*time.Second); s != websocket.StatusPolicyViolation {
		t.Fatalf("close %v", s)
	}
}

func TestReadLimit(t *testing.T) {
	e := newEnv(t)
	c := e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "alice"))
	c.Write(context.Background(), websocket.MessageText, []byte(`{"v":1,"type":"leave","x":"`+strings.Repeat("a", 17<<10)+`"}`))
	if s := closeStatus(c, 5*time.Second); s != websocket.StatusMessageTooBig {
		t.Fatalf("close %v", s)
	}
}

func TestRateLimit(t *testing.T) {
	e := newEnv(t)
	c := e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "alice"))
	for i := 0; i < 15; i++ {
		c.Write(context.Background(), websocket.MessageText, []byte(`{"v":1,"type":"nope"}`))
	}
	if s := closeStatus(c, 5*time.Second); s != websocket.StatusPolicyViolation {
		t.Fatalf("close %v", s)
	}
}

func TestSecondPlayerReplacesFirst(t *testing.T) {
	e := newEnv(t)
	_, pc := e.playerCookie(t)
	first := e.mustDial(t, "/ws/player", pc)
	send(t, first, `{"v":1,"type":"hello","status":"idle"}`)
	e.mustDial(t, "/ws/player", pc)
	if s := closeStatus(first, 5*time.Second); s != StatusReplaced {
		t.Fatalf("close %v", s)
	}
}

func TestRevokedPlayerClosed(t *testing.T) {
	e := newEnv(t)
	id, pc := e.playerCookie(t)
	p := e.mustDial(t, "/ws/player", pc)
	send(t, p, `{"v":1,"type":"hello","status":"idle"}`)
	if err := e.st.RevokePlayer(context.Background(), id, e.now.Unix()); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	e.hub.CheckSessions(context.Background()) // what Run does every 5 s
	if s := closeStatus(p, 6*time.Second); s != StatusRevoked || time.Since(start) > 6*time.Second {
		t.Fatalf("close %v after %v", s, time.Since(start))
	}
}

func TestExpiredUserSessionClosed(t *testing.T) {
	e := newEnv(t)
	c := e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "alice"))
	readType(t, c, "state")
	e.now = e.now.Add(31 * 24 * time.Hour) // fake clock past the absolute expiry
	e.hub.CheckSessions(context.Background())
	if s := closeStatus(c, 6*time.Second); s != StatusRevoked {
		t.Fatalf("close %v", s)
	}
}

func TestPlayerGetsPlay(t *testing.T) {
	e := newEnv(t)
	_, pc := e.playerCookie(t)
	p := e.mustDial(t, "/ws/player", pc)
	c := e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "alice"))
	readType(t, c, "state")
	send(t, p, `{"v":1,"type":"hello","status":"idle"}`)
	send(t, c, `{"v":1,"type":"queue.add","request_id":"r","url":"https://youtu.be/dQw4w9WgXcQ"}`)
	m := readType(t, p, "play")
	if m["source"] != "yt" || m["source_id"] != "dQw4w9WgXcQ" || len(m["play_id"].(string)) != 32 || m["gain_db"] != nil {
		t.Fatalf("play %v", m)
	}
	send(t, p, `{"v":1,"type":"failed","play_id":"`+m["play_id"].(string)+`","code":150}`)
	if n := readType(t, c, "notice"); n["code"] != "track_failed" && n["code"] != "long_track" {
		t.Fatalf("notice %v", n)
	}
}

func TestDecode(t *testing.T) {
	if _, _, err := Decode([]byte(`{"v":1,"type":"hello","status":"idle"} {}`), true); !errors.Is(err, ErrBadMessage) {
		t.Fatalf("trailing data: %v", err)
	}
	m, _, err := Decode([]byte(`{"v":1,"type":"failed","play_id":"p","code":"sc_error"}`), true)
	if err != nil {
		t.Fatal(err)
	}
	if code, ok := failCode(m.(*Failed).Code); !ok || code != "sc_error" {
		t.Fatalf("code %q", code)
	}
	if _, ok := failCode(json.RawMessage(`{"x":1}`)); ok {
		t.Fatal("object code accepted")
	}
}

func TestRotationNext(t *testing.T) {
	e := newEnv(t)
	c := e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "alice"))
	readType(t, c, "state")
	send(t, c, `{"v":1,"type":"queue.add","request_id":"1","url":"https://youtu.be/dQw4w9WgXcQ"}`)
	for len(readQueue(t, c)) != 1 { // one add at a time per user
	}
	send(t, c, `{"v":1,"type":"queue.add","request_id":"2","url":"https://youtu.be/aaaaaaaaaaa"}`)
	for {
		st := readType(t, c, "state")
		rot := st["rotation"].([]any)
		if len(rot) == 1 && rot[0].(map[string]any)["queue_len"] == float64(2) {
			next := rot[0].(map[string]any)["next"].(map[string]any)
			if next["source"] != "yt" || next["source_id"] != "dQw4w9WgXcQ" || next["duration_s"] != float64(700) {
				t.Fatalf("next %v", next)
			}
			return
		}
	}
}

// folders reads until a folders message satisfying ok arrives.
func readFolders(t *testing.T, c *websocket.Conn, ok func([]any) bool) []any {
	t.Helper()
	for {
		if fs := readType(t, c, "folders")["folders"].([]any); ok(fs) {
			return fs
		}
	}
}

func TestFolders(t *testing.T) {
	send := func(t *testing.T, c *websocket.Conn, msg string) { // the server drops sockets above 10 messages per second
		t.Helper()
		send(t, c, msg)
		time.Sleep(150 * time.Millisecond)
	}
	e := newEnvCfg(t, func(c *config.Config) { c.MaxQueue = 2 })
	c := e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "alice"))
	c2 := e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "alice")) // second tab
	if fs := readType(t, c, "folders")["folders"].([]any); len(fs) != 0 {
		t.Fatalf("%v", fs)
	}
	send(t, c, `{"v":1,"type":"folder.create","request_id":"1","name":" Chill "}`)
	fs := readFolders(t, c2, func(fs []any) bool { return len(fs) == 1 }) // the other tab is told too
	f := fs[0].(map[string]any)
	fid := int64(f["id"].(float64))
	if f["name"] != "Chill" || len(f["items"].([]any)) != 0 {
		t.Fatalf("%v", f)
	}
	send(t, c, `{"v":1,"type":"folder.create","request_id":"2","name":"Chill"}`)
	if m := readType(t, c, "error"); m["code"] != "name_taken" || m["request_id"] != "2" {
		t.Fatalf("%v", m)
	}
	send(t, c, `{"v":1,"type":"folder.create","request_id":"3","name":"  "}`)
	if m := readType(t, c, "error"); m["code"] != "invalid_name" {
		t.Fatalf("%v", m)
	}

	fadd := func(rest string) string {
		return `{"v":1,"type":"folder.add","request_id":"a","folder_id":` + itoa(fid) + `,` + rest + `}`
	}
	send(t, c, fadd(`"track":"sc:999"`)) // sc key never seen in a search: no permalink to resolve
	if m := readType(t, c, "error"); m["code"] != "not_found" {
		t.Fatalf("unknown track: %v", m)
	}
	send(t, c, fadd(`"track":"yt:x","url":"https://youtu.be/dQw4w9WgXcQ"`))
	if m := readType(t, c, "error"); m["code"] != "bad_request" {
		t.Fatalf("both: %v", m)
	}
	send(t, c, fadd(`"x":1`))
	if m := readType(t, c, "error"); m["code"] != "bad_request" {
		t.Fatalf("neither: %v", m)
	}
	send(t, c, fadd(`"url":"https://evil.example/x"`))
	if m := readType(t, c, "error"); m["code"] != "invalid_url" {
		t.Fatalf("bad url: %v", m)
	}
	for _, u := range []string{"dQw4w9WgXcQ", "dQw4w9WgXcQ", "aaaaaaaaaaa", "bbbbbbbbbbb"} { // 2nd is a duplicate
		send(t, c, fadd(`"url":"https://youtu.be/`+u+`"`))
	}
	fs = readFolders(t, c, func(fs []any) bool { return len(fs[0].(map[string]any)["items"].([]any)) == 3 })
	items := fs[0].(map[string]any)["items"].([]any)
	first := items[0].(map[string]any)
	if tr := first["track"].(map[string]any); tr["source_id"] != "dQw4w9WgXcQ" || tr["duration_s"] != float64(700) || tr["source"] != "yt" {
		t.Fatalf("%v", first)
	}
	// by track key: the track is now in the tracks table
	send(t, c, fadd(`"track":"yt:dQw4w9WgXcQ"`))
	readType(t, c, "folders")

	// to_queue: one entry, then the whole folder against a queue limit of 2
	entry := func(i int) string { return itoa(int64(items[i].(map[string]any)["entry_id"].(float64))) }
	send(t, c, `{"v":1,"type":"folder.to_queue","request_id":"q","folder_id":`+itoa(fid)+`,"entry_id":`+entry(2)+`}`)
	readQueue := func(n int) {
		for len(readQueue(t, c)) != n {
		}
	}
	readQueue(1)
	send(t, c, `{"v":1,"type":"folder.to_queue","request_id":"q","folder_id":`+itoa(fid)+`}`)
	if m := readType(t, c, "notice"); m["level"] != "info" || m["message"] != "1 morceau(x) ajouté(s) à ta file (file pleine)" {
		t.Fatalf("%v", m)
	}
	send(t, c, `{"v":1,"type":"folder.to_queue","request_id":"q2","folder_id":`+itoa(fid)+`}`)
	if m := readType(t, c, "error"); m["code"] != "queue_full" || m["request_id"] != "q2" {
		t.Fatalf("%v", m)
	}

	// another user cannot touch alice's folder
	b := e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "bob"))
	for _, cmd := range []string{
		`{"v":1,"type":"folder.rename","request_id":"x","folder_id":FID,"name":"Mine"}`,
		`{"v":1,"type":"folder.delete","request_id":"x","folder_id":FID}`,
		`{"v":1,"type":"folder.remove","request_id":"x","folder_id":FID,"entry_id":` + entry(0) + `}`,
		`{"v":1,"type":"folder.add","request_id":"x","folder_id":FID,"track":"yt:dQw4w9WgXcQ"}`,
		`{"v":1,"type":"folder.to_queue","request_id":"x","folder_id":FID}`,
	} {
		send(t, b, strings.ReplaceAll(cmd, "FID", itoa(fid)))
		if m := readType(t, b, "error"); m["code"] != "not_found" || m["request_id"] != "x" {
			t.Fatalf("%s: %v", cmd, m)
		}
	}

	send(t, c, `{"v":1,"type":"folder.remove","request_id":"r","folder_id":`+itoa(fid)+`,"entry_id":`+entry(0)+`}`)
	readFolders(t, c, func(fs []any) bool { return len(fs[0].(map[string]any)["items"].([]any)) == 2 })
	send(t, c, `{"v":1,"type":"folder.delete","request_id":"d","folder_id":`+itoa(fid)+`}`)
	readFolders(t, c2, func(fs []any) bool { return len(fs) == 0 })
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestSearchAndAddByKey(t *testing.T) {
	e := newEnv(t)
	c := e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "alice"))
	readType(t, c, "state")
	expectErr := func(msg, code string) {
		t.Helper()
		send(t, c, msg)
		time.Sleep(110 * time.Millisecond) // stay under 10 messages per second
		if m := readType(t, c, "error"); m["code"] != code || m["request_id"] != "r" {
			t.Fatalf("%s: %v, want %s", msg, m, code)
		}
	}
	search := func(source, query string) []any {
		t.Helper()
		send(t, c, `{"v":1,"type":"search","request_id":"s-`+source+`","source":"`+source+`","query":"`+query+`"}`)
		m := readType(t, c, "search_results")
		if m["request_id"] != "s-"+source || m["source"] != source {
			t.Fatalf("%v", m)
		}
		return m["results"].([]any)
	}
	queueLen := func(n int) {
		t.Helper()
		for len(readQueue(t, c)) != n {
		}
	}

	// nd is not configured
	expectErr(`{"v":1,"type":"search","request_id":"r","source":"nd","query":"x"}`, "source_disabled")
	expectErr(`{"v":1,"type":"queue.add","request_id":"r","track":"nd:song1"}`, "source_disabled")
	for _, bad := range []string{`"source":"yt","query":"   "`, `"source":"yt","query":"` + strings.Repeat("é", 101) + `"`,
		`"source":"yt","query":"a\u0007b"`, `"source":"xx","query":"a"`} {
		expectErr(`{"v":1,"type":"search","request_id":"r",`+bad+`}`, "bad_request")
	}
	expectErr(`{"v":1,"type":"queue.add","request_id":"r","url":"https://youtu.be/dQw4w9WgXcQ","track":"yt:dQw4w9WgXcQ"}`, "bad_request")
	expectErr(`{"v":1,"type":"queue.add","request_id":"r"}`, "bad_request")
	expectErr(`{"v":1,"type":"queue.add","request_id":"r","track":"yt:../../x"}`, "bad_request")
	expectErr(`{"v":1,"type":"queue.add","request_id":"r","track":"sc:999"}`, "not_found") // never seen in a search

	// yt: a key not in tracks is resolved from its canonical URL
	if r := search("yt", " rick "); len(r) != 1 || r[0].(map[string]any)["key"] != "yt:dQw4w9WgXcQ" ||
		r[0].(map[string]any)["track"].(map[string]any)["title"] != "rick" {
		t.Fatalf("%v", r)
	}
	send(t, c, `{"v":1,"type":"queue.add","request_id":"a1","track":"yt:dQw4w9WgXcQ"}`)
	queueLen(1)
	// sc: the key resolves through the permalink remembered from the search
	if r := search("sc", "titre"); len(r) != 1 || r[0].(map[string]any)["key"] != "sc:42" {
		t.Fatalf("%v", r)
	}
	send(t, c, `{"v":1,"type":"queue.add","request_id":"a2","track":"sc:42"}`)
	queueLen(2)

	// nd, configured
	e.hub.ND = track.NewNavidrome(ndtest.New(t).URL, ndtest.User, ndtest.Password)
	r := search("nd", "song")
	if len(r) != 2 || r[0].(map[string]any)["key"] != "nd:song1" || r[0].(map[string]any)["track"].(map[string]any)["thumbnail_url"] != "/api/nd/cover/song1" {
		t.Fatalf("%v", r)
	}
	if cover, ok := e.hub.NDCover(context.Background(), "song1"); !ok || cover != "mf-song1" {
		t.Fatalf("cover %q %v", cover, ok)
	}
	if _, ok := e.hub.NDCover(context.Background(), "html1"); ok {
		t.Fatal("cover of a song never seen")
	}
	send(t, c, `{"v":1,"type":"queue.add","request_id":"a3","track":"nd:html1"}`) // getSong, not from the search
	queueLen(3)
	if tr, err := e.st.Track(context.Background(), "nd:html1"); err != nil || tr.CoverID != "mf-html1" {
		t.Fatalf("%+v %v", tr, err)
	}
	expectErr(`{"v":1,"type":"queue.add","request_id":"r","track":"nd:missing"}`, "unavailable")
}

func TestPlayerGetsNDPlay(t *testing.T) {
	e := newEnv(t)
	e.hub.ND = track.NewNavidrome(ndtest.New(t).URL, ndtest.User, ndtest.Password)
	_, pc := e.playerCookie(t)
	p := e.mustDial(t, "/ws/player", pc)
	c := e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "alice"))
	readType(t, c, "state")
	send(t, p, `{"v":1,"type":"hello","status":"idle"}`)
	send(t, c, `{"v":1,"type":"queue.add","request_id":"r","track":"nd:song1"}`)
	if m := readType(t, p, "play"); m["source"] != "nd" || m["source_id"] != "song1" || m["gain_db"] != -3.5 {
		t.Fatalf("play %v", m)
	}
	if src, id := e.hub.Playing(1); src != "nd" || id != "song1" {
		t.Fatalf("playing %s %s", src, id)
	}
}

func TestSpotifyDisabled(t *testing.T) {
	e := newEnv(t)
	c := e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "alice"))
	if m := readType(t, c, "spotify"); m["enabled"] != false || m["connected"] != false || m["name"] != "" {
		t.Fatalf("%v", m)
	}
	for _, typ := range []string{"spotify.playlists", "spotify.disconnect"} {
		send(t, c, `{"v":1,"type":"`+typ+`","request_id":"s"}`)
		if m := readType(t, c, "error"); m["code"] != "source_disabled" || m["request_id"] != "s" {
			t.Fatalf("%s: %v", typ, m)
		}
	}
}

// A state carries my_queue only when this socket's queue changed; queue.shuffle
// and queue.clear reach the room.
func TestQueueSentOnChange(t *testing.T) {
	e := newEnv(t)
	c := e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "alice"))
	if q := readQueue(t, c); len(q) != 0 {
		t.Fatalf("first state queue %v", q)
	}
	for i, id := range []string{"aaaaaaaaaaa", "bbbbbbbbbbb", "ccccccccccc"} {
		send(t, c, `{"v":1,"type":"queue.add","request_id":"a`+itoa(int64(i))+`","url":"https://youtu.be/`+id+`"}`)
		for len(readQueue(t, c)) != i+1 {
		}
	}
	send(t, c, `{"v":1,"type":"queue.shuffle","request_id":"s"}`)
	if q := readQueue(t, c); len(q) != 3 {
		t.Fatalf("after shuffle %v", q)
	}
	// Another user connecting changes the room, not my queue: the state leaves it out.
	e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "bob"))
	if _, ok := readType(t, c, "state")["my_queue"]; ok {
		t.Fatal("unchanged queue sent again")
	}
	send(t, c, `{"v":1,"type":"queue.clear","request_id":"c"}`)
	if q := readQueue(t, c); len(q) != 0 {
		t.Fatalf("after clear %v", q)
	}
}

// playlist.activate takes only my own, non-empty folders; deleting the folder stops it.
func TestPlaylistActivate(t *testing.T) {
	e := newEnv(t)
	c := e.mustDial(t, "/ws/client?room=default", e.userCookie(t, "alice"))
	send(t, c, `{"v":1,"type":"playlist.activate","request_id":"p0","folder_id":999}`)
	if m := readType(t, c, "error"); m["code"] != "not_found" {
		t.Fatalf("other folder: %v", m)
	}
	send(t, c, `{"v":1,"type":"folder.create","request_id":"f","name":"mix"}`)
	fid := int64(readFolders(t, c, func(fs []any) bool { return len(fs) == 1 })[0].(map[string]any)["id"].(float64))
	send(t, c, `{"v":1,"type":"playlist.activate","request_id":"p1","folder_id":`+itoa(fid)+`}`)
	if m := readType(t, c, "error"); m["code"] != "playlist_empty" {
		t.Fatalf("empty folder: %v", m)
	}
	send(t, c, `{"v":1,"type":"folder.add","request_id":"f2","folder_id":`+itoa(fid)+`,"url":"https://youtu.be/ddddddddddd"}`)
	readFolders(t, c, func(fs []any) bool { return len(fs[0].(map[string]any)["items"].([]any)) == 1 })
	send(t, c, `{"v":1,"type":"playlist.activate","request_id":"p2","folder_id":`+itoa(fid)+`}`)
	for {
		st := readType(t, c, "state")
		me, rot := st["me"].(map[string]any), st["rotation"].([]any)
		if me["active_playlist"] == float64(fid) && len(rot) == 1 {
			if r := rot[0].(map[string]any); r["playlist"] != true || r["next"] == nil {
				t.Fatalf("rotation entry %v", r)
			}
			break
		}
	}
	// Deleting the folder stops the playlist in the room.
	send(t, c, `{"v":1,"type":"folder.delete","request_id":"f3","folder_id":`+itoa(fid)+`}`)
	for readType(t, c, "state")["me"].(map[string]any)["active_playlist"] != float64(0) {
	}
}
