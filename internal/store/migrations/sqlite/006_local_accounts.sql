-- Invite links for local accounts. Only SHA-256(token) is stored; the token is shown once.
CREATE TABLE invites (
  id INTEGER PRIMARY KEY,
  token_hash BLOB NOT NULL UNIQUE,
  created_by TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  max_uses INTEGER,            -- NULL: unlimited
  uses INTEGER NOT NULL DEFAULT 0,
  revoked_at INTEGER,
  note TEXT
);
-- Username/password accounts. sub = 'local:' || uuid; password_hash is an argon2id PHC string.
CREATE TABLE local_accounts (
  sub TEXT PRIMARY KEY REFERENCES users(sub) ON DELETE CASCADE,
  username TEXT NOT NULL UNIQUE,
  password_hash TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  invite_id INTEGER REFERENCES invites(id) ON DELETE SET NULL,
  failed_logins INTEGER NOT NULL DEFAULT 0,
  locked_until INTEGER
);
