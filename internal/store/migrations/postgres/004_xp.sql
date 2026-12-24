-- See sqlite/010_xp.sql.
CREATE TABLE user_xp (
  user_sub TEXT PRIMARY KEY REFERENCES users(sub) ON DELETE CASCADE,
  xp BIGINT NOT NULL
);
INSERT INTO user_xp (user_sub, xp)
  SELECT u.sub, 10 * (SELECT COUNT(*) FROM plays p WHERE p.user_sub = u.sub AND p.end_reason = 'eof')
    + 50 * (SELECT COUNT(*) FROM achievements a WHERE a.user_sub = u.sub)
  FROM users u;
