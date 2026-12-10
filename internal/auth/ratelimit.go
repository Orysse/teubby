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
	blockMul     = 5 // a /48 or /24 block gets 5 keys' worth of attempts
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

// blockKey is the coarser block behind a key: IPv6 by /48, IPv4 by /24
// ("" for a non-IP key, which has no block).
func blockKey(key string) string {
	a, err := netip.ParseAddr(key)
	switch {
	case err != nil:
		return ""
	case a.Is4():
		return netip.PrefixFrom(a, 24).Masked().String()
	}
	return netip.PrefixFrom(a, 48).Masked().String()
}

// evictOldest deletes the entry last used the longest ago. It is an O(n)
// scan run only when a table is full: a flood of new keys pushes stale ones
// out instead of locking everyone out.
func evictOldest[V any](m map[string]V, last func(V) time.Time) {
	var oldK string
	var oldT time.Time
	first := true
	for k, v := range m {
		if t := last(v); first || t.Before(oldT) {
			oldK, oldT, first = k, t, false
		}
	}
	delete(m, oldK)
}

func (l *Limiter) put(key string, h []time.Time) {
	if _, known := l.hits[key]; !known && len(l.hits) >= limitEntries {
		evictOldest(l.hits, func(h []time.Time) time.Time { return h[len(h)-1] })
	}
	l.hits[key] = h
}

// Allow counts one attempt for key: at most max per window per key (IPv6
// by /64), and blockMul*max per block (IPv6 /48, IPv4 /24).
func (l *Limiter) Allow(key string) bool {
	k, b := ipKey(key), blockKey(key)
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
	h := recent(l.hits[k], now, l.window)
	if len(h) >= l.max {
		return false
	}
	if b != "" {
		bh := recent(l.hits[b], now, l.window)
		if len(bh) >= blockMul*l.max {
			return false
		}
		l.put(b, append(bh, now))
	}
	l.put(k, append(h, now))
	return true
}

// Full reports whether key has no attempt left, without counting one. It
// ignores blocks: it is meant for a single non-IP key (a global budget).
func (l *Limiter) Full(key string) bool {
	now := l.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(recent(l.hits[ipKey(key)], now, l.window)) >= l.max
}
