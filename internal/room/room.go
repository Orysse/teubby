// Package room owns the room state in a single goroutine: queues, rotation,
// votes, presence and the relation with the player.
package room

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"math/rand/v2"
	"slices"
	"time"

	"teubby/internal/config"
	"teubby/internal/store"
)

var (
	ErrBusy           = errors.New("busy")
	ErrQueueFull      = errors.New("queue full")
	ErrNotFound       = errors.New("not found")
	ErrForbidden      = errors.New("forbidden")
	ErrVoteNotAllowed = errors.New("vote not allowed")
	ErrEmptyPlaylist  = errors.New("empty playlist")
	ErrInternal       = errors.New("internal error")
)

type Clock interface{ Now() time.Time }

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

var RealClock Clock = realClock{}

type Notice struct{ Level, Code, Message string }

// PlayerOrder is sent to the player: Type is "play", "stop" or "reload".
type PlayerOrder struct {
	Type             string
	PlayID           string
	Source, SourceID string
	StartS           float64
	GainDB           *float64 // nd only
}

// Hub delivers room output. Implementations must not block.
type Hub interface {
	Publish(Snapshot)
	SendPlayer(PlayerOrder)
	Notify(sub string, n Notice)
	NotifyAdmins(n Notice)
	NotifyRoom(n Notice)
}

type Item struct {
	ID    int64
	Track store.Track
}

// Playlist is a member's active playlist: when their turn comes with an empty
// queue, its next track plays, and it loops. It keeps them in the rotation.
type Playlist struct {
	FolderID int64
	Next     *store.Track // upcoming track, for display (nil: unknown); never mutated
	lastPos  int64        // folder_items.position of the last track played
}

// Snapshot is the whole room state. Slices and maps are never mutated after publication.
type Snapshot struct {
	Now            *NowPlaying
	Rotation       []Member
	Queues         map[string][]Item
	Playlists      map[string]Playlist
	Names          map[string]string
	GraceRemaining map[string]time.Duration
	Voters         []string // eligible voters' subs
	VoteThreshold  int
	Paused         bool
	PlayerOnline   bool
	PlayerStalled  bool
	Failures       int
}

type NowPlaying struct {
	PlayID     string
	Track      store.Track
	Owner      string
	PositionS  float64
	PositionAt time.Time
}

type Member struct {
	Sub, Name string
	QueueLen  int
}

// Commands. Sub and the rights are filled by the hub, recomputed for every command:
// IsAdmin is a global admin, CanManage a global admin or a manager of this room.
type (
	Cmd     any
	AddItem struct {
		Sub, Name string
		IsAdmin   bool // global admins need no membership
		Track     store.Track
	}
	RemoveItem struct {
		Sub     string
		IsAdmin bool
		ItemID  int64
	}
	MoveItem struct { // owner only: puts the item at Index in its queue (clamped)
		Sub    string
		ItemID int64
		Index  int
	}
	MoveMember struct { // room managers: puts Member at Index in the rotation (clamped)
		CanManage bool
		Member    string
		Index     int
	}
	ClearQueue   struct{ Sub string } // own queue; an active playlist keeps its owner in the rotation
	ShuffleQueue struct{ Sub string }
	SetPlaylist  struct { // FolderID must be Sub's (checked by the hub); 0 stops the playlist
		Sub, Name string
		IsAdmin   bool // global admins need no membership
		FolderID  int64
	}
	FolderDeleted struct { // stops the playlist of that folder, if active
		Sub      string
		FolderID int64
	}
	VoteSkip   struct{ Sub, PlayID string }
	UnvoteSkip struct{ Sub, PlayID string }
	Skip       struct {
		Sub       string
		CanManage bool
		PlayID    string
	}
	Leave           struct{ Sub string }
	AdminPause      struct{ CanManage bool }
	AdminResume     struct{ CanManage bool }
	AdminClearQueue struct {
		CanManage bool
		UserSub   string
	}
	ClientConnected    struct{ Sub, Name string }
	ClientDisconnected struct{ Sub string }
	PlayerConnected    struct{}
	PlayerDisconnected struct{}
	PlayerHello        struct {
		PlayID, Status string
		PositionS      float64
	}
	PlayerStarted  struct{ PlayID string }
	PlayerProgress struct {
		PlayID    string
		PositionS float64
	}
	PlayerEnded  struct{ PlayID string }
	PlayerFailed struct{ PlayID, Code string }
	Tick         struct{}
)

type envelope struct {
	cmd   Cmd
	reply chan error
}

// current is the track being played. Exported fields are persisted in room.current_item_json.
type current struct {
	PlayID         string  `json:"-"`
	ItemID         int64   `json:"item_id"`
	Owner          string  `json:"owner"`
	TrackKey       string  `json:"track_key"`
	Started        bool    `json:"started"`
	PositionS      float64 `json:"position_s"`
	track          store.Track
	sentAt         time.Time
	lastProgressAt time.Time
	positionAt     time.Time
	ownerDropped   bool // owner left or was cleared: a timeout must not requeue
}

// persisted mirrors the room row. Handlers build a modified copy, write it, then assign it.
type persisted struct {
	cur       *current
	paused    bool
	failures  int
	lastHello time.Time
}

func (p persisted) row() store.RoomRow {
	r := store.RoomRow{Paused: p.paused, Failures: p.failures}
	if !p.lastHello.IsZero() {
		r.LastHelloAt = p.lastHello.Unix()
	}
	if p.cur != nil {
		b, _ := json.Marshal(p.cur)
		r.CurrentPlayID, r.CurrentItemJSON = p.cur.PlayID, string(b)
	}
	return r
}

type Room struct {
	id        int64 // rooms.id
	cfg       config.Config
	st        *store.Store
	hub       Hub
	clock     Clock
	tickEvery time.Duration
	cmds      chan envelope
	done      chan struct{}

	p              persisted
	rotation       []string
	queues         map[string][]Item
	playlists      map[string]Playlist
	names          map[string]string
	votes          Votes
	conns          map[string]int
	disconnectedAt map[string]time.Time
	pending        map[string][]Notice
	pendingSince   map[string]time.Time
	playerOnline   bool
	stalled        bool
}

// New loads room id from the store. Every rotation member starts with a
// full presence grace, so a restart never empties all queues at once.
func New(ctx context.Context, cfg config.Config, st *store.Store, hub Hub, clock Clock, id int64) (*Room, error) {
	r := &Room{
		id: id, cfg: cfg, st: st, hub: hub, clock: clock, tickEvery: 5 * time.Second,
		cmds: make(chan envelope, 64), done: make(chan struct{}),
		queues: map[string][]Item{}, playlists: map[string]Playlist{}, names: map[string]string{}, conns: map[string]int{},
		disconnectedAt: map[string]time.Time{}, pending: map[string][]Notice{}, pendingSince: map[string]time.Time{},
	}
	var err error
	if r.rotation, err = st.Rotation(ctx, id); err != nil {
		return nil, err
	}
	now := clock.Now()
	for _, sub := range r.rotation {
		q, err := st.QueueOf(ctx, id, sub)
		if err != nil {
			return nil, err
		}
		for _, it := range q {
			r.queues[sub] = append(r.queues[sub], Item{it.ID, it.Track})
		}
		r.disconnectedAt[sub] = now
		if err := r.loadName(ctx, sub); err != nil {
			return nil, err
		}
	}
	pls, err := st.ActivePlaylists(ctx, id)
	if err != nil {
		return nil, err
	}
	for sub, p := range pls {
		r.playlists[sub] = Playlist{FolderID: p.FolderID, Next: r.peek(ctx, p.FolderID, p.LastPosition), lastPos: p.LastPosition}
	}
	row, err := st.LoadRoom(ctx, id)
	if err != nil {
		return nil, err
	}
	r.p = persisted{paused: row.Paused, failures: row.Failures}
	if row.LastHelloAt != 0 {
		r.p.lastHello = time.Unix(row.LastHelloAt, 0)
	}
	if row.CurrentPlayID != "" {
		c := &current{PlayID: row.CurrentPlayID, sentAt: now, lastProgressAt: now, positionAt: now}
		if err := json.Unmarshal([]byte(row.CurrentItemJSON), c); err != nil {
			return nil, err
		}
		if c.track, err = st.Track(ctx, c.TrackKey); err != nil {
			return nil, err
		}
		if err := r.loadName(ctx, c.Owner); err != nil {
			return nil, err
		}
		r.p.cur = c
		r.disconnectedAt[c.Owner] = now // so a start timeout requeues instead of dropping
		r.votes = newVotes(c.PlayID)
	}
	return r, nil
}

func (r *Room) loadName(ctx context.Context, sub string) error {
	u, err := r.st.User(ctx, sub)
	r.names[sub] = u.Name
	return err
}

// Run processes commands until ctx is done.
func (r *Room) Run(ctx context.Context) {
	defer close(r.done)
	t := time.NewTicker(r.tickEvery)
	defer t.Stop()
	r.publish()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.exec(Tick{})
		case e := <-r.cmds:
			err := r.exec(e.cmd)
			if e.reply != nil {
				e.reply <- err
			}
		}
	}
}

// Do queues a command and waits for its result. A full queue fails fast with ErrBusy.
func (r *Room) Do(ctx context.Context, c Cmd) error {
	reply := make(chan error, 1)
	select {
	case r.cmds <- envelope{c, reply}:
	default:
		return ErrBusy
	}
	select {
	case err := <-reply:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-r.done:
		return ErrInternal
	}
}

// Post queues a lifecycle event (connection open/close) that must not be
// dropped; it blocks while the queue is full.
func (r *Room) Post(c Cmd) {
	select {
	case r.cmds <- envelope{cmd: c}:
	case <-r.done:
	}
}

func (r *Room) exec(c Cmd) error {
	err := r.handle(c)
	if err == nil {
		// Any command can change the rotation, hence who may vote and the threshold.
		// A failed skip is logged by persist and retried after the next command.
		r.checkVotes()
		r.publish()
	}
	return err
}

func (r *Room) handle(c Cmd) error {
	switch c := c.(type) {
	case AddItem:
		return r.addItem(c)
	case RemoveItem:
		return r.removeItem(c)
	case MoveItem:
		return r.moveItem(c)
	case MoveMember:
		return r.moveMember(c)
	case ClearQueue:
		return r.clearQueue(c.Sub)
	case ShuffleQueue:
		return r.shuffleQueue(c.Sub)
	case SetPlaylist:
		if c.FolderID == 0 {
			return r.stopPlaylist(c.Sub)
		}
		return r.setPlaylist(c)
	case FolderDeleted:
		if p, ok := r.playlists[c.Sub]; ok && p.FolderID == c.FolderID {
			return r.stopPlaylist(c.Sub)
		}
		return nil
	case VoteSkip:
		return r.vote(c.Sub, c.PlayID, true)
	case UnvoteSkip:
		return r.vote(c.Sub, c.PlayID, false)
	case Skip:
		if r.p.cur == nil || c.PlayID != r.p.cur.PlayID {
			return ErrNotFound
		}
		if c.Sub != r.p.cur.Owner && !c.CanManage {
			return ErrForbidden
		}
		return r.endCurrent("skipped", true)
	case Leave:
		_, err := r.dropMember(c.Sub)
		return err
	case AdminPause, AdminResume:
		return r.setPaused(c)
	case AdminClearQueue:
		if !c.CanManage {
			return ErrForbidden
		}
		changed, err := r.dropMember(c.UserSub)
		if changed {
			r.notify(c.UserSub, Notice{"warn", "queue_cleared", "ta file a été vidée par un gérant de la salle"})
		}
		return err
	case ClientConnected:
		r.clientConnected(c)
		return nil
	case ClientDisconnected:
		r.clientDisconnected(c.Sub)
		return nil
	case PlayerConnected:
		r.playerOnline = true // wait for hello before playing anything
		return nil
	case PlayerDisconnected:
		r.playerOnline, r.stalled = false, false
		return nil
	case PlayerHello:
		return r.playerHello(c)
	case PlayerStarted:
		return r.playerStarted(c.PlayID)
	case PlayerProgress:
		return r.playerProgress(c)
	case PlayerEnded:
		if r.p.cur == nil || c.PlayID != r.p.cur.PlayID {
			return nil // stale or duplicate
		}
		return r.endCurrent("eof", false)
	case PlayerFailed:
		return r.playerFailed(c)
	case Tick:
		r.tickPresence()
		return r.tickPlayer()
	}
	return errors.New("room: unknown command")
}

// persist runs fn in a transaction. On error, callers must leave memory untouched.
func (r *Room) persist(fn func(tx *store.Store) error) error {
	if err := r.st.WithTx(context.Background(), fn); err != nil {
		slog.Error("room: db write failed", "err", err)
		return ErrInternal
	}
	return nil
}

// checkMember fails with ErrForbidden unless sub is a member of the room.
// Checked in the room, serialized with the Leave the hub posts after deleting
// a membership: an add racing a removal can never land after it.
func (r *Room) checkMember(sub string, isAdmin bool) error {
	if isAdmin { // global admins need no membership
		return nil
	}
	if _, err := r.st.MemberRole(context.Background(), r.id, sub); errors.Is(err, store.ErrNotFound) {
		return ErrForbidden
	} else if err != nil {
		slog.Error("room: membership check", "err", err)
		return ErrInternal
	}
	return nil
}

// joined returns the rotation with sub in it, inserted at the end of the round if absent.
func (r *Room) joined(sub string) []string {
	if contains(r.rotation, sub) {
		return r.rotation
	}
	curOwner := ""
	if r.p.cur != nil {
		curOwner = r.p.cur.Owner
	}
	return Insert(r.rotation, sub, curOwner)
}

// turnLen is the queue length Next sees: an active playlist never runs out.
func (r *Room) turnLen(sub string) int {
	if _, ok := r.playlists[sub]; ok {
		return -1
	}
	return len(r.queues[sub])
}

// without returns the rotation without sub if they have nothing left to play
// once their queue is q.
func (r *Room) without(sub string, q []Item) []string {
	if _, ok := r.playlists[sub]; ok || len(q) > 0 {
		return r.rotation
	}
	return Remove(r.rotation, sub)
}

func (r *Room) addItem(c AddItem) error {
	if err := r.checkMember(c.Sub, c.IsAdmin); err != nil {
		return err
	}
	if len(r.queues[c.Sub]) >= r.cfg.MaxQueue {
		return ErrQueueFull
	}
	rot := r.joined(c.Sub)
	var id int64
	err := r.persist(func(tx *store.Store) error {
		ctx := context.Background()
		if err := tx.UpsertTrack(ctx, c.Track); err != nil {
			return err
		}
		var err error
		if id, err = tx.AddQueueItem(ctx, r.id, c.Sub, c.Track.Key, r.clock.Now().Unix()); err != nil {
			return err
		}
		return tx.SetRotation(ctx, r.id, rot)
	})
	if err != nil {
		return err
	}
	r.queues[c.Sub] = append(r.queues[c.Sub], Item{id, c.Track})
	r.rotation = rot
	r.names[c.Sub] = c.Name
	slog.Info("queue add", "sub", c.Sub, "track", c.Track.Key, "item", id)
	r.startNext()
	return nil
}

func (r *Room) removeItem(c RemoveItem) error {
	for owner, q := range r.queues {
		for i, it := range q {
			if it.ID != c.ItemID {
				continue
			}
			if owner != c.Sub && !c.IsAdmin {
				return ErrForbidden
			}
			nq := append(append([]Item{}, q[:i]...), q[i+1:]...)
			rot := r.without(owner, nq)
			err := r.persist(func(tx *store.Store) error {
				if err := tx.RemoveQueueItem(context.Background(), r.id, it.ID); err != nil {
					return err
				}
				return tx.SetRotation(context.Background(), r.id, rot)
			})
			if err != nil {
				return err
			}
			r.setQueue(owner, nq)
			r.rotation = rot
			slog.Info("queue remove", "sub", c.Sub, "owner", owner, "item", it.ID)
			return nil
		}
	}
	return ErrNotFound
}

func (r *Room) moveItem(c MoveItem) error {
	q := r.queues[c.Sub]
	from := slices.IndexFunc(q, func(it Item) bool { return it.ID == c.ItemID })
	if from < 0 {
		return ErrNotFound // includes another user's item: only the owner reorders
	}
	nq := moved(q, from, c.Index)
	if nq == nil {
		return nil
	}
	if first, last := nq[0].ID == c.ItemID, nq[len(nq)-1].ID == c.ItemID; first || last { // one UPDATE, whatever the queue length
		err := r.persist(func(tx *store.Store) error {
			return tx.MoveQueueItemToEdge(context.Background(), r.id, c.Sub, c.ItemID, first)
		})
		if err != nil {
			return err
		}
		r.queues[c.Sub] = nq
		return nil
	}
	return r.saveOrder(c.Sub, nq)
}

// shuffleQueue puts sub's queue in a random order.
func (r *Room) shuffleQueue(sub string) error {
	q := r.queues[sub]
	if len(q) < 2 {
		return nil
	}
	nq := slices.Clone(q)
	rand.Shuffle(len(nq), func(i, j int) { nq[i], nq[j] = nq[j], nq[i] })
	return r.saveOrder(sub, nq)
}

// saveOrder makes nq, a permutation of sub's queue, their queue.
func (r *Room) saveOrder(sub string, nq []Item) error {
	ids := make([]int64, len(nq))
	for i, it := range nq {
		ids[i] = it.ID
	}
	if err := r.persist(func(tx *store.Store) error { return tx.SetQueueOrder(context.Background(), r.id, sub, ids) }); err != nil {
		return err
	}
	r.queues[sub] = nq
	return nil
}

// clearQueue empties sub's own queue. Unlike Leave, an active playlist keeps
// playing and keeps them in the rotation.
func (r *Room) clearQueue(sub string) error {
	if len(r.queues[sub]) == 0 {
		return nil
	}
	rot := r.without(sub, nil)
	err := r.persist(func(tx *store.Store) error {
		if err := tx.DeleteQueue(context.Background(), r.id, sub); err != nil {
			return err
		}
		return tx.SetRotation(context.Background(), r.id, rot)
	})
	if err != nil {
		return err
	}
	delete(r.queues, sub)
	r.rotation = rot
	slog.Info("queue cleared", "sub", sub)
	return nil
}

// setPlaylist makes c.FolderID the active playlist of c.Sub, from its first
// track, and puts them in the rotation.
func (r *Room) setPlaylist(c SetPlaylist) error {
	if err := r.checkMember(c.Sub, c.IsAdmin); err != nil {
		return err
	}
	_, first, err := r.st.NextFolderTrack(context.Background(), c.FolderID, 0)
	if errors.Is(err, store.ErrNotFound) {
		return ErrEmptyPlaylist
	} else if err != nil {
		slog.Error("room: playlist head", "err", err)
		return ErrInternal
	}
	rot := r.joined(c.Sub)
	err = r.persist(func(tx *store.Store) error {
		if err := tx.SetActivePlaylist(context.Background(), r.id, c.Sub, c.FolderID); err != nil {
			return err
		}
		return tx.SetRotation(context.Background(), r.id, rot)
	})
	if err != nil {
		return err
	}
	r.playlists[c.Sub] = Playlist{FolderID: c.FolderID, Next: &first}
	r.rotation = rot
	r.names[c.Sub] = c.Name
	slog.Info("playlist on", "sub", c.Sub, "folder", c.FolderID)
	r.startNext()
	return nil
}

// stopPlaylist stops sub's active playlist; with an empty queue they leave the rotation.
func (r *Room) stopPlaylist(sub string) error {
	if _, ok := r.playlists[sub]; !ok {
		return nil
	}
	rot := r.rotation
	if len(r.queues[sub]) == 0 {
		rot = Remove(rot, sub)
	}
	err := r.persist(func(tx *store.Store) error {
		if err := tx.ClearActivePlaylist(context.Background(), r.id, sub); err != nil {
			return err
		}
		return tx.SetRotation(context.Background(), r.id, rot)
	})
	if err != nil {
		return err
	}
	delete(r.playlists, sub)
	r.rotation = rot
	slog.Info("playlist off", "sub", sub)
	return nil
}

// peek returns the track of folderID after position pos, or nil (empty folder, error).
func (r *Room) peek(ctx context.Context, folderID, pos int64) *store.Track {
	_, t, err := r.st.NextFolderTrack(ctx, folderID, pos)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			slog.Warn("room: playlist peek", "folder", folderID, "err", err)
		}
		return nil
	}
	return &t
}

// moveMember changes the order of turns. Index 0 plays next.
func (r *Room) moveMember(c MoveMember) error {
	if !c.CanManage {
		return ErrForbidden
	}
	from := slices.Index(r.rotation, c.Member)
	if from < 0 {
		return ErrNotFound
	}
	rot := moved(r.rotation, from, c.Index)
	if rot == nil {
		return nil
	}
	if err := r.persist(func(tx *store.Store) error { return tx.SetRotation(context.Background(), r.id, rot) }); err != nil {
		return err
	}
	r.rotation = rot
	slog.Info("rotation move", "member", c.Member, "index", c.Index)
	return nil
}

// moved returns a copy of s with s[from] at index to (clamped), or nil if it
// would not move.
func moved[T any](s []T, from, to int) []T {
	to = max(0, min(to, len(s)-1))
	if to == from {
		return nil
	}
	return slices.Insert(slices.Delete(slices.Clone(s), from, from+1), to, s[from])
}

func (r *Room) setQueue(sub string, q []Item) {
	if len(q) == 0 {
		delete(r.queues, sub)
	} else {
		r.queues[sub] = q
	}
}

// dropMember removes sub from the rotation, deletes their queue and stops
// their playlist. The current track, even if theirs, keeps playing.
func (r *Room) dropMember(sub string) (bool, error) {
	if _, active := r.playlists[sub]; !active && len(r.queues[sub]) == 0 && !contains(r.rotation, sub) {
		return false, nil
	}
	rot := Remove(r.rotation, sub)
	err := r.persist(func(tx *store.Store) error {
		ctx := context.Background()
		if err := tx.DeleteQueue(ctx, r.id, sub); err != nil {
			return err
		}
		if err := tx.ClearActivePlaylist(ctx, r.id, sub); err != nil {
			return err
		}
		return tx.SetRotation(ctx, r.id, rot)
	})
	if err != nil {
		return false, err
	}
	delete(r.queues, sub)
	delete(r.playlists, sub)
	r.rotation = rot
	if cur := r.p.cur; cur != nil && cur.Owner == sub {
		cur.ownerDropped = true
	}
	slog.Info("member removed", "sub", sub)
	return true, nil
}

func (r *Room) setPaused(c Cmd) error {
	np := r.p
	switch c := c.(type) {
	case AdminPause:
		if !c.CanManage {
			return ErrForbidden
		}
		np.paused = true
	case AdminResume:
		if !c.CanManage {
			return ErrForbidden
		}
		// Reset the breaker too, otherwise the next failure would pause again at once.
		np.paused, np.failures = false, 0
	}
	if err := r.persist(func(tx *store.Store) error { return tx.SaveRoom(context.Background(), r.id, np.row()) }); err != nil {
		return err
	}
	r.p = np
	slog.Info("room paused", "room", r.id, "paused", np.paused)
	r.startNext()
	return nil
}

func (r *Room) notify(sub string, n Notice) {
	if r.conns[sub] > 0 {
		r.hub.Notify(sub, n)
		return
	}
	r.pending[sub] = append(r.pending[sub], n)
	if _, ok := r.pendingSince[sub]; !ok {
		r.pendingSince[sub] = r.clock.Now()
	}
}

func (r *Room) publish() {
	now := r.clock.Now()
	s := Snapshot{
		Queues:         make(map[string][]Item, len(r.queues)),
		Playlists:      maps.Clone(r.playlists),
		Names:          make(map[string]string, len(r.names)),
		GraceRemaining: map[string]time.Duration{},
		Paused:         r.p.paused,
		PlayerOnline:   r.playerOnline,
		PlayerStalled:  r.stalled,
		Failures:       r.p.failures,
	}
	for k, v := range r.queues {
		s.Queues[k] = v
	}
	for k, v := range r.names {
		s.Names[k] = v
	}
	for _, sub := range r.rotation {
		s.Rotation = append(s.Rotation, Member{sub, r.names[sub], len(r.queues[sub])})
	}
	for sub, t := range r.disconnectedAt {
		s.GraceRemaining[sub] = max(0, r.cfg.PresenceGrace-now.Sub(t))
	}
	if cur := r.p.cur; cur != nil {
		s.Now = &NowPlaying{cur.PlayID, cur.track, cur.Owner, cur.PositionS, cur.positionAt}
		s.Voters = r.sortedVoters()
		s.VoteThreshold = Threshold(r.eligibleCount())
	}
	r.hub.Publish(s)
}
