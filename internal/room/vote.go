package room

import (
	"log/slog"
	"sort"
)

// Votes holds skip votes for one play_id.
type Votes struct {
	PlayID string
	voters map[string]bool
}

func newVotes(playID string) Votes { return Votes{PlayID: playID, voters: map[string]bool{}} }

// Threshold is a strict majority of the n eligible voters.
func Threshold(n int) int { return n/2 + 1 }

// eligible: a rotation member with a non-empty queue or an active playlist,
// other than the owner of the current track.
func (r *Room) eligible(sub string) bool {
	return r.p.cur != nil && sub != r.p.cur.Owner && r.turnLen(sub) != 0 && contains(r.rotation, sub)
}

func (r *Room) eligibleCount() int {
	n := 0
	for _, s := range r.rotation {
		if r.eligible(s) {
			n++
		}
	}
	return n
}

func (r *Room) vote(sub, playID string, on bool) error {
	cur := r.p.cur
	if cur == nil || playID != cur.PlayID {
		return ErrNotFound
	}
	if !on {
		delete(r.votes.voters, sub)
		return nil
	}
	if !r.eligible(sub) {
		return ErrVoteNotAllowed
	}
	r.votes.voters[sub] = true
	slog.Info("vote", "sub", sub, "play_id", playID)
	return nil
}

// checkVotes drops the votes of people no longer eligible, then skips the
// current track if the rest reach the threshold. exec calls it after every command.
func (r *Room) checkVotes() error {
	if r.p.cur == nil {
		return nil
	}
	for s := range r.votes.voters {
		if !r.eligible(s) {
			delete(r.votes.voters, s)
		}
	}
	if len(r.votes.voters) > 0 && len(r.votes.voters) >= Threshold(r.eligibleCount()) {
		return r.endCurrent("voted", true)
	}
	return nil
}

func (r *Room) sortedVoters() []string {
	out := make([]string, 0, len(r.votes.voters))
	for s := range r.votes.voters {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
