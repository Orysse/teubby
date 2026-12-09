package room

import "math"

// Votes holds skip votes for one play_id.
type Votes struct {
	PlayID string
	voters map[string]bool
}

func newVotes(playID string) Votes { return Votes{PlayID: playID, voters: map[string]bool{}} }

// Count returns how many voters are still present.
func (v Votes) Count(present func(string) bool) int {
	n := 0
	for s := range v.voters {
		if present(s) {
			n++
		}
	}
	return n
}

// Threshold returns max(min, ceil(ratio*n)); ok is false when n < min (no vote can pass).
func Threshold(n int, ratio float64, min int) (int, bool) {
	return max(min, int(math.Ceil(ratio*float64(n)))), n >= min
}
