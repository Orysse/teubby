package room

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestReferenceOrderEndToEnd(t *testing.T) {
	e := newEnv(t)
	e.connect("A", "B", "C")
	e.add("B", "b1")
	e.add("A", "a1", "a2") // nothing plays yet: arrival order [B, A]
	e.playerUp()
	var got []string
	for e.nowPlaying() != nil {
		got = append(got, e.finish())
	}
	if want := "b1 a1 a2"; join(got) != want {
		t.Fatalf("order %q want %q", join(got), want)
	}
}

func join(s []string) string {
	out := ""
	for i, x := range s {
		if i > 0 {
			out += " "
		}
		out += x
	}
	return out
}

func TestDuplicateOrStaleEndedIgnored(t *testing.T) {
	e := newEnv(t)
	e.connect("A")
	e.add("A", "a1", "a2", "a3")
	e.playerUp()
	first := e.nowPlaying().PlayID
	e.finish()
	e.must(PlayerEnded{PlayID: first})   // duplicate
	e.must(PlayerEnded{PlayID: "bogus"}) // wrong play_id
	if e.nowKey() != "a2" {
		t.Fatalf("now %s", e.nowKey())
	}
}

func TestTimeoutRequeuesWithoutBreaker(t *testing.T) {
	e := newEnv(t)
	e.connect("A", "B")
	e.add("A", "a1")
	e.add("B", "b1") // [A, B]
	e.playerUp()
	n := e.nowPlaying() // a1, A left the rotation (last item)
	e.clock.Add(45 * time.Second)
	e.must(Tick{})
	s := e.hub.snap()
	if s.Failures != 0 {
		t.Fatalf("timeout counted for breaker: %d", s.Failures)
	}
	if s.Now == nil || s.Now.Track.SourceID != "a1" || s.Now.PlayID == n.PlayID {
		t.Fatalf("a1 not replayed with a new play_id: %+v", s.Now)
	}
	if o := e.hub.ordersCopy(); o[len(o)-2].Type != "stop" || o[len(o)-2].PlayID != n.PlayID {
		t.Fatalf("no stop for timed out play: %+v", o)
	}
	q, _ := e.st.QueueOf(context.Background(), 1, "A")
	if len(q) != 0 {
		t.Fatalf("db queue %+v", q)
	}
}

func TestBreakerPausesRoom(t *testing.T) {
	e := newEnv(t)
	e.connect("A", "admin")
	e.add("A", "a1", "a2", "a3", "a4")
	e.playerUp()
	for i := 0; i < 3; i++ {
		e.must(PlayerFailed{PlayID: e.nowPlaying().PlayID, Code: "150"})
	}
	s := e.hub.snap()
	if !s.Paused || s.Now != nil || s.Failures != 3 {
		t.Fatalf("paused=%v now=%v failures=%d", s.Paused, s.Now, s.Failures)
	}
	if !e.hub.hasNotice("", "breaker_tripped") || !e.hub.hasNotice("A", "track_failed") {
		t.Fatal("missing notices")
	}
	if err := e.do(AdminResume{CanManage: false}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("non-admin resume: %v", err)
	}
	e.must(AdminResume{CanManage: true})
	if e.nowKey() != "a4" {
		t.Fatalf("not resumed: %s", e.nowKey())
	}
}

func TestPauseLetsCurrentFinish(t *testing.T) {
	e := newEnv(t)
	e.connect("A")
	e.add("A", "a1", "a2")
	e.playerUp()
	e.must(AdminPause{CanManage: true})
	if e.nowKey() != "a1" {
		t.Fatal("pause stopped the current track")
	}
	e.finish()
	if e.nowPlaying() != nil {
		t.Fatal("next track started while paused")
	}
	e.add("A", "a3") // queues stay editable
	if q := e.hub.snap().Queues["A"]; len(q) != 2 {
		t.Fatalf("queue %+v", q)
	}
}

func TestSkipRights(t *testing.T) {
	e := newEnv(t)
	e.connect("A", "B")
	e.add("A", "a1", "a2")
	e.playerUp()
	n := e.nowPlaying()
	if err := e.do(Skip{Sub: "B", PlayID: n.PlayID}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("stranger skip: %v", err)
	}
	// An admin removed from the config: the hub now computes IsAdmin=false.
	if err := e.do(Skip{Sub: "admin", CanManage: false, PlayID: n.PlayID}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("ex-admin skip: %v", err)
	}
	e.must(Skip{Sub: "admin", CanManage: true, PlayID: n.PlayID})
	e.must(Skip{Sub: "A", PlayID: e.nowPlaying().PlayID})
	if e.nowPlaying() != nil {
		t.Fatal("owner skip failed")
	}
}

func TestRemoveItemRights(t *testing.T) {
	e := newEnv(t)
	e.connect("A", "B")
	e.add("A", "a1")
	id := e.hub.snap().Queues["A"][0].ID
	if err := e.do(RemoveItem{Sub: "B", ItemID: id}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("remove other's item: %v", err)
	}
	e.must(RemoveItem{Sub: "A", ItemID: id})
	if s := e.hub.snap(); len(s.Rotation) != 0 {
		t.Fatalf("empty queue still in rotation: %+v", s.Rotation)
	}
	if err := e.do(RemoveItem{Sub: "A", ItemID: id}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("remove twice: %v", err)
	}
}

func TestMoveItem(t *testing.T) {
	e := newEnv(t)
	e.connect("A", "B")
	e.add("A", "a1", "a2", "a3")
	ids := func() (mem, db []string) {
		for _, it := range e.hub.snap().Queues["A"] {
			mem = append(mem, it.Track.SourceID)
		}
		q, _ := e.st.QueueOf(context.Background(), 1, "A")
		for _, it := range q {
			db = append(db, it.Track.SourceID)
		}
		return
	}
	q := e.hub.snap().Queues["A"]
	if err := e.do(MoveItem{Sub: "B", ItemID: q[2].ID, Index: 0}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("move other's item: %v", err)
	}
	e.must(MoveItem{Sub: "A", ItemID: q[2].ID, Index: 0})
	e.must(MoveItem{Sub: "A", ItemID: q[0].ID, Index: 99}) // clamped to the end
	mem, db := ids()
	if want := "[a3 a2 a1]"; fmt.Sprint(mem) != want || fmt.Sprint(db) != want {
		t.Fatalf("order mem %v db %v, want %s", mem, db, want)
	}
}

func TestMoveMember(t *testing.T) {
	e := newEnv(t)
	e.connect("A", "B", "C")
	e.add("A", "a1")
	e.add("B", "b1")
	e.add("C", "c1") // nothing plays: rotation [A B C]
	if err := e.do(MoveMember{Member: "C", Index: 0}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("non-manager move: %v", err)
	}
	e.must(MoveMember{CanManage: true, Member: "C", Index: 0})
	var got []string
	for _, m := range e.hub.snap().Rotation {
		got = append(got, m.Sub)
	}
	db, _ := e.st.Rotation(context.Background(), 1)
	if fmt.Sprint(got) != "[C A B]" || fmt.Sprint(db) != "[C A B]" {
		t.Fatalf("rotation mem %v db %v", got, db)
	}
}

func TestQueueFull(t *testing.T) {
	e := newEnv(t)
	e.cfg.MaxQueue = 2
	e.start()
	e.add("A", "a1", "a2")
	if err := e.do(AddItem{Sub: "A", Track: track("a3")}); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("err %v", err)
	}
}

func TestHelloReconciliation(t *testing.T) {
	e := newEnv(t)
	e.connect("A")
	e.add("A", "a1", "a2", "a3")
	e.playerUp()
	n := e.nowPlaying()
	e.must(PlayerStarted{PlayID: n.PlayID})
	e.must(PlayerProgress{PlayID: n.PlayID, PositionS: 42})

	// same play_id, playing: nothing
	before := e.hub.nOrders()
	e.must(PlayerHello{PlayID: n.PlayID, Status: "playing"})
	if e.hub.nOrders() != before || e.nowPlaying().PlayID != n.PlayID {
		t.Fatal("hello playing must do nothing")
	}
	// stale play_id while a track is current: replay it from the last position
	e.must(PlayerHello{PlayID: "old", Status: "playing"})
	if o := e.hub.lastOrder(); o.Type != "play" || o.PlayID != n.PlayID || o.StartS != 42 {
		t.Fatalf("order %+v", o)
	}
	// no play_id (reloaded tab): same
	e.must(PlayerHello{Status: "idle"})
	if o := e.hub.lastOrder(); o.Type != "play" || o.PlayID != n.PlayID {
		t.Fatalf("order %+v", o)
	}
	// same play_id, ended: close and play next
	e.must(PlayerHello{PlayID: n.PlayID, Status: "ended"})
	if e.nowKey() != "a2" {
		t.Fatalf("now %s", e.nowKey())
	}
	// nothing current, empty queues: nothing
	e.must(Skip{Sub: "A", PlayID: e.nowPlaying().PlayID}) // a3
	e.must(Skip{Sub: "A", PlayID: e.nowPlaying().PlayID}) // idle
	before = e.hub.nOrders()
	e.must(PlayerHello{Status: "idle"})
	if e.hub.nOrders() != before || e.nowPlaying() != nil {
		t.Fatal("hello with empty queues must do nothing")
	}
	// nothing current, a non-empty queue: play next
	e.must(PlayerDisconnected{})
	e.add("A", "a4")
	e.must(PlayerConnected{})
	if e.nowPlaying() != nil {
		t.Fatal("must wait for hello")
	}
	e.must(PlayerHello{Status: "idle"})
	if e.nowKey() != "a4" {
		t.Fatalf("now %s", e.nowKey())
	}
}

func TestReloadAfterInterval(t *testing.T) {
	e := newEnv(t)
	e.connect("A")
	e.add("A", "a1", "a2")
	e.playerUp()
	e.clock.Add(4*time.Hour + time.Second)
	e.finish()
	if o := e.hub.lastOrder(); o.Type != "reload" || e.nowPlaying() != nil {
		t.Fatalf("order %+v", o)
	}
	e.must(PlayerHello{Status: "idle"})
	if e.nowKey() != "a2" {
		t.Fatalf("now %s", e.nowKey())
	}
}

func TestStallNotice(t *testing.T) {
	e := newEnv(t)
	e.connect("A")
	e.add("A", "a1")
	e.playerUp()
	n := e.nowPlaying()
	e.must(PlayerStarted{PlayID: n.PlayID})
	e.clock.Add(30 * time.Second)
	e.must(Tick{})
	if !e.hub.snap().PlayerStalled || !e.hub.hasNotice("", "player_stalled") {
		t.Fatal("not stalled")
	}
	e.must(PlayerProgress{PlayID: n.PlayID, PositionS: 35})
	if e.hub.snap().PlayerStalled {
		t.Fatal("progress did not clear stall")
	}
}

func TestDBFailureLeavesStateUnchanged(t *testing.T) {
	e := newEnv(t)
	e.connect("A")
	e.add("A", "a1")
	before := e.hub.snap()
	e.st.Close()
	if err := e.do(AddItem{Sub: "A", Track: track("a2")}); !errors.Is(err, ErrInternal) {
		t.Fatalf("err %v", err)
	}
	if err := e.do(Leave{Sub: "A"}); !errors.Is(err, ErrInternal) {
		t.Fatalf("err %v", err)
	}
	e.must(Tick{}) // publish current memory state
	after := e.hub.snap()
	if len(after.Queues["A"]) != len(before.Queues["A"]) || len(after.Rotation) != len(before.Rotation) {
		t.Fatalf("state changed: %+v -> %+v", before.Queues, after.Queues)
	}
}

func TestBusy(t *testing.T) {
	e := newEnv(t)
	e.cancel()
	<-e.room.done
	r, err := New(context.Background(), e.cfg, e.st, e.hub, e.clock, 1)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < cap(r.cmds); i++ {
		r.cmds <- envelope{cmd: Tick{}}
	}
	if err := r.Do(context.Background(), Tick{}); !errors.Is(err, ErrBusy) {
		t.Fatalf("err %v", err)
	}
}

func TestRestartKeepsCurrentTrack(t *testing.T) {
	e := newEnv(t)
	e.connect("A")
	e.add("A", "a1", "a2")
	e.playerUp()
	n := e.nowPlaying()
	e.start()
	e.must(PlayerConnected{})
	e.must(PlayerHello{PlayID: n.PlayID, Status: "playing"})
	if e.nowPlaying() == nil || e.nowPlaying().PlayID != n.PlayID || e.hub.nOrders() != 0 {
		t.Fatalf("restart lost or replayed the current track")
	}
}

func TestProgressWithoutStartedDisarmsTimeout(t *testing.T) {
	e := newEnv(t)
	e.connect("A")
	e.add("A", "a1", "a2")
	e.playerUp()
	n := e.nowPlaying()
	e.must(PlayerProgress{PlayID: n.PlayID, PositionS: 3}) // started was lost
	e.clock.Add(45 * time.Second)
	e.must(Tick{})
	if s := e.hub.snap(); s.Now == nil || s.Now.PlayID != n.PlayID {
		t.Fatalf("started track stopped by start timeout: %+v", s.Now)
	}
}

func TestHelloPlayingDisarmsTimeout(t *testing.T) {
	e := newEnv(t)
	e.connect("A")
	e.add("A", "a1", "a2")
	e.playerUp()
	n := e.nowPlaying()
	e.must(PlayerHello{PlayID: n.PlayID, Status: "playing"})
	e.clock.Add(45 * time.Second)
	e.must(Tick{})
	if s := e.hub.snap(); s.Now == nil || s.Now.PlayID != n.PlayID {
		t.Fatalf("started track stopped by start timeout: %+v", s.Now)
	}
}

func TestTimeoutAfterOwnerLeftDoesNotRequeue(t *testing.T) {
	e := newEnv(t)
	e.connect("A", "B")
	e.add("A", "a1", "a2")
	e.add("B", "b1")
	e.playerUp()
	e.must(Leave{Sub: "A"})
	e.clock.Add(45 * time.Second)
	e.must(Tick{})
	if k := e.nowKey(); k != "b1" {
		t.Fatalf("now %q, want b1", k)
	}
	for _, m := range e.hub.snap().Rotation {
		if m.Sub == "A" {
			t.Fatal("A back in rotation")
		}
	}
	if q, _ := e.st.QueueOf(context.Background(), 1, "A"); len(q) != 0 {
		t.Fatalf("db queue %+v", q)
	}
}

func TestTickRetriesStartNext(t *testing.T) {
	e := newEnv(t)
	e.connect("A")
	e.add("A", "a1") // player offline: nothing started
	e.must(PlayerConnected{})
	if e.nowKey() != "" {
		t.Fatal("started before hello")
	}
	e.must(Tick{})
	if e.nowKey() != "a1" {
		t.Fatalf("tick did not start next: %q", e.nowKey())
	}
}

func TestHelloMarksPlayerOnline(t *testing.T) {
	e := newEnv(t)
	e.must(PlayerHello{Status: "idle"}) // register raced past the unregister
	if !e.hub.snap().PlayerOnline {
		t.Fatal("player not online after hello")
	}
}

func TestRestartTimeoutRequeuesCurrent(t *testing.T) {
	e := newEnv(t)
	e.connect("A")
	e.add("A", "a1", "a2")
	e.playerUp()
	e.start() // restart: owner has no connection yet
	e.must(PlayerConnected{})
	e.clock.Add(45 * time.Second)
	e.must(Tick{})
	if e.nowKey() != "a1" {
		t.Fatalf("current track not requeued: now %q", e.nowKey())
	}
}

func TestPendingNoticesExpire(t *testing.T) {
	e := newEnv(t)
	e.connect("A", "B")
	e.add("A", "a1")
	e.must(ClientDisconnected{Sub: "A"})
	e.must(AdminClearQueue{CanManage: true, UserSub: "A"}) // A offline: notice is kept
	e.clock.Add(25 * time.Hour)
	e.must(Tick{})
	e.must(ClientConnected{Sub: "A", Name: "name-A"})
	if e.hub.hasNotice("A", "queue_cleared") {
		t.Fatal("stale pending notice delivered")
	}
}
