-- Allow the 'nd' source and store Navidrome's coverArt id. SQLite cannot alter a
-- CHECK, so tracks is rebuilt; FK checks are deferred to the commit, by which
-- time every referenced key exists again.
PRAGMA defer_foreign_keys = ON;
CREATE TABLE tracks_old AS SELECT * FROM tracks;
DROP TABLE tracks;
CREATE TABLE tracks (
  key TEXT PRIMARY KEY,
  source TEXT NOT NULL CHECK (source IN ('yt','sc','nd')),
  source_id TEXT NOT NULL,
  canonical_url TEXT NOT NULL,
  title TEXT NOT NULL,
  uploader TEXT,
  duration_s INTEGER NOT NULL,
  thumbnail_url TEXT,
  fetched_at INTEGER NOT NULL,
  cover_id TEXT
);
INSERT INTO tracks (key, source, source_id, canonical_url, title, uploader, duration_s, thumbnail_url, fetched_at)
  SELECT key, source, source_id, canonical_url, title, uploader, duration_s, thumbnail_url, fetched_at FROM tracks_old;
DROP TABLE tracks_old;
