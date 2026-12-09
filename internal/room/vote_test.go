package room

import (
	"errors"
	"testing"
)

func TestThreshold(t *testing.T) {
	for n, want := range map[int]int{0: 1, 1: 1, 2: 2, 3: 2, 4: 3, 5: 3, 8: 5} {
		if got := Threshold(n); got != want {
			t.Errorf("Threshold(%d) = %d, want %d", n, got, want)
		}
	}
}

// voteEnv starts a play owned by A (who keeps a second track queued) with
// each of others in the rotation with one track.
func voteEnv(t *testing.T, others ...string) (*env, string) {
	e := newEnv(t)
	e.add("A", "a1", "a2")
	for _, s := range others {
		e.add(s, "x"+s)
	}
	e.playerUp()
	n := e.nowPlaying()
	if n == nil || n.Owner != "A" {
		t.Fatalf("now = %+v", n)
	}
	return e, n.PlayID
}

func TestVoteStrictMajority(t *testing.T) {
	for _, c := range []struct {
		others []string
		need   int
	}{{[]string{"B"}, 1}, {[]string{"B", "C", "D"}, 2}, {[]string{"B", "C", "D", "E"}, 3}} {
		e, play := voteEnv(t, c.others...)
		if thr := e.hub.snap().VoteThreshold; thr != c.need {
			t.Fatalf("%d eligible: threshold %d, want %d", len(c.others), thr, c.need)
		}
		for i, s := range c.others[:c.need] {
			e.must(VoteSkip{Sub: s, PlayID: play})
			skipped := e.nowPlaying() == nil || e.nowPlaying().PlayID != play
			if skipped != (i == c.need-1) {
				t.Fatalf("%d eligible, %d votes: skipped=%v", len(c.others), i+1, skipped)
			}
		}
		if o := e.hub.ordersCopy(); o[len(o)-2].Type != "stop" || o[len(o)-2].PlayID != play {
			t.Fatalf("orders %+v", o)
		}
		if v := e.hub.snap().Voters; len(v) != 0 {
			t.Fatalf("votes not reset: %v", v)
		}
	}
}

func TestVoteNotAllowed(t *testing.T) {
	e, play := voteEnv(t, "B", "C")
	e.connect("H") // present but not in the rotation
	for _, s := range []string{"A", "H"} {
		if err := e.do(VoteSkip{Sub: s, PlayID: play}); !errors.Is(err, ErrVoteNotAllowed) {
			t.Fatalf("%s vote: %v", s, err)
		}
	}
	if err := e.do(VoteSkip{Sub: "B", PlayID: "stale"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stale vote: %v", err)
	}
	// Nobody else in the rotation: nobody can vote.
	e2, play2 := voteEnv(t)
	if err := e2.do(VoteSkip{Sub: "B", PlayID: play2}); !errors.Is(err, ErrVoteNotAllowed) {
		t.Fatalf("empty rotation vote: %v", err)
	}
}

func TestVoteAdminNotOwner(t *testing.T) {
	e, play := voteEnv(t, "admin", "B", "C")
	e.must(VoteSkip{Sub: "admin", PlayID: play})
	if v := e.hub.snap().Voters; len(v) != 1 || v[0] != "admin" {
		t.Fatalf("voters %v", v)
	}
}

func TestUnvote(t *testing.T) {
	e, play := voteEnv(t, "B", "C", "D")
	e.must(VoteSkip{Sub: "B", PlayID: play})
	e.must(UnvoteSkip{Sub: "B", PlayID: play})
	e.must(VoteSkip{Sub: "C", PlayID: play})
	if s := e.hub.snap(); len(s.Voters) != 1 || s.Voters[0] != "C" || s.Now.PlayID != play {
		t.Fatalf("voters %v", s.Voters)
	}
}

func TestVoterLeavingRotationDropsVote(t *testing.T) {
	e, play := voteEnv(t, "B", "C", "D", "E") // 4 eligible: threshold 3
	e.must(VoteSkip{Sub: "B", PlayID: play})
	e.must(VoteSkip{Sub: "C", PlayID: play})
	e.must(Leave{Sub: "C"}) // 3 eligible: threshold 2, count 1
	if s := e.hub.snap(); len(s.Voters) != 1 || s.VoteThreshold != 2 || s.Now.PlayID != play {
		t.Fatalf("voters=%v thr=%d", s.Voters, s.VoteThreshold)
	}
	e.add("C", "c2") // back in the rotation: the old vote stays gone
	if s := e.hub.snap(); len(s.Voters) != 1 || s.VoteThreshold != 3 {
		t.Fatalf("voters=%v thr=%d", s.Voters, s.VoteThreshold)
	}
}

func TestThresholdDropTriggersSkip(t *testing.T) {
	e, play := voteEnv(t, "B", "C", "D", "E") // threshold 3
	e.must(VoteSkip{Sub: "B", PlayID: play})
	e.must(VoteSkip{Sub: "C", PlayID: play})
	e.must(Leave{Sub: "D"}) // 3 eligible: threshold 2, count 2
	if n := e.nowPlaying(); n == nil || n.PlayID == play {
		t.Fatalf("lower threshold did not skip, now %+v", n)
	}
}

func TestPresenceExpiryDropsVoter(t *testing.T) {
	e, play := voteEnv(t, "B", "C", "D", "E")
	e.connect("B")
	e.must(VoteSkip{Sub: "B", PlayID: play})
	e.must(ClientDisconnected{Sub: "B"})
	e.clock.Add(e.cfg.PresenceGrace + 1)
	e.must(Tick{})
	if s := e.hub.snap(); len(s.Voters) != 0 || s.VoteThreshold != 2 {
		t.Fatalf("voters=%v thr=%d", s.Voters, s.VoteThreshold)
	}
}
