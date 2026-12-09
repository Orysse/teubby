CREATE TABLE users (
  sub TEXT PRIMARY KEY,
  display_name TEXT NOT NULL,
  email TEXT,
  email_verified INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE TABLE players (
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL,
  token_hash BLOB NOT NULL UNIQUE,
  created_at INTEGER NOT NULL,
  revoked_at INTEGER
);
CREATE TABLE sessions (
  id_hash BLOB PRIMARY KEY,
  kind TEXT NOT NULL CHECK (kind IN ('user','player')),
  user_sub TEXT REFERENCES users(sub) ON DELETE CASCADE,
  player_id INTEGER REFERENCES players(id) ON DELETE CASCADE,
  csrf_token BLOB NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  absolute_expires_at INTEGER NOT NULL,
  CHECK ((kind = 'user' AND user_sub IS NOT NULL AND player_id IS NULL)
      OR (kind = 'player' AND player_id IS NOT NULL AND user_sub IS NULL))
);
CREATE TABLE tracks (
  key TEXT PRIMARY KEY,
  source TEXT NOT NULL CHECK (source IN ('yt','sc')),
  source_id TEXT NOT NULL,
  canonical_url TEXT NOT NULL,
  title TEXT NOT NULL,
  uploader TEXT,
  duration_s INTEGER NOT NULL,
  thumbnail_url TEXT,
  fetched_at INTEGER NOT NULL
);
CREATE TABLE queue_items (
  id INTEGER PRIMARY KEY,
  user_sub TEXT NOT NULL REFERENCES users(sub) ON DELETE CASCADE,
  track_key TEXT NOT NULL REFERENCES tracks(key),
  position INTEGER NOT NULL,
  added_at INTEGER NOT NULL,
  UNIQUE (user_sub, position)
);
CREATE TABLE rotation (
  user_sub TEXT PRIMARY KEY REFERENCES users(sub) ON DELETE CASCADE,
  position INTEGER NOT NULL UNIQUE
);
CREATE TABLE room (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  current_play_id TEXT,
  current_item_json TEXT,  -- morceau en cours, déjà retiré de la file
  paused INTEGER NOT NULL DEFAULT 0,
  consecutive_failures INTEGER NOT NULL DEFAULT 0,
  last_player_hello_at INTEGER
);
INSERT INTO room (id) VALUES (1);
CREATE TABLE plays (
  play_id TEXT PRIMARY KEY,
  track_key TEXT NOT NULL REFERENCES tracks(key),
  user_sub TEXT NOT NULL,
  started_at INTEGER NOT NULL,
  ended_at INTEGER,
  end_reason TEXT CHECK (end_reason IN ('eof','voted','skipped','failed','timeout','removed'))
);
CREATE INDEX plays_started_at ON plays(started_at);
