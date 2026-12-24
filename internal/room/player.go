package room

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"

	"teubby/internal/store"
)

func newPlayID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (r *Room) sendPlay(c *current) {
	var gain *float64
	if c.track.Source == "nd" {
		if gain = c.track.GainDB; gain == nil { // stored before gain_db existed
			gain = &r.cfg.NDDefaultGainDB
		}
	}
	r.hub.SendPlayer(PlayerOrder{Type: "play", PlayID: c.PlayID, Source: c.track.Source, SourceID: c.track.SourceID, StartS: c.PositionS, GainDB: gain})
}

// startNext plays the next track of the rotation, unless paused, already
// playing or without a connected player. Failures are logged and leave state unchanged.
func (r *Room) startNext() {
	if r.p.paused || !r.playerOnline || r.p.cur != nil {
		return
	}
	sub, rot, ok := Next(r.rotation, r.turnLen)
	if !ok {
		return
	}
	ctx := context.Background()
	pl, fromPlaylist := r.playlists[sub]
	fromPlaylist = fromPlaylist && len(r.queues[sub]) == 0 // the queue goes first
	var item Item
	if fromPlaylist {
		pos, t, err := r.st.NextFolderTrack(ctx, pl.FolderID, pl.lastPos)
		if errors.Is(err, store.ErrNotFound) { // emptied since it was activated
			if r.stopPlaylist(sub) == nil {
				r.notify(sub, Notice{"warn", "playlist_empty", "ta playlist active est vide : elle est arrêtée"})
				r.startNext() // ends: every call stops one playlist or plays
			}
			return
		} else if err != nil {
			slog.Error("room: playlist next", "err", err)
			return
		}
		item, pl.lastPos = Item{Track: t}, pos
		pl.Next = r.peek(ctx, pl.FolderID, pos)
	} else {
		item = r.queues[sub][0]
	}
	now := r.clock.Now()
	c := &current{PlayID: newPlayID(), ItemID: item.ID, Owner: sub, TrackKey: item.Track.Key, track: item.Track,
		sentAt: now, lastProgressAt: now, positionAt: now}
	np := r.p
	np.cur = c
	err := r.persist(func(tx *store.Store) error {
		if fromPlaylist {
			if err := tx.SetPlaylistPosition(ctx, r.id, sub, pl.lastPos); err != nil {
				return err
			}
		} else if popped, err := tx.PopQueueItem(ctx, r.id, sub); err != nil {
			return err
		} else if popped.ID != item.ID {
			return errors.New("queue out of sync with database")
		}
		if err := tx.SetRotation(ctx, r.id, rot); err != nil {
			return err
		}
		if err := tx.InsertPlay(ctx, r.id, c.PlayID, item.Track.Key, sub, now.Unix()); err != nil {
			return err
		}
		return tx.SaveRoom(ctx, r.id, np.row())
	})
	if err != nil {
		return
	}
	if fromPlaylist {
		r.playlists[sub] = pl
	} else {
		r.setQueue(sub, r.queues[sub][1:])
	}
	r.rotation = rot
	r.p = np
	r.votes = newVotes(c.PlayID)
	r.stalled = false
	slog.Info("play", "room", r.id, "play_id", c.PlayID, "sub", sub, "track", item.Track.Key, "playlist", fromPlaylist)
	r.sendPlay(c)
}

// endCurrent closes the current play (eof, voted, skipped, failed) and moves on.
func (r *Room) endCurrent(reason string, stop bool) error {
	cur := r.p.cur
	now := r.clock.Now()
	np := r.p
	np.cur = nil
	tripped := false
	if reason == "failed" {
		np.failures++
		if np.failures >= r.cfg.FailureBreaker && !np.paused {
			np.paused, tripped = true, true
		}
	}
	err := r.persist(func(tx *store.Store) error {
		if err := tx.EndPlay(context.Background(), cur.PlayID, reason, now.Unix()); err != nil {
			return err
		}
		return tx.SaveRoom(context.Background(), r.id, np.row())
	})
	if err != nil {
		return err
	}
	r.p = np
	r.votes = Votes{}
	r.stalled = false
	slog.Info("play end", "play_id", cur.PlayID, "sub", cur.Owner, "reason", reason)
	if stop {
		r.hub.SendPlayer(PlayerOrder{Type: "stop", PlayID: cur.PlayID})
	}
	if tripped {
		slog.Warn("breaker tripped, room paused", "room", r.id, "failures", np.failures)
		r.hub.NotifyAdmins(Notice{"error", "breaker_tripped", "trop d'échecs consécutifs, salle en pause"})
	}
	if reason == "eof" || reason == "voted" {
		r.award(cur.Owner)
	}
	if !r.p.lastHello.IsZero() && now.Sub(r.p.lastHello) > r.cfg.PlayerReload {
		// The player reloads, says hello{idle} and gets the next track then.
		r.hub.SendPlayer(PlayerOrder{Type: "reload"})
		return nil
	}
	r.startNext()
	return nil
}

func (r *Room) playerHello(c PlayerHello) error {
	now := r.clock.Now()
	np := r.p
	np.lastHello = now
	r.playerOnline = true // only the current player's hello reaches the room
	cur := r.p.cur
	resend := cur != nil && !(c.PlayID == cur.PlayID && (c.Status == "playing" || c.Status == "ended"))
	if resend {
		// Tab reloaded or crashed: replay the current track from the last known position.
		nc := *cur
		nc.Started, nc.sentAt, nc.lastProgressAt = false, now, now
		np.cur = &nc
	}
	if err := r.persist(func(tx *store.Store) error { return tx.SaveRoom(context.Background(), r.id, np.row()) }); err != nil {
		return err
	}
	r.p = np
	switch {
	case resend:
		r.sendPlay(np.cur)
	case cur != nil && c.Status == "ended":
		return r.endCurrent("eof", false)
	case cur != nil: // same play_id, still playing: it is started, whatever we missed
		cur.lastProgressAt = now
		return r.playerStarted(cur.PlayID)
	default:
		r.startNext()
	}
	return nil
}

func (r *Room) playerStarted(playID string) error {
	cur := r.p.cur
	if cur == nil || playID != cur.PlayID || cur.Started {
		return nil
	}
	np := r.p
	nc := *cur
	nc.Started, nc.lastProgressAt = true, r.clock.Now()
	np.cur, np.failures = &nc, 0
	if err := r.persist(func(tx *store.Store) error { return tx.SaveRoom(context.Background(), r.id, np.row()) }); err != nil {
		return err
	}
	r.p = np
	slog.Info("play started", "play_id", playID)
	return nil
}

func (r *Room) playerProgress(c PlayerProgress) error {
	cur := r.p.cur
	if cur == nil || c.PlayID != cur.PlayID {
		return nil
	}
	now := r.clock.Now()
	cur.PositionS, cur.positionAt, cur.lastProgressAt = c.PositionS, now, now
	r.stalled = false
	return r.playerStarted(c.PlayID) // progress means playing, even if started was lost
}

func (r *Room) playerFailed(c PlayerFailed) error {
	cur := r.p.cur
	if cur == nil || c.PlayID != cur.PlayID {
		return nil
	}
	if err := r.endCurrent("failed", false); err != nil {
		return err
	}
	slog.Warn("play failed", "play_id", c.PlayID, "sub", cur.Owner, "code", c.Code)
	r.notify(cur.Owner, Notice{"error", "track_failed", cur.track.Title + " : " + failMessage(c.Code)})
	return nil
}

func failMessage(code string) string {
	switch code {
	case "101", "150":
		return "non intégrable, passé"
	case "100":
		return "vidéo introuvable, passé"
	}
	return "lecture impossible (code " + code + "), passé"
}

// tickPlayer handles the start timeout and stall detection.
func (r *Room) tickPlayer() error {
	cur := r.p.cur
	if cur == nil {
		r.startNext() // retry after a failed startNext
		return nil
	}
	now := r.clock.Now()
	if !cur.Started && now.Sub(cur.sentAt) >= r.cfg.StartTimeout {
		return r.startTimeout(cur)
	}
	if cur.Started && r.playerOnline && !r.stalled && now.Sub(cur.lastProgressAt) >= r.cfg.StallTimeout {
		r.stalled = true
		slog.Warn("player stalled", "room", r.id, "play_id", cur.PlayID)
		r.hub.NotifyAdmins(Notice{"error", "player_stalled", "le lecteur ne donne plus de nouvelles"})
	}
	return nil
}

// startTimeout puts the item back at the head of its owner's queue and the
// owner at the head of the rotation: a timeout consumes no turn and does not
// count for the breaker.
func (r *Room) startTimeout(cur *current) error {
	now := r.clock.Now()
	_, inGrace := r.disconnectedAt[cur.Owner]
	requeue := !cur.ownerDropped && (r.conns[cur.Owner] > 0 || inGrace) // not if the owner already left
	rot := r.rotation
	if requeue {
		rot = append([]string{cur.Owner}, Remove(rot, cur.Owner)...)
	}
	np := r.p
	np.cur = nil
	var id int64
	err := r.persist(func(tx *store.Store) error {
		ctx := context.Background()
		if err := tx.EndPlay(ctx, cur.PlayID, "timeout", now.Unix()); err != nil {
			return err
		}
		if requeue {
			var err error
			if id, err = tx.PushFrontQueueItem(ctx, r.id, cur.Owner, cur.TrackKey, now.Unix()); err != nil {
				return err
			}
			if err := tx.SetRotation(ctx, r.id, rot); err != nil {
				return err
			}
		}
		return tx.SaveRoom(ctx, r.id, np.row())
	})
	if err != nil {
		return err
	}
	if requeue {
		r.queues[cur.Owner] = append([]Item{{id, cur.track}}, r.queues[cur.Owner]...)
		r.rotation = rot
	}
	r.p = np
	r.votes = Votes{}
	slog.Warn("play timeout", "play_id", cur.PlayID, "sub", cur.Owner)
	r.hub.SendPlayer(PlayerOrder{Type: "stop", PlayID: cur.PlayID})
	r.startNext()
	return nil
}
