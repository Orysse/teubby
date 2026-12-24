package room

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"teubby/internal/config"
	"teubby/internal/store"
	"teubby/internal/store/storetest"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type sentNotice struct {
	To string // "" for admins
	Notice
}

type fakeHub struct {
	mu      sync.Mutex
	last    Snapshot
	orders  []PlayerOrder
	notices []sentNotice
}

func (h *fakeHub) Publish(s Snapshot) { h.mu.Lock(); h.last = s; h.mu.Unlock() }
func (h *fakeHub) SendPlayer(o PlayerOrder) {
	h.mu.Lock()
	h.orders = append(h.orders, o)
	h.mu.Unlock()
}
func (h *fakeHub) Notify(sub string, n Notice) {
	h.mu.Lock()
	h.notices = append(h.notices, sentNotice{sub, n})
	h.mu.Unlock()
}
func (h *fakeHub) NotifyAdmins(n Notice) {
	h.mu.Lock()
	h.notices = append(h.notices, sentNotice{"", n})
	h.mu.Unlock()
}

func (h *fakeHub) NotifyRoom(n Notice) {
	h.mu.Lock()
	h.notices = append(h.notices, sentNotice{"room", n})
	h.mu.Unlock()
}

func (h *fakeHub) snap() Snapshot { h.mu.Lock(); defer h.mu.Unlock(); return h.last }
func (h *fakeHub) lastOrder() PlayerOrder {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.orders) == 0 {
		return PlayerOrder{}
	}
	return h.orders[len(h.orders)-1]
}
func (h *fakeHub) ordersCopy() []PlayerOrder {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]PlayerOrder{}, h.orders...)
}
func (h *fakeHub) nOrders() int { h.mu.Lock(); defer h.mu.Unlock(); return len(h.orders) }
func (h *fakeHub) hasNotice(to, code string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, n := range h.notices {
		if n.To == to && n.Code == code {
			return true
		}
	}
	return false
}

type env struct {
	t      *testing.T
	st     *store.Store
	cfg    config.Config
	clock  *fakeClock
	hub    *fakeHub
	room   *Room
	cancel context.CancelFunc

	folders int // folders made by folder(), for unique names
}

func testConfig() config.Config {
	return config.Config{
		PresenceGrace: 150 * time.Second,
		StartTimeout:  45 * time.Second, StallTimeout: 30 * time.Second, FailureBreaker: 3,
		PlayerReload: 4 * time.Hour, MaxQueue: 30,
	}
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Connect(context.Background(), storetest.PostgresURL(t), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for _, sub := range []string{"A", "B", "C", "D", "E", "F", "G", "H", "admin"} {
		if err := st.UpsertUser(context.Background(), store.User{Sub: sub, Name: "name-" + sub}, 1); err != nil {
			t.Fatal(err)
		}
		if err := st.AddMember(context.Background(), 1, sub, 1); err != nil {
			t.Fatal(err)
		}
	}
	e := &env{t: t, st: st, cfg: testConfig(), clock: &fakeClock{t: time.Unix(1_700_000_000, 0)}}
	e.start()
	return e
}

// start (re)creates the room from the store, simulating a server start.
func (e *env) start() {
	e.t.Helper()
	if e.cancel != nil {
		e.cancel()
		<-e.room.done
	}
	e.hub = &fakeHub{}
	r, err := New(context.Background(), e.cfg, e.st, e.hub, e.clock, 1)
	if err != nil {
		e.t.Fatal(err)
	}
	r.tickEvery = time.Hour // tests drive Tick explicitly
	ctx, cancel := context.WithCancel(context.Background())
	e.room, e.cancel = r, cancel
	go r.Run(ctx)
	e.t.Cleanup(func() { cancel(); <-r.done })
}

func (e *env) do(c Cmd) error {
	e.t.Helper()
	return e.room.Do(context.Background(), c)
}

func (e *env) must(c Cmd) {
	e.t.Helper()
	if err := e.do(c); err != nil {
		e.t.Fatalf("%T: %v", c, err)
	}
}

func track(key string) store.Track {
	return store.Track{Key: "yt:" + key, Source: "yt", SourceID: key, CanonicalURL: "https://www.youtube.com/watch?v=" + key, Title: key, DurationS: 100}
}

func (e *env) add(sub string, keys ...string) {
	e.t.Helper()
	for _, k := range keys {
		e.must(AddItem{Sub: sub, Name: "name-" + sub, Track: track(k)})
	}
}

func (e *env) connect(subs ...string) {
	for _, s := range subs {
		e.must(ClientConnected{Sub: s, Name: "name-" + s})
	}
}

// playerUp connects the player and says hello.
func (e *env) playerUp() {
	e.must(PlayerConnected{})
	e.must(PlayerHello{Status: "idle"})
}

func (e *env) nowPlaying() *NowPlaying { return e.hub.snap().Now }

func (e *env) nowKey() string {
	if n := e.nowPlaying(); n != nil {
		return n.Track.SourceID
	}
	return ""
}

// finish ends the current track (started then ended) and returns its key.
func (e *env) finish() string {
	e.t.Helper()
	n := e.nowPlaying()
	if n == nil {
		e.t.Fatal("nothing playing")
	}
	e.must(PlayerStarted{PlayID: n.PlayID})
	e.must(PlayerEnded{PlayID: n.PlayID})
	return n.Track.SourceID
}

func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	os.Exit(m.Run())
}
