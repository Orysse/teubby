-- See sqlite/009_achievements.sql.
CREATE TABLE achievements (
  user_sub TEXT NOT NULL REFERENCES users(sub) ON DELETE CASCADE,
  code TEXT NOT NULL,
  unlocked_at BIGINT NOT NULL,
  PRIMARY KEY (user_sub, code)
);
CREATE INDEX plays_user ON plays(user_sub, started_at);
