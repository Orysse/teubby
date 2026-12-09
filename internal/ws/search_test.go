package ws

import (
	"strconv"
	"testing"
	"time"
)

func TestRecentCacheBoundAndTTL(t *testing.T) {
	var c recentCache
	t0 := time.Unix(1_700_000_000, 0)
	for i := 0; i < recentMax+50; i++ {
		c.put("k"+strconv.Itoa(i), "v", t0.Add(time.Duration(i)*time.Millisecond))
	}
	if len(c.m) != recentMax {
		t.Fatalf("len %d", len(c.m))
	}
	if _, ok := c.get("k0", t0); ok {
		t.Error("oldest entry not evicted")
	}
	if v, ok := c.get("k549", t0.Add(time.Second)); !ok || v != "v" {
		t.Error("newest entry missing")
	}
	if _, ok := c.get("k549", t0.Add(recentTTL+time.Second)); ok {
		t.Error("expired entry returned")
	}
}

func TestCleanQuery(t *testing.T) {
	for q, ok := range map[string]bool{" a ": true, "": false, "  ": false, "a\nb": false, "\x00": false, "\xff": false} {
		if _, got := cleanQuery(q); got != ok {
			t.Errorf("cleanQuery(%q) = %v", q, got)
		}
	}
}
