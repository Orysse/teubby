package main

import (
	"context"
	"path/filepath"
	"testing"

	"teubby/internal/store"
)

func TestPlayerCreateRoom(t *testing.T) {
	ctx := context.Background()
	db := filepath.Join(t.TempDir(), "t.db")
	t.Setenv("TEUBBY_DB_PATH", db)
	st, err := store.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateRoom(ctx, "bb", "B", 1); err != nil {
		t.Fatal(err)
	}
	st.Close()
	for _, args := range [][]string{{"player", "create", "k1"}, {"player", "create", "k2", "--room", "bb"}, {"player", "list"}, {"room", "list"}} {
		if err := run(ctx, args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	for _, args := range [][]string{{"player", "create", "k3", "--room", "nope"}, {"player", "create", "k3", "--rom", "bb"}, {"player", "create", "k3", "--room"}} {
		if err := run(ctx, args); err == nil {
			t.Fatalf("%v accepted", args)
		}
	}
	st, err = store.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ps, err := st.ListPlayers(ctx)
	if err != nil || len(ps) != 2 || ps[0].RoomSlug != "default" || ps[1].RoomSlug != "bb" {
		t.Fatalf("%+v %v", ps, err)
	}
}
