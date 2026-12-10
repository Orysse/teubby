-- Multi-room. Room 1 ("default") takes every existing row; every user becomes
-- one of its members. SQLite cannot add a NOT NULL foreign key column, so the
-- room-scoped tables are rebuilt (new table, copy, drop, rename). Only players
-- has an inbound foreign key (sessions.player_id ON DELETE CASCADE): dropping
-- it would delete the player sessions, so they are saved and put back.
PRAGMA defer_foreign_keys = ON;

CREATE TABLE rooms (
  id INTEGER PRIMARY KEY,
  slug TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
INSERT INTO rooms (id, slug, name, created_at) VALUES (1, 'default', 'Salle', CAST(strftime('%s', 'now') AS INTEGER));

CREATE TABLE room_members (
  room_id INTEGER NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
  user_sub TEXT NOT NULL REFERENCES users(sub) ON DELETE CASCADE,
  role TEXT NOT NULL CHECK (role IN ('member','manager')),
  joined_at INTEGER NOT NULL,
  PRIMARY KEY (room_id, user_sub)
);
CREATE INDEX room_members_user ON room_members(user_sub);
INSERT INTO room_members (room_id, user_sub, role, joined_at) SELECT 1, sub, 'member', created_at FROM users;

-- Room invite links. Only SHA-256(token) is stored; the token is shown once.
CREATE TABLE room_invites (
  id INTEGER PRIMARY KEY,
  room_id INTEGER NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
  token_hash BLOB NOT NULL UNIQUE,
  created_by TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  max_uses INTEGER,            -- NULL: unlimited
  uses INTEGER NOT NULL DEFAULT 0,
  revoked_at INTEGER,
  note TEXT
);

-- An account invite may also join a room.
ALTER TABLE invites ADD COLUMN room_id INTEGER REFERENCES rooms(id) ON DELETE SET NULL;

CREATE TABLE queue_items_new (
  id INTEGER PRIMARY KEY,
  room_id INTEGER NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
  user_sub TEXT NOT NULL REFERENCES users(sub) ON DELETE CASCADE,
  track_key TEXT NOT NULL REFERENCES tracks(key),
  position INTEGER NOT NULL,
  added_at INTEGER NOT NULL,
  UNIQUE (room_id, user_sub, position)
);
INSERT INTO queue_items_new (id, room_id, user_sub, track_key, position, added_at)
  SELECT id, 1, user_sub, track_key, position, added_at FROM queue_items;
DROP TABLE queue_items;
ALTER TABLE queue_items_new RENAME TO queue_items;

CREATE TABLE rotation_new (
  room_id INTEGER NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
  user_sub TEXT NOT NULL REFERENCES users(sub) ON DELETE CASCADE,
  position INTEGER NOT NULL,
  PRIMARY KEY (room_id, user_sub),
  UNIQUE (room_id, position)
);
INSERT INTO rotation_new (room_id, user_sub, position) SELECT 1, user_sub, position FROM rotation;
DROP TABLE rotation;
ALTER TABLE rotation_new RENAME TO rotation;

-- Per-room state, formerly the singleton room row.
CREATE TABLE room_state (
  room_id INTEGER PRIMARY KEY REFERENCES rooms(id) ON DELETE CASCADE,
  current_play_id TEXT,
  current_item_json TEXT,  -- morceau en cours, déjà retiré de la file
  paused INTEGER NOT NULL DEFAULT 0,
  consecutive_failures INTEGER NOT NULL DEFAULT 0,
  last_player_hello_at INTEGER
);
INSERT INTO room_state (room_id, current_play_id, current_item_json, paused, consecutive_failures, last_player_hello_at)
  SELECT 1, current_play_id, current_item_json, paused, consecutive_failures, last_player_hello_at FROM room WHERE id = 1;
INSERT OR IGNORE INTO room_state (room_id) VALUES (1);
DROP TABLE room;

CREATE TABLE plays_new (
  play_id TEXT PRIMARY KEY,
  room_id INTEGER NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
  track_key TEXT NOT NULL REFERENCES tracks(key),
  user_sub TEXT NOT NULL,
  started_at INTEGER NOT NULL,
  ended_at INTEGER,
  end_reason TEXT CHECK (end_reason IN ('eof','voted','skipped','failed','timeout','removed'))
);
INSERT INTO plays_new (play_id, room_id, track_key, user_sub, started_at, ended_at, end_reason)
  SELECT play_id, 1, track_key, user_sub, started_at, ended_at, end_reason FROM plays;
DROP TABLE plays;
ALTER TABLE plays_new RENAME TO plays;
CREATE INDEX plays_started_at ON plays(started_at);

-- One kiosk per room; deleting the room deletes its players (and, by cascade, their sessions).
CREATE TEMP TABLE player_sessions AS SELECT * FROM sessions WHERE kind = 'player';
CREATE TABLE players_new (
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL,
  token_hash BLOB NOT NULL UNIQUE,
  created_at INTEGER NOT NULL,
  revoked_at INTEGER,
  room_id INTEGER NOT NULL REFERENCES rooms(id) ON DELETE CASCADE
);
INSERT INTO players_new (id, name, token_hash, created_at, revoked_at, room_id)
  SELECT id, name, token_hash, created_at, revoked_at, 1 FROM players;
DROP TABLE players;
ALTER TABLE players_new RENAME TO players;
INSERT INTO sessions SELECT * FROM temp.player_sessions;
DROP TABLE temp.player_sessions;
