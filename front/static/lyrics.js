// Lyrics of the track playing, from GET /api/lyrics/<source>:<id> (Navidrome, then LRCLIB).
// Text from upstream is untrusted: callers only ever set textContent.
const cache = new Map(); // key -> Promise<{synced?, plain?} | null>

export function lyricsFor(track) {
  if (!track) return Promise.resolve(null);
  const key = track.source + ':' + track.source_id;
  if (!cache.has(key)) {
    if (cache.size > 50) cache.clear();
    const p = fetch('/api/lyrics/' + encodeURIComponent(key), { credentials: 'same-origin' })
      .then((r) => (r.ok ? r.json() : null))
      .then((l) => (l && (l.synced?.length || l.plain?.trim()) ? l : null))
      .catch(() => null);
    p.then((l) => { if (!l) setTimeout(() => cache.delete(key), 60000); }); // retry misses later (upstream errors)
    cache.set(key, p);
  }
  return cache.get(key);
}

// Index of the line sung at pos seconds (-1 before the first).
export function lineAt(synced, pos) {
  let lo = 0, hi = synced.length - 1, i = -1;
  while (lo <= hi) {
    const m = (lo + hi) >> 1;
    if (synced[m].t <= pos) { i = m; lo = m + 1; } else hi = m - 1;
  }
  return i;
}
