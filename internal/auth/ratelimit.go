package auth

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// ClientIP returns the real client IP. X-Forwarded-For is only trusted when
// the direct peer is a trusted proxy, and then only its rightmost value (the
// one that proxy appended).
func ClientIP(r *http.Request, trusted []netip.Prefix) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	peer = peer.Unmap()
	for _, p := range trusted {
		if !p.Contains(peer) {
			continue
		}
		xff := r.Header.Values("X-Forwarded-For")
		if len(xff) == 0 {
			break
		}
		parts := strings.Split(xff[len(xff)-1], ",")
		if a, err := netip.ParseAddr(strings.TrimSpace(parts[len(parts)-1])); err == nil {
			return a.Unmap().String()
		}
		break
	}
	return peer.String()
}

const (
	limitHits    = 5
	limitWindow  = time.Minute
	limitEntries = 10000
)

// Limiter is a sliding window of max attempts per window per key.
type Limiter struct {
	Now       func() time.Time
	max       int
	window    time.Duration
	mu        sync.Mutex
	hits      map[string][]time.Time
	lastPurge time.Time
}

// NewLimiter allows 5 attempts per minute (player login).
func NewLimiter() *Limiter { return NewLimiterN(limitHits, limitWindow) }

func NewLimiterN(max int, window time.Duration) *Limiter {
	return &Limiter{Now: time.Now, max: max, window: window, hits: map[string][]time.Time{}}
}

func recent(h []time.Time, now time.Time, window time.Duration) []time.Time {
	out := h[:0:0]
	for _, t := range h {
		if now.Sub(t) < window {
			out = append(out, t)
		}
	}
	return out
}

// ipKey groups IPv6 addresses by /64, the smallest block a host may be given;
// anything else (IPv4, non-IP) is kept as is.
func ipKey(key string) string {
	if a, err := netip.ParseAddr(key); err == nil && a.Is6() {
		return netip.PrefixFrom(a, 64).Masked().String()
	}
	return key
}

func (l *Limiter) Allow(key string) bool {
	key = ipKey(key)
	now := l.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.lastPurge) >= limitWindow {
		for k, h := range l.hits {
			if len(recent(h, now, l.window)) == 0 {
				delete(l.hits, k)
			}
		}
		l.lastPurge = now
	}
	h, known := l.hits[key]
	if !known && len(l.hits) >= limitEntries {
		return false // fail closed when the table is full
	}
	h = recent(h, now, l.window)
	if len(h) >= l.max {
		l.hits[key] = h
		return false
	}
	l.hits[key] = append(h, now)
	return true
}
