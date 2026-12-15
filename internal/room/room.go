// Package room owns the room state in a single goroutine: queues, rotation,
// votes, presence and the relation with the player.
package room

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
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
}

type Item struct {
	ID    int64
	Track store.Track
}

// Snapshot is the whole room state. Slices and maps are never mutated after publication.
type Snapshot struct {
	Now            *NowPlaying
	Rotation       []Member
	Queues         map[string][]Item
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
		queues: map[string][]Item{}, names: map[string]string{}, conns: map[string]int{},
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

func (r *Room) addItem(c AddItem) error {
	// Checked here, serialized with the Leave the hub posts after deleting a
	// membership: an add racing a removal can never land after it.
	if !c.IsAdmin {
		if _, err := r.st.MemberRole(context.Background(), r.id, c.Sub); errors.Is(err, store.ErrNotFound) {
			return ErrForbidden
		} else if err != nil {
			slog.Error("room: membership check", "err", err)
			return ErrInternal
		}
	}
	if len(r.queues[c.Sub]) >= r.cfg.MaxQueue {
		return ErrQueueFull
	}
	rot := r.rotation
	if !contains(rot, c.Sub) {
		curOwner := ""
		if r.p.cur != nil {
			curOwner = r.p.cur.Owner
		}
		rot = Insert(rot, c.Sub, curOwner)
	}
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
			rot := r.rotation
			if len(nq) == 0 {
				rot = Remove(rot, owner)
			}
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
	ids := make([]int64, len(nq))
	for i, it := range nq {
		ids[i] = it.ID
	}
	if err := r.persist(func(tx *store.Store) error { return tx.SetQueueOrder(context.Background(), r.id, c.Sub, ids) }); err != nil {
		return err
	}
	r.queues[c.Sub] = nq
	return nil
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

// dropMember removes sub from the rotation and deletes their queue. The
// current track, even if theirs, keeps playing.
func (r *Room) dropMember(sub string) (bool, error) {
	if len(r.queues[sub]) == 0 && !contains(r.rotation, sub) {
		return false, nil
	}
	rot := Remove(r.rotation, sub)
	err := r.persist(func(tx *store.Store) error {
		if err := tx.DeleteQueue(context.Background(), r.id, sub); err != nil {
			return err
		}
		return tx.SetRotation(context.Background(), r.id, rot)
	})
	if err != nil {
		return false, err
	}
	delete(r.queues, sub)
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
