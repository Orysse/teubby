package ws

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"

	"teubby/internal/auth"
	"teubby/internal/config"
	"teubby/internal/room"
	"teubby/internal/store"
	"teubby/internal/track"
)

const (
	readLimit     = 16 << 10
	sendQueue     = 16
	maxPerSecond  = 10
	pingEvery     = 20 * time.Second
	pongTimeout   = 40 * time.Second
	recheckEvery  = 5 * time.Second
	trackCacheTTL = 24 * time.Hour

	StatusReplaced = websocket.StatusCode(4001)
	StatusRevoked  = websocket.StatusCode(4003)
)

type Resolver interface {
	Metadata(ctx context.Context, ref track.Ref) (store.Track, error)
	Search(ctx context.Context, source, query string) ([]store.Track, error)
}

// Hub owns the WebSocket connections. Room must be set before serving.
type Hub struct {
	Cfg      config.Config
	Store    *store.Store
	Sessions *auth.Sessions
	Resolver Resolver
	ND       *track.Navidrome     // nil: the nd source is disabled
	Import   *track.Importer      // nil: playlist imports are disabled
	SPLink   *auth.SpotifyConnect // nil: per-user Spotify connect is disabled
	Room     *room.Room
	Now      func() time.Time

	mu        sync.Mutex
	clients   map[*conn]bool
	player    *conn
	adding    map[string]bool       // subs with a queue.add or folder.add in flight
	searching map[string]bool       // subs with a search in flight
	imports   map[string]*importJob // running playlist import per sub
	listing   map[string]bool       // subs with a spotify.playlists in flight
	last      room.Snapshot
	recent    recentCache
}

func NewHub(cfg config.Config, st *store.Store, sess *auth.Sessions, res Resolver) *Hub {
	return &Hub{Cfg: cfg, Store: st, Sessions: sess, Resolver: res, Now: time.Now, clients: map[*conn]bool{}, adding: map[string]bool{}, searching: map[string]bool{}, imports: map[string]*importJob{}, listing: map[string]bool{}}
}

type conn struct {
	ws     *websocket.Conn
	send   chan []byte
	kind   string
	user   store.User // clients only
	idHash []byte
	cancel context.CancelFunc
}

func (c *conn) closeWith(code websocket.StatusCode, reason string) {
	go c.ws.Close(code, reason) // Close waits for the peer's handshake: never block the caller
}

// revoke sends the 4003 close frame, then drops the socket after a second
// instead of waiting 5 s for a peer that may ignore the handshake.
func (c *conn) revoke(reason string) {
	go c.ws.Close(StatusRevoked, reason)
	time.AfterFunc(time.Second, func() { c.ws.CloseNow() })
}

// enqueue never blocks: a client too slow to drain 16 messages is dropped
// and will get a full state when it reconnects.
func (c *conn) enqueue(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		slog.Error("ws: marshal", "err", err)
		return
	}
	select {
	case c.send <- b:
	default:
		go c.ws.CloseNow()
	}
}

func (h *Hub) ServeClient(w http.ResponseWriter, r *http.Request) { h.serve(w, r, auth.KindUser) }
func (h *Hub) ServePlayer(w http.ResponseWriter, r *http.Request) { h.serve(w, r, auth.KindPlayer) }

func (h *Hub) serve(w http.ResponseWriter, r *http.Request, kind string) {
	// Order matters: session (401), then exact Origin (403), then Accept.
	se, err := h.Sessions.FromRequest(r, kind)
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Header.Get("Origin") != h.Cfg.PublicOrigin {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	c := &conn{send: make(chan []byte, sendQueue), kind: kind, idHash: se.IDHash}
	if kind == auth.KindUser {
		if c.user, err = h.Store.User(r.Context(), se.UserSub); err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}
	// OriginPatterns: behind the proxy Host may differ from the public host;
	// the exact Origin check above already ran.
	c.ws, err = websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{h.Cfg.PublicHost}})
	if err != nil {
		return
	}
	c.ws.SetReadLimit(readLimit)
	ctx, cancel := context.WithCancel(r.Context())
	c.cancel = cancel
	h.register(c)
	defer h.unregister(c)
	if kind == auth.KindUser {
		h.sendFolders(ctx, c.user.Sub, c)
		h.sendImportProgress(c)
		h.sendSpotify(ctx, c.user.Sub, c)
	}
	go h.writeLoop(ctx, c)
	go h.pingLoop(ctx, c)
	h.readLoop(ctx, c)
}

func (h *Hub) register(c *conn) {
	h.mu.Lock()
	if c.kind == auth.KindPlayer {
		old := h.player
		h.player = c
		h.mu.Unlock()
		if old != nil {
			old.closeWith(StatusReplaced, "replaced")
		}
		slog.Info("player connected")
		h.Room.Post(room.PlayerConnected{})
		return
	}
	h.clients[c] = true
	h.mu.Unlock()
	h.Room.Post(room.ClientConnected{Sub: c.user.Sub, Name: c.user.Name})
}

func (h *Hub) unregister(c *conn) {
	c.cancel() // a failed or cancelled Read already closed the socket
	h.mu.Lock()
	wasPlayer := c.kind == auth.KindPlayer && h.player == c
	if wasPlayer {
		h.player = nil
	}
	delete(h.clients, c)
	h.mu.Unlock()
	switch {
	case wasPlayer:
		slog.Info("player disconnected")
		h.Room.Post(room.PlayerDisconnected{})
	case c.kind == auth.KindUser:
		h.Room.Post(room.ClientDisconnected{Sub: c.user.Sub})
	}
}

func (h *Hub) writeLoop(ctx context.Context, c *conn) {
	for {
		select {
		case <-ctx.Done():
			return
		case b := <-c.send:
			wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := c.ws.Write(wctx, websocket.MessageText, b)
			cancel()
			if err != nil {
				c.ws.CloseNow()
				return
			}
		}
	}
}

// pingLoop needs readLoop running: pongs are processed by Read.
func (h *Hub) pingLoop(ctx context.Context, c *conn) {
	t := time.NewTicker(pingEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pctx, cancel := context.WithTimeout(ctx, pongTimeout)
			err := c.ws.Ping(pctx)
			cancel()
			if err != nil {
				c.ws.CloseNow()
				return
			}
		}
	}
}

func (h *Hub) readLoop(ctx context.Context, c *conn) {
	windowStart, count := time.Now(), 0
	for {
		typ, data, err := c.ws.Read(ctx)
		if err != nil {
			return
		}
		if now := time.Now(); now.Sub(windowStart) >= time.Second {
			windowStart, count = now, 0
		}
		if count++; count > maxPerSecond {
			c.ws.Close(websocket.StatusPolicyViolation, "rate limit")
			return
		}
		if typ != websocket.MessageText {
			h.sendError(c, "", ErrBadMessage)
			continue
		}
		msg, reqID, err := Decode(data, c.kind == auth.KindPlayer)
		if errors.Is(err, ErrVersion) {
			// Written synchronously so it reaches the page before the close.
			b, _ := json.Marshal(errorMsg(reqID, err))
			wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			c.ws.Write(wctx, websocket.MessageText, b)
			cancel()
			c.ws.Close(websocket.StatusPolicyViolation, "incompatible_version")
			return
		}
		if err != nil {
			h.sendError(c, reqID, err)
			continue
		}
		if c.kind == auth.KindPlayer {
			h.handlePlayer(ctx, c, msg)
		} else {
			h.handleClient(ctx, c, msg)
		}
	}
}

func (h *Hub) handleClient(ctx context.Context, c *conn, msg any) {
	sub, isAdmin := c.user.Sub, auth.IsAdmin(h.Cfg, c.user) // recomputed from config for every command
	var cmd room.Cmd
	var reqID string
	switch m := msg.(type) {
	case *QueueAdd:
		if (m.URL == "") == (m.Track == "") {
			h.sendError(c, m.RequestID, ErrBadMessage)
			return
		}
		h.exclusive(c, m.RequestID, h.adding, func() { h.add(ctx, c, m) })
		return
	case *Search:
		h.search(ctx, c, m)
		return
	case *FolderCmd:
		h.handleFolder(ctx, c, m)
		return
	case *PlaylistImport:
		h.importPlaylist(c, m)
		return
	case *ImportCancel:
		h.cancelImport(c, m)
		return
	case *SpotifyCmd:
		h.handleSpotify(ctx, c, m)
		return
	case *InviteCreate:
		if !isAdmin {
			h.sendError(c, m.RequestID, room.ErrForbidden)
			return
		}
		h.createInvite(ctx, c, m)
		return
	case *AdminCmd:
		if !isAdmin {
			h.sendError(c, m.RequestID, room.ErrForbidden)
			return
		}
		h.handleAdmin(ctx, c, m)
		return
	case *QueueRemove:
		cmd, reqID = room.RemoveItem{Sub: sub, IsAdmin: isAdmin, ItemID: m.ItemID}, m.RequestID
	case *PlayCmd:
		reqID = m.RequestID
		switch m.Type {
		case "vote.skip":
			cmd = room.VoteSkip{Sub: sub, PlayID: m.PlayID}
		case "vote.unskip":
			cmd = room.UnvoteSkip{Sub: sub, PlayID: m.PlayID}
		default:
			cmd = room.Skip{Sub: sub, IsAdmin: isAdmin, PlayID: m.PlayID}
		}
	case *BareCmd:
		reqID = m.RequestID
		switch m.Type {
		case "leave":
			cmd = room.Leave{Sub: sub}
		case "admin.pause":
			cmd = room.AdminPause{IsAdmin: isAdmin}
		default:
			cmd = room.AdminResume{IsAdmin: isAdmin}
		}
	case *ClearQueue:
		cmd, reqID = room.AdminClearQueue{IsAdmin: isAdmin, UserSub: m.UserSub}, m.RequestID
	}
	if err := h.Room.Do(ctx, cmd); err != nil {
		h.sendError(c, reqID, err)
	}
}

// exclusive runs fn in the background unless this user already has a command of
// the same kind in flight (inFlight: h.adding or h.searching): at most one
// upstream call per user and kind. It runs outside the read loop so pongs and
// other commands keep flowing. inFlight is guarded by h.mu.
func (h *Hub) exclusive(c *conn, reqID string, inFlight map[string]bool, fn func()) {
	sub := c.user.Sub
	h.mu.Lock()
	busy := inFlight[sub]
	inFlight[sub] = true
	h.mu.Unlock()
	if busy {
		h.sendError(c, reqID, room.ErrBusy)
		return
	}
	go func() {
		defer func() { h.mu.Lock(); delete(inFlight, sub); h.mu.Unlock() }()
		fn()
	}()
}

// resolve validates a URL and returns its track metadata, from the cache when fresh.
func (h *Hub) resolve(ctx context.Context, rawURL string) (store.Track, error) {
	ref, err := track.Parse(rawURL)
	if err != nil {
		return store.Track{}, err
	}
	var t store.Track
	if ref.Source == "yt" {
		t, err = h.Store.Track(ctx, "yt:"+ref.ID)
	}
	// shortcut: SoundCloud is never cached (its key needs yt-dlp), cache by permalink if SC adds get slow.
	if ref.Source != "yt" || err != nil || h.Now().Sub(time.Unix(t.FetchedAt, 0)) > trackCacheTTL {
		return h.Resolver.Metadata(ctx, ref)
	}
	return t, nil
}

func (h *Hub) add(ctx context.Context, c *conn, m *QueueAdd) {
	t, err := h.trackFor(ctx, m.URL, m.Track)
	if err != nil {
		h.sendError(c, m.RequestID, err)
		return
	}
	if err := h.Room.Do(ctx, room.AddItem{Sub: c.user.Sub, Name: c.user.Name, Track: t}); err != nil {
		h.sendError(c, m.RequestID, err)
		return
	}
	if time.Duration(t.DurationS)*time.Second > h.Cfg.LongTrackWarn {
		c.enqueue(NoticeMsg{hdr("notice"), "warn", "long_track", "morceau long : la règle est 10 min maximum"})
	}
}

func (h *Hub) handlePlayer(ctx context.Context, c *conn, msg any) {
	h.mu.Lock()
	current := h.player == c
	h.mu.Unlock()
	if !current {
		return // replaced tab: its reports must not touch the room
	}
	var cmd room.Cmd
	switch m := msg.(type) {
	case *Hello:
		if m.Status != "playing" && m.Status != "ended" && m.Status != "idle" {
			h.sendError(c, "", ErrBadMessage)
			return
		}
		cmd = room.PlayerHello{PlayID: m.PlayID, Status: m.Status, PositionS: m.PositionS}
	case *PlayerEvent:
		if m.Type != "started" {
			h.Room.Post(room.PlayerEnded{PlayID: m.PlayID}) // terminal: must not be dropped by ErrBusy
			return
		}
		cmd = room.PlayerStarted{PlayID: m.PlayID}
	case *Progress:
		cmd = room.PlayerProgress{PlayID: m.PlayID, PositionS: m.PositionS}
	case *Failed:
		code, ok := failCode(m.Code)
		if !ok {
			h.sendError(c, "", ErrBadMessage)
			return
		}
		h.Room.Post(room.PlayerFailed{PlayID: m.PlayID, Code: code})
		return
	}
	if err := h.Room.Do(ctx, cmd); err != nil {
		slog.Warn("ws: player command failed", "cmd", cmd, "err", err)
		h.sendError(c, "", err)
	}
}

// failCode accepts a small integer or a short string ("sc_error").
func failCode(raw json.RawMessage) (string, bool) {
	var n int
	if json.Unmarshal(raw, &n) == nil {
		return strconv.Itoa(n), true
	}
	var s string
	if json.Unmarshal(raw, &s) == nil && s != "" && len(s) <= 32 {
		return s, true
	}
	return "", false
}

var errorCodes = []struct {
	err     error
	code    string
	message string
}{
	{ErrVersion, "incompatible_version", "version du protocole incompatible, rechargement"},
	{ErrBadMessage, "bad_request", "message invalide"},
	{track.ErrShortLink, "invalid_url", "liens courts Deezer non pris en charge : ouvre le lien et copie l'adresse complète (deezer.com/…/playlist/…)"},
	{track.ErrInvalidPlaylistURL, "invalid_url", "lien de playlist non pris en charge (YouTube, Deezer ou Spotify)"},
	{track.ErrPlaylistUnavailable, "playlist_unavailable", "playlist introuvable, privée ou vide (les playlists éditoriales Spotify ne sont pas accessibles)"},
	{track.ErrInvalidURL, "invalid_url", "lien non pris en charge (YouTube ou SoundCloud uniquement)"},
	{track.ErrLive, "live_not_allowed", "les directs et premières ne sont pas acceptés"},
	{track.ErrNotEmbeddable, "not_embeddable", "cette vidéo ne peut pas être intégrée"},
	{track.ErrNoDuration, "unavailable", "morceau indisponible"},
	{track.ErrUnavailable, "unavailable", "morceau indisponible"},
	{track.ErrPreviewOnly, "preview_only", "seul un extrait est disponible"},
	{track.ErrTimeout, "resolver_unavailable", "impossible de lire les informations du morceau pour le moment"},
	{track.ErrResolverBroken, "resolver_unavailable", "impossible de lire les informations du morceau pour le moment"},
	{room.ErrQueueFull, "queue_full", "ta file est pleine"},
	{room.ErrNotFound, "not_found", "introuvable (déjà passé ?)"},
	{room.ErrForbidden, "forbidden", "action non autorisée"},
	{room.ErrVoteNotAllowed, "vote_not_allowed", "vote impossible"},
	{room.ErrBusy, "busy", "occupé, réessaie dans un instant"},
	{track.ErrSourceDisabled, "source_disabled", "source non configurée"},
	{auth.ErrSpotifyNotConnected, "spotify_not_connected", "compte Spotify non connecté"},
	{track.ErrInvalidKey, "bad_request", "message invalide"},
	{store.ErrNotFound, "not_found", "introuvable"},
	{store.ErrFolderLimit, "folder_limit", "trop de dossiers"},
	{store.ErrFolderFull, "folder_full", "ce dossier est plein"},
	{store.ErrNameTaken, "name_taken", "un dossier porte déjà ce nom"},
	{store.ErrInvalidName, "invalid_name", "nom de dossier invalide (1 à 40 caractères, sans caractère de contrôle)"},
}

func errorMsg(reqID string, err error) ErrorMsg {
	for _, e := range errorCodes {
		if errors.Is(err, e.err) {
			return ErrorMsg{hdr("error"), reqID, e.code, e.message}
		}
	}
	return ErrorMsg{hdr("error"), reqID, "internal_error", "erreur interne"}
}

func (h *Hub) sendError(c *conn, reqID string, err error) { c.enqueue(errorMsg(reqID, err)) }

// --- room.Hub ---

func (h *Hub) Publish(s room.Snapshot) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.last = s
	for c := range h.clients {
		c.enqueue(h.stateFor(c.user, s))
	}
	// The kiosk bar needs owner and next name; it gets the same view as an anonymous client.
	if h.player != nil {
		h.player.enqueue(h.stateFor(store.User{}, s))
	}
}

func trackView(t store.Track) TrackView {
	return TrackView{t.Source, t.SourceID, t.Title, t.Uploader, t.DurationS, t.ThumbnailURL, t.CanonicalURL}
}

func (h *Hub) stateFor(u store.User, s room.Snapshot) State {
	st := State{
		Header:     hdr("state"),
		ServerTime: h.Now().UnixMilli(),
		Me:         MeView{Sub: u.Sub, Name: u.Name, IsAdmin: auth.IsAdmin(h.Cfg, u)},
		Rotation:   []RotationEntry{},
		MyQueue:    []QueueEntry{},
		Vote:       VoteView{Voters: []string{}, Threshold: s.VoteThreshold},
		Room:       RoomView{s.Paused, s.PlayerOnline, s.PlayerStalled},
	}
	if g, ok := s.GraceRemaining[u.Sub]; ok {
		secs := int(g.Seconds())
		st.Me.GraceRemainingS = &secs
	}
	for _, m := range s.Rotation {
		e := RotationEntry{Sub: m.Sub, Name: m.Name, QueueLen: m.QueueLen}
		if q := s.Queues[m.Sub]; len(q) > 0 { // snapshot already holds every queue: only the head is exposed
			v := trackView(q[0].Track)
			e.Next = &v
		}
		st.Rotation = append(st.Rotation, e)
		st.Me.InRotation = st.Me.InRotation || m.Sub == u.Sub
	}
	for _, it := range s.Queues[u.Sub] {
		st.MyQueue = append(st.MyQueue, QueueEntry{it.ID, trackView(it.Track)})
	}
	if n := s.Now; n != nil {
		st.Now = &NowView{n.PlayID, trackView(n.Track), Person{n.Owner, s.Names[n.Owner]}, n.PositionS, n.PositionAt.UnixMilli()}
	}
	for _, v := range s.Voters {
		st.Vote.Voters = append(st.Vote.Voters, s.Names[v])
		st.Vote.IVoted = st.Vote.IVoted || v == u.Sub
	}
	st.Vote.Count = len(s.Voters)
	return st
}

func (h *Hub) SendPlayer(o room.PlayerOrder) {
	var msg any
	switch o.Type {
	case "play":
		msg = Play{hdr("play"), o.PlayID, o.Source, o.SourceID, o.StartS, o.GainDB}
	case "stop":
		msg = Stop{hdr("stop"), o.PlayID}
	default:
		msg = hdr("reload")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.player != nil {
		h.player.enqueue(msg)
	}
}

func (h *Hub) notify(n room.Notice, to func(store.User) bool) {
	msg := NoticeMsg{hdr("notice"), n.Level, n.Code, n.Message}
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		if to(c.user) {
			c.enqueue(msg)
		}
	}
}

func (h *Hub) Notify(sub string, n room.Notice) {
	h.notify(n, func(u store.User) bool { return u.Sub == sub })
}

func (h *Hub) NotifyAdmins(n room.Notice) {
	h.notify(n, func(u store.User) bool { return auth.IsAdmin(h.Cfg, u) })
}

// --- lifecycle ---

// Health returns the player and breaker state from the last snapshot.
func (h *Hub) Health() (paused, online, stalled bool, failures int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.last.Paused, h.last.PlayerOnline, h.last.PlayerStalled, h.last.Failures
}

func (h *Hub) conns() []*conn {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]*conn, 0, len(h.clients)+1)
	for c := range h.clients {
		out = append(out, c)
	}
	if h.player != nil {
		out = append(out, h.player)
	}
	return out
}

// CheckSessions closes (4003) every connection whose session was deleted,
// expired or whose player was revoked, e.g. by the CLI in another process.
func (h *Hub) CheckSessions(ctx context.Context) {
	for _, c := range h.conns() {
		_, err := h.Sessions.Check(ctx, c.idHash, c.kind)
		if errors.Is(err, auth.ErrNoSession) {
			slog.Info("ws: session gone, closing", "kind", c.kind, "sub", c.user.Sub)
			c.revoke("revoked")
		} else if err != nil {
			slog.Warn("ws: session check failed", "err", err)
		}
	}
}

// CloseSession closes the connections of a session (logout).
func (h *Hub) CloseSession(idHash []byte) {
	for _, c := range h.conns() {
		if bytes.Equal(c.idHash, idHash) {
			c.revoke("logged out")
		}
	}
}

// CloseAll closes every connection with 1001 (server shutdown) and waits.
func (h *Hub) CloseAll() {
	h.mu.Lock()
	for _, j := range h.imports {
		j.cancel()
	}
	h.mu.Unlock()
	var wg sync.WaitGroup
	for _, c := range h.conns() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.ws.Close(websocket.StatusGoingAway, "shutdown")
		}()
	}
	wg.Wait()
}

// Run rechecks sessions every 5 s until ctx is done.
func (h *Hub) Run(ctx context.Context) {
	t := time.NewTicker(recheckEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.CheckSessions(ctx)
		}
	}
}
