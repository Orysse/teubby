package room

import (
	"reflect"
	"testing"
)

func lens(m map[string]int) func(string) int { return func(s string) int { return m[s] } }

// playOrder runs Next until all queues are empty.
func playOrder(list []string, q map[string]int) []string {
	var out []string
	for {
		sub, nl, ok := Next(list, lens(q))
		if !ok {
			return out
		}
		q[sub]--
		out, list = append(out, sub), nl
	}
}

func TestRotationReference(t *testing.T) {
	got := playOrder([]string{"A", "B", "C"}, map[string]int{"A": 2, "B": 1})
	if want := []string{"A", "B", "A"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestRotationNewcomerEndOfRound(t *testing.T) {
	// CUJ 1: Bob was just served and is last; Alice joins before him.
	list := Insert([]string{"Chloe", "Bob"}, "Alice", "Bob")
	if want := []string{"Chloe", "Alice", "Bob"}; !reflect.DeepEqual(list, want) {
		t.Fatalf("got %v", list)
	}
	if got := playOrder(list, map[string]int{"Chloe": 1, "Alice": 1, "Bob": 1}); !reflect.DeepEqual(got, list) {
		t.Fatalf("order %v", got)
	}
}

func TestRotationOwnerLeavesDuringTrack(t *testing.T) {
	q := map[string]int{"A": 2, "B": 1, "C": 1}
	sub, list, _ := Next([]string{"A", "B", "C"}, lens(q)) // A plays, list = B, C, A
	q[sub]--
	list = Remove(list, "A") // A leaves during their track
	if got := playOrder(list, q); !reflect.DeepEqual(got, []string{"B", "C"}) {
		t.Fatalf("got %v", got)
	}
}

func TestRotationLastServedLeaves(t *testing.T) {
	q := map[string]int{"A": 1, "B": 2}
	_, list, _ := Next([]string{"A", "B"}, lens(q)) // A plays its last item, leaves the list
	q["A"] = 0
	sub, list, _ := Next(list, lens(q))
	q[sub]--
	if sub != "B" || !reflect.DeepEqual(list, []string{"B"}) {
		t.Fatalf("sub=%s list=%v", sub, list)
	}
	// B, last served, leaves during their track: next comes from the head (empty here).
	if _, _, ok := Next(Remove(list, "B"), lens(q)); ok {
		t.Fatal("expected idle")
	}
}

func TestRotationSingleAndEmpty(t *testing.T) {
	if got := playOrder([]string{"A"}, map[string]int{"A": 3}); !reflect.DeepEqual(got, []string{"A", "A", "A"}) {
		t.Fatalf("got %v", got)
	}
	if _, l, ok := Next(nil, lens(nil)); ok || l != nil {
		t.Fatal("empty list must give nothing")
	}
	if got := Insert(nil, "A", ""); !reflect.DeepEqual(got, []string{"A"}) {
		t.Fatalf("got %v", got)
	}
}

func TestNextDoesNotMutate(t *testing.T) {
	list := []string{"A", "B"}
	Next(list, lens(map[string]int{"A": 1, "B": 1}))
	if !reflect.DeepEqual(list, []string{"A", "B"}) {
		t.Fatalf("mutated: %v", list)
	}
}

func TestRotationInsertWaitingMember(t *testing.T) {
	// Lucas is waiting (not served this round); Abel's track is playing and Abel
	// re-joins: Abel goes after Lucas, not before.
	if got := Insert([]string{"Lucas"}, "Abel", "Abel"); !reflect.DeepEqual(got, []string{"Lucas", "Abel"}) {
		t.Fatalf("got %v", got)
	}
	// Someone else's track is playing and its owner is not last: append.
	if got := Insert([]string{"Lucas"}, "Abel", "Chloe"); !reflect.DeepEqual(got, []string{"Lucas", "Abel"}) {
		t.Fatalf("got %v", got)
	}
}
