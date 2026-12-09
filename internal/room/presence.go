package room

import (
	"log/slog"
	"time"
)

func (r *Room) clientConnected(c ClientConnected) {
	r.conns[c.Sub]++
	delete(r.disconnectedAt, c.Sub)
	r.names[c.Sub] = c.Name
	for _, n := range r.pending[c.Sub] {
		r.hub.Notify(c.Sub, n)
	}
	delete(r.pending, c.Sub)
	delete(r.pendingSince, c.Sub)
}

func (r *Room) clientDisconnected(sub string) {
	if r.conns[sub] > 1 {
		r.conns[sub]--
		return
	}
	delete(r.conns, sub)
	r.disconnectedAt[sub] = r.clock.Now()
}

// tickPresence drops members whose last connection closed more than the grace ago.
func (r *Room) tickPresence() {
	now := r.clock.Now()
	for sub, t := range r.disconnectedAt {
		if now.Sub(t) < r.cfg.PresenceGrace {
			continue
		}
		changed, err := r.dropMember(sub)
		if err != nil {
			continue // retried next tick
		}
		delete(r.disconnectedAt, sub)
		if changed {
			slog.Info("presence expired", "sub", sub)
			r.notify(sub, Notice{"warn", "queue_cleared", "ta file a été vidée"})
		}
	}
	for sub, t := range r.pendingSince { // bound the notices of users who never come back
		if now.Sub(t) > 24*time.Hour {
			delete(r.pending, sub)
			delete(r.pendingSince, sub)
		}
	}
}
