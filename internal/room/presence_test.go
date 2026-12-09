package room

import (
	"testing"
	"time"
)

func TestPresenceReconnectKeepsPlace(t *testing.T) {
	e := newEnv(t)
	e.connect("A")
	e.add("A", "a1")
	e.must(ClientDisconnected{Sub: "A"})
	e.clock.Add(140 * time.Second)
	e.must(Tick{})
	e.connect("A")
	e.clock.Add(time.Hour)
	e.must(Tick{})
	if s := e.hub.snap(); len(s.Rotation) != 1 || len(s.Queues["A"]) != 1 {
		t.Fatalf("lost place: %+v", s.Rotation)
	}
}

func TestPresenceGraceExpires(t *testing.T) {
	e := newEnv(t)
	e.connect("A", "B")
	e.add("A", "a1", "a2", "a3")
	e.add("B", "b1") // [A, B]: arrival order while nothing plays
	e.playerUp()     // A's a1 plays
	if e.nowKey() != "a1" {
		t.Fatalf("now %s", e.nowKey())
	}
	e.must(PlayerStarted{PlayID: e.nowPlaying().PlayID})
	e.must(ClientDisconnected{Sub: "A"})
	e.clock.Add(150 * time.Second)
	e.must(Tick{})
	s := e.hub.snap()
	if len(s.Queues["A"]) != 0 || len(s.Rotation) != 1 || s.Rotation[0].Sub != "B" {
		t.Fatalf("A not removed: %+v", s.Rotation)
	}
	if s.Now == nil || s.Now.Track.SourceID != "a1" {
		t.Fatal("current track must keep playing")
	}
	if len(e.room.pending["A"]) != 1 || e.room.pending["A"][0].Code != "queue_cleared" {
		t.Fatalf("pending = %+v", e.room.pending["A"])
	}
	e.connect("A")
	if !e.hub.hasNotice("A", "queue_cleared") {
		t.Fatal("pending notice not delivered on reconnect")
	}
}

func TestPresenceMultipleTabs(t *testing.T) {
	e := newEnv(t)
	e.connect("A", "A")
	e.add("A", "a1")
	e.must(ClientDisconnected{Sub: "A"})
	e.clock.Add(time.Hour)
	e.must(Tick{})
	if s := e.hub.snap(); len(s.Rotation) != 1 {
		t.Fatal("removed while a tab is still open")
	}
}

func TestPresenceRestartResetsGrace(t *testing.T) {
	e := newEnv(t)
	e.connect("A")
	e.add("A", "a1")
	e.must(ClientDisconnected{Sub: "A"})
	e.clock.Add(100 * time.Second)
	e.start() // server restart: A gets a full grace from now
	e.clock.Add(140 * time.Second)
	e.must(Tick{})
	if len(e.hub.snap().Rotation) != 1 {
		t.Fatal("removed before a full grace after restart")
	}
	e.clock.Add(10 * time.Second)
	e.must(Tick{})
	if len(e.hub.snap().Rotation) != 0 {
		t.Fatal("not removed after grace")
	}
}
