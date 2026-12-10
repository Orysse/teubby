CREATE TABLE folders (
  id INTEGER PRIMARY KEY,
  user_sub TEXT NOT NULL REFERENCES users(sub) ON DELETE CASCADE,
  name TEXT NOT NULL,
  position INTEGER NOT NULL,
  created_at INTEGER NOT NULL,
  UNIQUE (user_sub, name)
);
-- track_key has no ON DELETE: a saved track can never be deleted from tracks.
CREATE TABLE folder_items (
  id INTEGER PRIMARY KEY,
  folder_id INTEGER NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
  track_key TEXT NOT NULL REFERENCES tracks(key),
  position INTEGER NOT NULL,
  added_at INTEGER NOT NULL,
  UNIQUE (folder_id, track_key)
);
