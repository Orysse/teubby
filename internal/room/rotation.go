package room

// Next returns the first member with a non-empty queue. That member moves to
// the end of the list, or leaves it if this was their last item.
// Pure: list is never modified.
func Next(list []string, queueLen func(string) int) (sub string, newList []string, ok bool) {
	for i, s := range list {
		n := queueLen(s)
		if n == 0 {
			continue
		}
		newList = append(append([]string{}, list[:i]...), list[i+1:]...)
		if n > 1 {
			newList = append(newList, s)
		}
		return s, newList, true
	}
	return "", list, false
}

// Insert places sub just before the last member (the one just served), so a
// newcomer joins at the end of the current round.
func Insert(list []string, sub string) []string {
	if len(list) == 0 {
		return []string{sub}
	}
	out := append([]string{}, list[:len(list)-1]...)
	return append(out, sub, list[len(list)-1])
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
