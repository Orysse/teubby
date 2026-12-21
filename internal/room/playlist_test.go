package room

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
)

// order returns sub's queue (source ids) in memory and in the database.
func (e *env) order(sub string) (mem, db string) {
	e.t.Helper()
	var m, d []string
	for _, it := range e.hub.snap().Queues[sub] {
		m = append(m, it.Track.SourceID)
	}
	q, err := e.st.QueueOf(context.Background(), 1, sub)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, it := range q {
		d = append(d, it.Track.SourceID)
	}
	return fmt.Sprint(m), fmt.Sprint(d)
}

func (e *env) rotation() string {
	var got []string
	for _, m := range e.hub.snap().Rotation {
		got = append(got, m.Sub)
	}
	return fmt.Sprint(got)
}

// folder creates a folder of sub holding keys and returns its id.
func (e *env) folder(sub string, keys ...string) int64 {
	e.t.Helper()
	ctx := context.Background()
	e.folders++
	id, err := e.st.CreateFolder(ctx, sub, fmt.Sprint("f", e.folders), 20, 1)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, k := range keys {
		if err := e.st.UpsertTrack(ctx, track(k)); err != nil {
			e.t.Fatal(err)
		}
		if err := e.st.AddFolderItem(ctx, sub, id, "yt:"+k, 200, 1); err != nil {
			e.t.Fatal(err)
		}
	}
	return id
}

func TestMoveItemToEdgesThenMiddle(t *testing.T) {
	e := newEnv(t)
	e.connect("A")
	e.add("A", "a1", "a2", "a3", "a4", "a5")
	q := e.hub.snap().Queues["A"]
	e.must(MoveItem{Sub: "A", ItemID: q[4].ID, Index: 0})  // top: a5 a1 a2 a3 a4
	e.must(MoveItem{Sub: "A", ItemID: q[3].ID, Index: 0})  // top again, below 0: a4 a5 a1 a2 a3
	e.must(MoveItem{Sub: "A", ItemID: q[0].ID, Index: 99}) // bottom: a4 a5 a2 a3 a1
	e.must(MoveItem{Sub: "A", ItemID: q[2].ID, Index: 1})  // middle, renumbers: a4 a3 a5 a2 a1
	if mem, db := e.order("A"); mem != "[a4 a3 a5 a2 a1]" || db != mem {
		t.Fatalf("order mem %s db %s", mem, db)
	}
}

func TestShuffleQueue(t *testing.T) {
	e := newEnv(t)
	e.connect("A")
	keys := make([]string, 20)
	for i := range keys {
		keys[i] = fmt.Sprintf("a%02d", i)
	}
	e.add("A", keys...)
	e.must(ShuffleQueue{Sub: "A"})
	mem, db := e.order("A")
	if mem != db {
		t.Fatalf("mem %s != db %s", mem, db)
	}
	if mem == fmt.Sprint(keys) {
		t.Fatal("not shuffled (1 chance in 20!)")
	}
	var got []string
	for _, it := range e.hub.snap().Queues["A"] {
		got = append(got, it.Track.SourceID)
	}
	slices.Sort(got)
	if fmt.Sprint(got) != fmt.Sprint(keys) {
		t.Fatalf("items changed: %v", got)
	}
}

func TestClearQueue(t *testing.T) {
	e := newEnv(t)
	e.connect("A", "B")
	e.add("A", "a1", "a2")
	e.add("B", "b1")
	e.must(ClearQueue{Sub: "A"})
	if mem, db := e.order("A"); mem != "[]" || db != "[]" {
		t.Fatalf("A's queue mem %s db %s", mem, db)
	}
	if got := e.rotation(); got != "[B]" {
		t.Fatalf("rotation %s, want [B]", got)
	}
	// With an active playlist, clearing keeps A in the rotation.
	e.must(SetPlaylist{Sub: "A", Name: "name-A", FolderID: e.folder("A", "p1")})
	e.add("A", "a3")
	e.must(ClearQueue{Sub: "A"})
	if got := e.rotation(); got != "[B A]" {
		t.Fatalf("rotation %s, want [B A]", got)
	}
}

func TestPlaylistLoopsAfterQueue(t *testing.T) {
	e := newEnv(t)
	e.connect("A", "B")
	if err := e.do(SetPlaylist{Sub: "A", Name: "name-A", FolderID: e.folder("A")}); !errors.Is(err, ErrEmptyPlaylist) {
		t.Fatalf("empty folder: %v", err)
	}
	e.must(SetPlaylist{Sub: "A", Name: "name-A", FolderID: e.folder("A", "p1", "p2")})
	if r := e.hub.snap().Rotation; len(r) != 1 || r[0].Sub != "A" {
		t.Fatalf("rotation %v", r)
	}
	if n := e.hub.snap().Playlists["A"].Next; n == nil || n.SourceID != "p1" {
		t.Fatalf("next %v, want p1", n)
	}
	e.add("A", "a1")
	e.add("B", "b1", "b2")
	e.playerUp()
	var got []string
	for range 6 {
		got = append(got, e.finish())
	}
	// A's queue first, then the playlist, looping; B takes turns until empty.
	if want := "[a1 b1 p1 b2 p2 p1]"; fmt.Sprint(got) != want {
		t.Fatalf("played %v, want %s", got, want)
	}

	// The cursor survives a restart: p2 comes next.
	e.start()
	e.playerUp()
	if e.nowKey() != "p2" {
		t.Fatalf("after restart %q, want p2", e.nowKey())
	}
}

func TestPlaylistStops(t *testing.T) {
	e := newEnv(t)
	e.connect("A")
	fid := e.folder("A", "p1")
	e.must(SetPlaylist{Sub: "A", Name: "name-A", FolderID: fid})
	e.must(SetPlaylist{Sub: "A"}) // deactivate
	if _, ok := e.hub.snap().Playlists["A"]; ok || e.rotation() != "[]" {
		t.Fatalf("still active, rotation %s", e.rotation())
	}

	// A folder emptied meanwhile stops at A's turn, with a notice.
	e.must(SetPlaylist{Sub: "A", Name: "name-A", FolderID: fid})
	fs, _ := e.st.Folders(context.Background(), "A")
	if err := e.st.RemoveFolderItem(context.Background(), "A", fid, fs[0].Items[0].ID); err != nil {
		t.Fatal(err)
	}
	e.playerUp()
	if e.nowPlaying() != nil || !e.hub.hasNotice("A", "playlist_empty") || e.rotation() != "[]" {
		t.Fatalf("playing %q, rotation %s", e.nowKey(), e.rotation())
	}

	// A deleted folder stops it; another folder id does nothing.
	fid = e.folder("A", "p2")
	e.must(SetPlaylist{Sub: "A", Name: "name-A", FolderID: fid})
	e.finish()
	e.must(FolderDeleted{Sub: "A", FolderID: fid + 1})
	if _, ok := e.hub.snap().Playlists["A"]; !ok {
		t.Fatal("stopped by another folder")
	}
	e.must(FolderDeleted{Sub: "A", FolderID: fid})
	if _, ok := e.hub.snap().Playlists["A"]; ok {
		t.Fatal("still active after its folder was deleted")
	}

	// Leaving stops it too.
	e.must(SetPlaylist{Sub: "A", Name: "name-A", FolderID: e.folder("A", "p3")})
	e.must(Leave{Sub: "A"})
	if pls, _ := e.st.ActivePlaylists(context.Background(), 1); len(pls) != 0 {
		t.Fatalf("leave kept %v", pls)
	}
}
