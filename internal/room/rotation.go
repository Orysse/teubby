package room

// Next returns the first member with a non-empty queue. That member moves to
// the end of the list, or leaves it if this was their last item. A negative
// length is an endless queue (an active playlist): that member always stays.
// Pure: list is never modified.
func Next(list []string, queueLen func(string) int) (sub string, newList []string, ok bool) {
	for i, s := range list {
		n := queueLen(s)
		if n == 0 {
			continue
		}
		newList = append(append([]string{}, list[:i]...), list[i+1:]...)
		if n != 1 {
			newList = append(newList, s)
		}
		return s, newList, true
	}
	return "", list, false
}

// Insert adds sub at the end of the current round. Next keeps the member just
// served (current, the owner of the playing track) at the end of the list, so a
// newcomer goes just before them; otherwise everyone left is still waiting for
// their turn this round and the newcomer goes last. current re-joining goes last.
func Insert(list []string, sub, current string) []string {
	if n := len(list); n > 0 && sub != current && list[n-1] == current {
		return append(append(append([]string{}, list[:n-1]...), sub), current)
	}
	return append(append([]string{}, list...), sub)
}

func Remove(list []string, sub string) []string {
	out := make([]string, 0, len(list))
	for _, s := range list {
		if s != sub {
			out = append(out, s)
		}
	}
	return out
}

func contains(list []string, sub string) bool {
	for _, s := range list {
		if s == sub {
			return true
		}
	}
	return false
}
