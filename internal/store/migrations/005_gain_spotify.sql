-- Player volume correction for Navidrome tracks, in dB (<= 0); NULL for yt and sc.
ALTER TABLE tracks ADD COLUMN gain_db REAL;
-- Per-user Spotify connection. refresh_enc = AES-256-GCM nonce || ciphertext, AAD = user_sub.
CREATE TABLE spotify_links (
  user_sub TEXT PRIMARY KEY REFERENCES users(sub) ON DELETE CASCADE,
  refresh_enc BLOB NOT NULL,
  spotify_id TEXT NOT NULL,
  display_name TEXT,
  created_at INTEGER,
  updated_at INTEGER
);
