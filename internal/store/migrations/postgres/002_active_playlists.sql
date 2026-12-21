-- See sqlite/008_active_playlists.sql.
CREATE TABLE active_playlists (
  room_id BIGINT NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
  user_sub TEXT NOT NULL REFERENCES users(sub) ON DELETE CASCADE,
  folder_id BIGINT NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
  last_position BIGINT NOT NULL DEFAULT 0,
  PRIMARY KEY (room_id, user_sub)
);
CREATE INDEX active_playlists_folder ON active_playlists(folder_id);
