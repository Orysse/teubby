package room

import (
	"errors"
	"testing"
)

func TestThreshold(t *testing.T) {
	for _, c := range []struct {
		n, want int
		ok      bool
	}{{1, 2, false}, {2, 2, true}, {3, 2, true}, {7, 4, true}, {8, 4, true}, {10, 5, true}} {
		got, ok := Threshold(c.n, 0.5, 2)
		if got != c.want || ok != c.ok {
			t.Errorf("Threshold(%d) = %d,%v want %d,%v", c.n, got, ok, c.want, c.ok)
		}
	}
}

// CUJ 2: 8 present, owner D, 4 others vote: skipped.
func TestVoteCUJ2(t *testing.T) {
	e := newEnv(t)
	e.connect("A", "B", "C", "D", "E", "F", "G", "H")
	e.add("A", "a1") // rotation [A], then D joins before the last: [D, A]
	e.add("D", "d1")
	e.playerUp()
	n := e.nowPlaying()
	if n == nil || n.Owner != "D" {
		t.Fatalf("now = %+v", n)
	}
	if err := e.do(VoteSkip{Sub: "D", PlayID: n.PlayID}); !errors.Is(err, ErrVoteNotAllowed) {
		t.Fatalf("owner vote: %v", err)
	}
	for _, s := range []string{"A", "B", "C"} {
		e.must(VoteSkip{Sub: s, PlayID: n.PlayID})
	}
	if s := e.hub.snap(); s.VoteThreshold != 4 || len(s.Voters) != 3 || s.Now.PlayID != n.PlayID {
		t.Fatalf("thr=%d voters=%v", s.VoteThreshold, s.Voters)
	}
	e.must(VoteSkip{Sub: "E", PlayID: n.PlayID})
	if e.nowKey() != "a1" {
		t.Fatalf("not skipped, now %s", e.nowKey())
	}
	if o := e.hub.ordersCopy(); o[len(o)-2].Type != "stop" || o[len(o)-2].PlayID != n.PlayID {
		t.Fatalf("orders %+v", o)
	}
	if v := e.hub.snap().Voters; len(v) != 0 {
		t.Fatalf("votes not reset: %v", v)
	}
}

func TestVoteStaleAndUnvote(t *testing.T) {
	e := newEnv(t)
	e.connect("A", "B", "C", "D")
	e.add("A", "a1")
	e.playerUp()
	n := e.nowPlaying()
	if err := e.do(VoteSkip{Sub: "B", PlayID: "stale"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stale vote: %v", err)
	}
	e.must(VoteSkip{Sub: "B", PlayID: n.PlayID})
	e.must(UnvoteSkip{Sub: "B", PlayID: n.PlayID})
	e.must(VoteSkip{Sub: "C", PlayID: n.PlayID})
	if v := e.hub.snap().Voters; len(v) != 1 || v[0] != "C" {
		t.Fatalf("voters %v", v)
	}
}

func TestVoteNotEnoughPeople(t *testing.T) {
	e := newEnv(t)
	e.connect("A", "B")
	e.add("A", "a1")
	e.playerUp()
	if err := e.do(VoteSkip{Sub: "B", PlayID: e.nowPlaying().PlayID}); !errors.Is(err, ErrVoteNotAllowed) {
		t.Fatalf("1 present non-owner: %v", err)
	}
}

func TestVoterLeavingNotCounted(t *testing.T) {
	e := newEnv(t)
	e.connect("A", "B", "C", "D", "E", "F", "G") // 6 non-owners: threshold 3
	e.add("A", "a1", "a2")
	e.playerUp()
	n := e.nowPlaying()
	e.must(VoteSkip{Sub: "B", PlayID: n.PlayID})
	e.must(VoteSkip{Sub: "C", PlayID: n.PlayID})
	e.must(ClientDisconnected{Sub: "C"}) // 5 non-owners, threshold 3, count 1
	if s := e.hub.snap(); len(s.Voters) != 1 || s.VoteThreshold != 3 || s.Now.PlayID != n.PlayID {
		t.Fatalf("voters=%v thr=%d", s.Voters, s.VoteThreshold)
	}
}

func TestThresholdDropTriggersSkip(t *testing.T) {
	e := newEnv(t)
	e.connect("A", "B", "C", "D", "E", "F", "G") // owner A, 6 others: threshold 3
	e.add("B", "b1")
	e.add("A", "a1") // [A, B]: A plays first
	e.playerUp()
	n := e.nowPlaying()
	e.must(VoteSkip{Sub: "B", PlayID: n.PlayID})
	e.must(VoteSkip{Sub: "C", PlayID: n.PlayID})
	for _, s := range []string{"D", "E"} { // 4 others: threshold 2, count 2
		e.must(ClientDisconnected{Sub: s})
	}
	if e.nowKey() != "b1" {
		t.Fatalf("lower threshold did not skip, now %s", e.nowKey())
	}
}
