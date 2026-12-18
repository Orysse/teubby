-- A member's active playlist in a room: when their turn comes with an empty
-- queue, the folder item after last_position plays, wrapping to the first.
-- Deleting the folder (or the member, or the room) stops it.
CREATE TABLE active_playlists (
  room_id INTEGER NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
  user_sub TEXT NOT NULL REFERENCES users(sub) ON DELETE CASCADE,
  folder_id INTEGER NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
  last_position INTEGER NOT NULL DEFAULT 0, -- folder_items.position of the last track played
  PRIMARY KEY (room_id, user_sub)
);
CREATE INDEX active_playlists_folder ON active_playlists(folder_id);
