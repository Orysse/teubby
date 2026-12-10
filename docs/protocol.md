# Teubby protocol (v1)

This is the contract between the Go server (teubby-back) and the front (teubby-front: client page and player page).
The WebSocket source of truth is `internal/ws/protocol.go`; the HTTP routes are in `internal/httpapi/routes.go`.

## HTTP routes and who serves them

Both images share one public host; the gateway routes by path.

| Method | Path | Served by | Behaviour |
|---|---|---|---|
| GET | `/` | front | client page (`index.html`) |
| GET | `/player` | front | player page |
| GET | `/player/login` | front | player login form |
| GET | `/static/…` | front | JS, CSS, fonts |
| GET | `/api/session` | back | see below |
| GET | `/api/prelogin` | back | see below |
| POST | `/player/login` | back | form `csrf`, `token`; double-submit check against the `teubby_csrf_pre` cookie; 303 to `/player` with the `teubby_player` cookie, 403 on bad CSRF, 401 on bad token, 429 when rate-limited |
| GET | `/auth/login`, `/auth/callback` | back | OIDC code flow; the callback redirects to `/` |
| POST | `/auth/local/login`, `/auth/local/register`, `/auth/local/password` | back | local accounts, JSON, see [Local accounts](#local-accounts) |
| POST | `/auth/local/invite` | back | invite check, see [Local accounts](#local-accounts) |
| GET | `/join#code=…` | front | invite landing page (registration form); the code is in the fragment, so it never reaches a server or its logs |
| POST | `/auth/logout` | back | form field `csrf` = the user session's token; 303 to `/`, 403 on bad CSRF |
| GET | `/auth/spotify/login`, `/auth/spotify/callback` | back | per-user Spotify connection, see below (only mounted when Spotify connect is enabled, 404 otherwise) |
| GET | `/ws/client`, `/ws/player` | back | WebSockets, below |
| GET | `/api/nd/stream/{id}` | back | Navidrome audio for the player, see below |
| GET | `/api/nd/cover/{id}` | back | Navidrome cover, see below |
| GET | `/healthz` | back | JSON health, 503 if the DB is down |

All back responses carry `X-Content-Type-Options: nosniff`, `Referrer-Policy`, HSTS and a deny-all CSP. The JSON endpoints send `Cache-Control: no-store`.

### `GET /api/session`

Tells a page which session the browser holds (cookies only, `credentials: 'same-origin'`). A user session wins when both cookies are present.

| Session | Status | Body |
|---|---|---|
| user (`teubby_session`) | 200 | `{"kind":"user","csrf":"<token>","local":false}`: the per-session token, to put in the logout form's `csrf` field (and in `X-CSRF-Token` for `/auth/local/password`). A local account gets `"local":true,"username":"<username>"`: show "changer le mot de passe" |
| player (`teubby_player`) | 200 | `{"kind":"player"}` |
| none, expired or revoked | 401 | `{"error":"unauthorized"}` |
| database error | 503 | `{"error":"unavailable"}` (not a logout: retry) |

The client page goes to `/auth/login` unless it gets `kind: "user"`. The player page goes to `/player/login` on 401.

### `GET /api/nd/stream/{id}`

Proxies Navidrome's `rest/stream?id=<id>&format=raw` for the player's `<audio>` element. Requires a **player** session (otherwise 401, a user session included). `{id}` must be the `source_id` of the current track with source `nd`, otherwise 404 (also when Navidrome is not configured). The `Range` request header is forwarded; only the status (200 or 206) and `Content-Type`, `Content-Length`, `Content-Range`, `Accept-Ranges` come back, with `Cache-Control: no-store`. An upstream error, redirect or non-audio answer gives 502.

### `GET /api/nd/cover/{id}`

Proxies the 300 px cover of a Navidrome song (`rest/getCoverArt`). Requires a user or player session (otherwise 401). `{id}` must be a song stored by the server (in a queue, a folder, the history) or returned by a search in the last 10 minutes, otherwise 404 (also when Navidrome is not configured). The answer must be an image (not SVG), otherwise 502. `Cache-Control: private, max-age=86400`.

### `GET /auth/spotify/login` and `GET /auth/spotify/callback`

Connect the user's Spotify account (authorization code flow with PKCE S256, scopes `playlist-read-private playlist-read-collaborative`) so `playlist.import` can read their private and collaborative playlists. Enabled only with the Spotify app credentials **and** `TEUBBY_TOKEN_KEY_FILE`; otherwise these routes are 404 and the `spotify.*` commands answer `source_disabled`. The page reaches `/auth/spotify/login` by a plain navigation (a link), not `fetch`.

- `login` needs a user session (otherwise 302 to `/auth/login`). It sets the `teubby_sp` cookie (HttpOnly, Secure, SameSite=Lax, Path=/auth/spotify, 10 min) and redirects to `https://accounts.spotify.com/authorize` with `client_id`, `response_type=code`, `redirect_uri` (`<origin>/auth/spotify/callback`), `scope`, `state`, `code_challenge` and `code_challenge_method=S256`. The cookie is encrypted with the token key (AES-256-GCM) and holds the state, the PKCE verifier, an expiry and a hash of the session that started the flow.
- `callback` deletes the cookie in every case and needs a user session (otherwise 302 to `/auth/login`). It checks the cookie (decrypts, not expired, same session), then the `state` (constant time), and only then Spotify's `error`. It exchanges the code (client secret + verifier), reads `/v1/me` and stores the refresh token encrypted. It redirects to `/?spotify=connected`, or to `/?spotify=error` on any failure; the cause is only logged, tokens and codes never are. Every tab of the user then gets a `spotify` message.

Disconnecting (`spotify.disconnect`) deletes the stored token; Spotify's API cannot revoke a grant, so the user removes the app themselves at <https://www.spotify.com/account/apps/>.

### `GET /api/prelogin`

Sets the pre-login CSRF cookie `teubby_csrf_pre` (random, HttpOnly, Secure, SameSite=Strict, Path=/player/login, 10 min) and returns the same value as `{"csrf":"<token>"}`. The player login page puts it in the form's hidden `csrf` field before submitting to `POST /player/login`.

`GET /api/prelogin?for=local` does the same for the local login and registration forms: cookie `teubby_csrf_local`, Path=/auth/local, same flags. The page sends the value in the `X-CSRF-Token` header. Any other `for` value gets 400 `{"error":"bad_request"}`. Each cookie is only sent to its own path, so one token cannot be replayed on the other form.

## Local accounts

Username/password accounts for people outside the OIDC provider. Nobody can sign up without an invite link, and only admins (OIDC admins) can create invites. **A local account is never admin**: `IsAdmin` is false for any `local:` sub, even when `TEUBBY_ADMINS` lists it. The OIDC callback refuses any IdP subject that starts with `local:`.

Every endpoint takes and returns JSON (`Cache-Control: no-store`). Request bodies are capped at 4 KiB, and unknown fields get 400 `bad_request`. Every POST needs:
- an `Origin` header exactly equal to the public origin;
- an `X-CSRF-Token` header. For login, invite check and register it must match the `teubby_csrf_local` cookie (double submit). For password it must be the session's own token, from `/api/session`.

Otherwise the answer is 403 `{"error":"forbidden"}`.

| Request | Success | Errors |
|---|---|---|
| `POST /auth/local/login` `{"username","password"}` | 204 + `teubby_session` cookie | 401 `invalid_credentials`, 429 `rate_limited`, 503 `busy` |
| `POST /auth/local/invite` `{"code"}` | 200 `{"valid":true,"expires_at":<unix s>}` | 404 `{"valid":false}`, 429 `rate_limited` |
| `POST /auth/local/register` `{"code","username","display_name","password"}` | 201 + `teubby_session` cookie | 400 `invalid_username`, `invalid_display_name`, `weak_password`, `invalid_invite`; 409 `username_taken`, `display_name_taken`; 429 `rate_limited`; 503 `busy` |
| `POST /auth/local/password` `{"current_password","new_password"}` | 204 + a new `teubby_session` cookie | 401 `unauthorized` (no session), 401 `invalid_credentials` (wrong current password), 403 `forbidden` (bad CSRF/Origin, or not a local account), 400 `weak_password`, 429 `rate_limited`, 503 `busy` |

Rules:
- **Username**: trimmed and lowercased, then `^[a-z0-9][a-z0-9._-]{2,31}$`. `admin`, `root`, `teubby` and `system` are reserved. Login lowercases too.
- **Display name**: trimmed, 1 to 40 characters, no control or format characters (Unicode Cf: bidi overrides such as U+202E, zero-width characters). At registration it must differ (ignoring case) from every existing user's display name, otherwise 409 `display_name_taken`.
- **Password**: 10 to 128 characters (counted in Unicode characters, not bytes), not equal to the username (ignoring case), and not on an embedded list of common passwords (ignoring case). There are no composition rules.
- **Invite**: not expired, not revoked, and `uses < max_uses` (null means unlimited). Registration increments `uses` in the same transaction that creates the account. Registrations are serialized, so a single-use invite creates exactly one account.

Flows:
- **Invite**: an admin sends `invite.create` and gets `<origin>/join#code=<token>`. The front's `/join` page reads the code from `location.hash`, calls `GET /api/prelogin?for=local`, then `POST /auth/local/invite`, then `POST /auth/local/register`.
- **Login**: `GET /api/prelogin?for=local`, then `POST /auth/local/login`. On 204, navigate to `/`.
- Login and registration rotate the session: a `teubby_session` the browser already holds is deleted, its sockets close with 4003, and a new session is issued. Login and registration also clear `teubby_csrf_local`.
- **Password change**: every session of the user is deleted and a new one is issued for this browser. The page must reload after the 204. Its socket, and those of the user's other devices, close with 4003 at the next session check (within 5 s).
- **On 4003**, a local user's page goes to its own login form, not `/auth/login`.

Limits and parameters:
- **IP rate limits** (sliding windows, IPv6 grouped by /64, real IP through `TEUBBY_TRUSTED_PROXIES`; each IPv6 /48 and IPv4 /24 also gets 5 times the per-IP limit; when the 10,000-entry table is full the stalest entry is evicted):
  - login and password change: 10 per minute;
  - invite check: 10 per minute;
  - registration: 5 per hour. Only attempts that pass the input rules count, so a typo in the form does not use up the budget.
- **Global failure budget**: 60 failed logins per minute across all IPs. Once spent, logins get 429 `rate_limited` without hashing.
- **Lockout** (per username and source, the source being the IP by /64 for IPv6 and /32 for IPv4, kept in memory): 5 consecutive wrong passwords from one source lock that source out of that username for 15 min. Every further 5 failures doubles the lock, up to 24 h. The right password from another source still works. A successful login from the source resets its counter. While locked, every attempt (even with the right password) gets the same `invalid_credentials` after the same hash work, and does not add to the counter. The server logs the reason (`unknown_user`, `locked`, `wrong_password`), never the password, and never an unknown username.
- **Hashing**: argon2id with m=64 MiB, t=3, p=1, a 16-byte salt and a 32-byte key, stored as a PHC string (`$argon2id$v=19$m=65536,t=3,p=1$<salt>$<hash>`, unpadded base64). The parameters live in the string. A login whose hash has other parameters rehashes with the current ones. Login and registration run at most 2 hashes at once (2 × 64 MiB); password changes have 1 more slot of their own. A request that waits more than 2 s for a slot gets 503 `busy`.
- **Unknown usernames** are verified against a fixed dummy hash, so they cost the same as known ones and get the same 401.

Threat notes:
- Login and register CSRF use a double-submit cookie. It only stops cross-site forms; the IP rate limits and the lockout are what stop scripted guessing.
- `username_taken` tells whoever holds a valid invite that the username exists. This is needed for registration, and it is rate-limited.
- The lockout is per source, so an attacker can only lock themselves out. The global failure budget, though, lets someone sending 60 wrong passwords a minute delay every local login.
- Invite tokens are 256-bit random values. Only their SHA-256 is stored, and the link is shown once. Anyone holding a link can register until it expires, runs out of uses or is revoked.
- Deleting an account (`account.delete`) deletes its users row. The cascade removes the account, its sessions, queue, rotation slot, folders and Spotify link. The room drops it as on a `leave`, and its sockets close with 4003. Its play history rows stay until the retention purge.

## WebSocket connection

| Route | Page | Session |
|---|---|---|
| `/ws/client` | client (`GET /`) | user cookie `teubby_session` |
| `/ws/player` | player (`GET /player`) | player cookie `teubby_player` |

Opening checks, in this order:
1. a valid session of the right kind, otherwise HTTP 401;
2. an `Origin` header exactly equal to the public origin, otherwise HTTP 403.

Every message is a JSON text frame `{"v":1,"type":"...", ...}`.
- Unknown fields, unknown types or a type sent on the wrong socket get an `error` with code `bad_request`.
- Any `v` other than 1 gets an `error` with code `incompatible_version`, then the socket closes. The page must reload.
- Messages are limited to 16 KiB and 10 per second per connection.
- The server pings every 20 s and drops a connection that does not answer within 40 s.

Times: `server_time` and `position_at` are Unix **milliseconds** from the server clock. `position_s` and `start_s` are seconds (float).

### Close codes

| Code | Meaning | Page behaviour |
|---|---|---|
| 1001 | server shutdown | reconnect |
| 1008 | rate limit, or `incompatible_version` | reconnect (reload the page on `incompatible_version`) |
| 1009 | message larger than 16 KiB | reconnect |
| 4001 | `replaced`: another player connected | player: **do not reconnect**, show "remplacé" |
| 4003 | `revoked`: session deleted, expired, revoked or logged out, password changed, account deleted | **do not reconnect**; client: go to `/auth/login` (a local account: to the local login form) |
| other (1006, …) | network loss, slow consumer | reconnect after 1 to 30 s with jitter |

## Server → client

### `state`
Sent on connection and after every change. Always render the last `state` received on the current connection.
```json
{"v":1,"type":"state","server_time":1765300000123,
 "me":{"sub":"alice","name":"Alice","is_admin":false,"in_rotation":true},
 "now":{"play_id":"9f2c…32 hex","owner":{"sub":"bob","name":"Bob"},"position_s":42.5,"position_at":1765299998000,
        "track":{"source":"yt","source_id":"dQw4w9WgXcQ","title":"…","uploader":"…","duration_s":213,
                 "thumbnail_url":"https://i.ytimg.com/…","url":"https://www.youtube.com/watch?v=dQw4w9WgXcQ"}},
 "rotation":[{"sub":"chloe","name":"Chloé","queue_len":2,"next":{"source":"sc","source_id":"1234","title":"…","uploader":"…","duration_s":240,"thumbnail_url":"","url":"…"}},
             {"sub":"alice","name":"Alice","queue_len":0,"next":null}],
 "my_queue":[{"item_id":12,"track":{"source":"yt","source_id":"…","title":"…","uploader":"…","duration_s":180,"thumbnail_url":"","url":"…"}}],
 "vote":{"count":1,"threshold":4,"voters":["Chloé"],"i_voted":false},
 "room":{"paused":false,"player_online":true,"player_stalled":false}}
```
- `now` is `null` when nothing plays. `rotation` is in play order: the first entry is served next.
- `rotation[].next` is the head of that person's queue (same shape as `now.track` and `my_queue[].track`), or `null` when their queue is empty. The page computes ETAs itself from `duration_s`. The player's `state` carries it too.
- "dans N morceaux": count the members before you in `rotation`, plus 1 if `now` is not yours.
- `me.grace_remaining_s` only appears while the server counts you as disconnected.
- `vote.threshold` is a strict majority of the eligible voters: `n/2 + 1` (integer division), where `n` counts the rotation members with a non-empty queue, minus the owner of the current track. Only they can vote; presence does not matter. A vote stops counting when its voter leaves the rotation (queue emptied, `leave`, presence expiry, admin clear), and the threshold is rechecked after every change. With nobody eligible, `threshold` is 1 and nobody can vote.
- `vote.voters` holds display names.
- Mirror position: `now.position_s + (server_time − now.position_at)/1000`. Correct for the gap between your clock and `server_time` when you receive the message, and seek again when you drift by more than 2 s.

### `folders`
Sent on connection, then to every connection of the user (all tabs) after each `folder.*` command that succeeds, except `folder.to_queue`. It is the user's own folders, ordered by position, and carries the whole list each time.
```json
{"v":1,"type":"folders","folders":[{"id":1,"name":"Chill","items":[{"entry_id":5,"track":{"source":"yt","source_id":"dQw4w9WgXcQ","title":"…","uploader":"…","duration_s":213,"thumbnail_url":"…","url":"…"}}]}]}
```
Folders are private and are not room state. Limits: 20 folders per user and 200 items per folder (`TEUBBY_MAX_FOLDERS`, `TEUBBY_MAX_FOLDER_ITEMS`); a name is trimmed, 1 to 40 characters, with no control character, and unique per user. Saved tracks are never purged from the database.

### `import_progress` and `import_done`
Playlist import (see [Importing a playlist](#importing-a-playlist)), sent to every connection of the user. `import_progress` comes when the job starts, then at most every second or every 5 tracks, and again on every new connection while the job runs: the page rebuilds its job rows from it. There, `unmatched` is a count.
```json
{"v":1,"type":"import_progress","job_id":"…","folder_id":3,"name":"Ma playlist","source":"dz","total":120,"done":40,"matched":37,"unmatched":3}
{"v":1,"type":"import_done","job_id":"…","folder_id":3,"name":"Ma playlist","total":120,"matched":110,"unmatched":[{"artist":"…","title":"…"}],"truncated":false,"cancelled":false}
```
`source` is `yt`, `dz` or `sp`. `total` counts the tracks processed, after the cap. `truncated` means the playlist had more tracks than the folder limit (or the folder filled up meanwhile). `cancelled` means `playlist.import_cancel`, the folder was deleted, or the server stopped. While a job runs, `folders` is re-sent at most every 2 s as items arrive, and once at the end, before `import_done`.

### `spotify`
The user's Spotify connection. Sent on connection, then to every connection of the user after a connect, a `spotify.disconnect`, or when Spotify revoked the access.
```json
{"v":1,"type":"spotify","enabled":true,"connected":true,"name":"Alice"}
```
`enabled` is false when the server has no Spotify connect (`connected` is then false and `name` empty). `name` is the Spotify display name, or the Spotify user id when there is none.

### `spotify_playlists`
Reply to `spotify.playlists`, to the connection that sent it: the user's own, followed and collaborative playlists (`GET /v1/me/playlists`), at most 200, in Spotify's order.
```json
{"v":1,"type":"spotify_playlists","request_id":"sp1","playlists":[{"id":"37i9dQZF1DXcBWIGoYBM5M","name":"Ma playlist","owner":"Alice","tracks":42,"public":false}]}
```
`id` is always 22 base62 characters (other entries are skipped): import one with `playlist.import` and `url` = `https://open.spotify.com/playlist/<id>`. `owner` is the owner's display name (or id). `tracks` is Spotify's count, before the import skips local files and episodes.

### `invite_created`, `invites` and `accounts` (admins only)

Replies to the admin commands, with the command's `request_id`:
```json
{"v":1,"type":"invite_created","request_id":"i1","id":4,"url":"https://teubby.example/join#code=<token>","expires_at":1767225600,"max_uses":5}
{"v":1,"type":"invites","request_id":"i2","invites":[{"id":4,"created_by_name":"Alice","created_at":1766620800,"expires_at":1767225600,"max_uses":5,"uses":1,"revoked":false,"note":"stagiaires"}]}
{"v":1,"type":"accounts","request_id":"a1","accounts":[{"sub":"local:6f1c…","username":"zoe","display_name":"Zoé","created_at":1766620900,"invite_note":"stagiaires"}]}
```
`url` holds the token: it is shown **once** and never stored in clear (the server keeps only its SHA-256). `max_uses` is `null` for unlimited. `invites` is newest first. `invite.revoke` is answered by `invites`, and `account.delete` by `accounts`.

### `search_results`
Reply to `search`, to the connection that sent it.
```json
{"v":1,"type":"search_results","request_id":"s1","source":"yt","results":[{"key":"yt:dQw4w9WgXcQ","track":{"source":"yt","source_id":"dQw4w9WgXcQ","title":"…","uploader":"…","duration_s":213,"thumbnail_url":"https://i.ytimg.com/…","url":"https://www.youtube.com/watch?v=dQw4w9WgXcQ"}}]}
```
`track` has the usual shape; `duration_s` is 0 when the search did not give it. At most 10 results for `yt` and `sc`, 20 for `nd`. Results are not checked yet (embeddable, live, preview): adding one runs the full checks, so it can still fail with the `queue.add` error codes. Pass `key` as `track` to `queue.add` or `folder.add`.

### `notice`
```json
{"v":1,"type":"notice","level":"warn","code":"queue_cleared","message":"ta file a été vidée"}
```
`level`: `info`, `warn` or `error`. Codes: `track_failed` (to the owner), `queue_cleared` (to the person; delivered at the next connection if they were away), `player_stalled` and `breaker_tripped` (connected admins), `long_track` (the sender, after adding a track over 10 min), `folder_queued` (level `info`, reply to `folder.to_queue` without `entry_id`: how many tracks were added), `spotify_disconnected` (level `warn`, to the user: Spotify refused the refresh token, the link was deleted; a `spotify` message follows)

### `error`
Reply to a command that failed. `request_id` echoes the command's `request_id` (empty if there was none).
```json
{"v":1,"type":"error","request_id":"r-17","code":"queue_full","message":"ta file est pleine"}
```

| Cause | `code` |
|---|---|
| URL outside the allowlist; unsupported playlist link; a Deezer short link (`link.deezer.com`, with its own message) | `invalid_url` |
| live or premiere | `live_not_allowed` |
| embedding forbidden | `not_embeddable` |
| no duration, video unavailable | `unavailable` |
| SoundCloud preview only | `preview_only` |
| yt-dlp timeout or broken | `resolver_unavailable` |
| queue limit (30), also for `folder.to_queue` when nothing could be added | `queue_full` |
| unknown item or stale `play_id` | `not_found` |
| missing rights (including the `invite.*` and `account.*` commands for non-admins) | `forbidden` |
| vote impossible: the voter is not in the rotation, has an empty queue, or owns the current track | `vote_not_allowed` |
| server busy, a `queue.add` or `folder.add` already running for this user, or a `search` already running for this user, or a `playlist.import` already running for this user | `busy` |
| `nd` used while Navidrome is not configured (`search`, `queue.add`, `folder.add`); a Spotify playlist while Spotify is not configured; `spotify.playlists` or `spotify.disconnect` while Spotify connect is not enabled | `source_disabled` |
| `spotify.playlists` without a Spotify connection; `spotify.playlists` or a Spotify `playlist.import` when Spotify just revoked the access | `spotify_not_connected` |
| playlist unknown, private or empty; a Spotify editorial or algorithmic playlist (blocked for new Spotify apps) | `playlist_unavailable` |
| protocol version | `incompatible_version` |
| malformed or unknown message, invalid track key, both or neither of `url` and `track`, invalid `search` (unknown source, query empty after trimming, over 100 characters or with control characters) | `bad_request` |
| a folder command on a missing folder or entry, or another user's folder; an `sc` key that is neither stored nor in a recent search | `not_found` |
| 20 folders already (also for `playlist.import`, which creates one) | `folder_limit` |
| 200 items already in the folder | `folder_full` |
| the user already has a folder with this name | `name_taken` |
| folder name empty, over 40 characters or with control characters | `invalid_name` |
| database write failed | `internal_error` |

## Client → server

`request_id` is a free string chosen by the page. It is required on `queue.add`, `queue.remove` and `search` and optional elsewhere (it is echoed in `error`).

| `type` | Example | Rights |
|---|---|---|
| `queue.add` | `{"v":1,"type":"queue.add","request_id":"r1","url":"https://youtu.be/dQw4w9WgXcQ"}` or `…,"track":"nd:2kU5YVK0cM1xgD6Ckzu1Xb"}` | any user |
| `search` | `{"v":1,"type":"search","request_id":"s1","source":"yt","query":"never gonna"}` | any user, one at a time |
| `queue.remove` | `{"v":1,"type":"queue.remove","request_id":"r2","item_id":12}` | item owner or admin |
| `vote.skip` | `{"v":1,"type":"vote.skip","play_id":"9f2c…"}` | in the rotation with a non-empty queue, not the track owner (admins too) |
| `vote.unskip` | `{"v":1,"type":"vote.unskip","play_id":"9f2c…"}` | voter |
| `skip` | `{"v":1,"type":"skip","play_id":"9f2c…"}` | track owner or admin |
| `leave` | `{"v":1,"type":"leave"}` | yourself: leaves the rotation, deletes your queue |
| `admin.pause` | `{"v":1,"type":"admin.pause"}` | admin |
| `admin.resume` | `{"v":1,"type":"admin.resume"}` | admin (also resets the failure breaker) |
| `admin.clear_queue` | `{"v":1,"type":"admin.clear_queue","user_sub":"bob"}` | admin |
| `folder.create` | `{"v":1,"type":"folder.create","name":"Chill"}` | any user (own folders) |
| `folder.rename` | `{"v":1,"type":"folder.rename","folder_id":1,"name":"Calme"}` | folder owner |
| `folder.delete` | `{"v":1,"type":"folder.delete","folder_id":1}` | folder owner |
| `folder.add` | `{"v":1,"type":"folder.add","folder_id":1,"track":"yt:dQw4w9WgXcQ"}` or `…,"url":"https://youtu.be/dQw4w9WgXcQ"}` | folder owner |
| `folder.remove` | `{"v":1,"type":"folder.remove","folder_id":1,"entry_id":5}` | folder owner |
| `folder.to_queue` | `{"v":1,"type":"folder.to_queue","folder_id":1,"entry_id":5}` or without `entry_id` | folder owner |
| `playlist.import` | `{"v":1,"type":"playlist.import","request_id":"p1","url":"https://www.deezer.com/fr/playlist/908622995"}` | any user, one at a time |
| `playlist.import_cancel` | `{"v":1,"type":"playlist.import_cancel","job_id":"…"}` | job owner (`not_found` otherwise) |
| `spotify.playlists` | `{"v":1,"type":"spotify.playlists","request_id":"sp1"}` | any user with a Spotify connection, one at a time |
| `spotify.disconnect` | `{"v":1,"type":"spotify.disconnect"}` | yourself: deletes your link and the server's cached token |
| `invite.create` | `{"v":1,"type":"invite.create","request_id":"i1","days":7,"max_uses":null,"note":"stagiaires"}` | admin. `days` 1 to 90 (default 7); `max_uses` `null` (unlimited) or 1 to 1000; `note` up to 60 characters, no control characters. Otherwise `bad_request` |
| `invite.list` | `{"v":1,"type":"invite.list","request_id":"i2"}` | admin |
| `invite.revoke` | `{"v":1,"type":"invite.revoke","request_id":"i3","id":4}` | admin (`not_found` for an unknown id) |
| `account.list` | `{"v":1,"type":"account.list","request_id":"a1"}` | admin |
| `account.delete` | `{"v":1,"type":"account.delete","request_id":"a2","sub":"local:6f1c…"}` | admin; `local:` subs only (`bad_request` otherwise, `not_found` if unknown). Deletes the account, its sessions, queue (as a `leave`), folders and Spotify link, and closes its sockets with 4003 |

Success has no direct reply: the next `state` shows the result. Folder commands are answered by a `folders` message instead, `search` by `search_results`, `playlist.import` by `import_progress` (or an `error` if the playlist cannot be read), `playlist.import_cancel` by `import_done`, `spotify.playlists` by `spotify_playlists`, `spotify.disconnect` by a `spotify` message. `queue.add`, `folder.add` and `search` can take up to 20 s, because yt-dlp (or Navidrome) runs then.

### Adding a track: `url` or `track`

`queue.add` and `folder.add` take exactly one of `url` or `track` (otherwise `bad_request`); both share one add at a time per user (`busy`). A `search` runs apart: one search at a time per user, and it does not block adds.

- `url`: a YouTube or SoundCloud link, checked against the allowlist then resolved with yt-dlp.
- `track`: a key `"<source>:<source_id>"`, e.g. a `search_results` `key`, the current track, a queue item or a rotation `next`. Forms: `yt:<11 chars [A-Za-z0-9_-]>`, `sc:<numeric id>`, `nd:<1 to 64 chars [A-Za-z0-9_-]>`; anything else is `bad_request`. A key already stored by the server is used as is. Otherwise `yt` is resolved from `https://www.youtube.com/watch?v=<id>` and `sc` from the permalink of a search result of the last 10 minutes (else `not_found`), both with the full checks (embeddable, live, preview); `nd` is read from Navidrome (`getSong`; `unavailable` if Navidrome does not know it).

Folders: saving a track already in the folder succeeds and changes nothing. `folder.to_queue` goes through the same path as `queue.add` (queue limit, rotation, persistence): with an `entry_id` it adds that track; without, it adds the whole folder in order until the queue is full and replies with a `folder_queued` notice. Another user's folder is reported as `not_found`.

### Importing a playlist

`playlist.import` reads the playlist, creates a **new** folder named after it and fills it in the background, in playlist order, skipping duplicates. The name is trimmed to 40 characters, with " (2)", " (3)", … on a name clash. One import runs at a time per user (`busy`). The job goes on when the page closes. It stops when done, on `playlist.import_cancel`, when its folder is deleted, or when the server restarts: jobs live in memory only, and the folder keeps what was imported.

Accepted links (anything else is `invalid_url`):

| Source | Forms |
|---|---|
| YouTube (`yt`) | `https://{www.,m.,music.}youtube.com/playlist?list=<id>` or `…/watch?v=…&list=<id>`, with `<id>` = `[A-Za-z0-9_-]{2,64}`. Mixes (`list=RD…`) are refused: they are generated per viewer and have no finite list. |
| Deezer (`dz`) | `https://www.deezer.com/[xx/]playlist/<digits>`. No `link.deezer.com` short links. |
| Spotify (`sp`) | `https://open.spotify.com/[intl-xx/]playlist/<22 base62 chars>`; the query string is ignored. Needs the server's Spotify app credentials, otherwise `source_disabled`. When the user connected their Spotify account, the playlist is read with **their** token, so their private and collaborative playlists work; otherwise the app token (client credentials) only reads public playlists. |

At most `TEUBBY_MAX_FOLDER_ITEMS` (200) tracks are imported: the first ones, with `truncated: true`. YouTube entries are saved straight from the playlist listing; deleted or private videos are reported unmatched. Their playability is checked at play time, like any track. Deezer and Spotify tracks are matched one by one:
1. Navidrome: same title and primary artist, duration within 10 % or 5 s;
2. MusicBrainz, by ISRC: a linked YouTube video;
3. a YouTube search: the first of 5 results within the duration tolerance, with live, cover, remix and similar versions tried last.

A track with no match is listed in `import_done.unmatched`; no random video is taken.

## Server → player

| `type` | Example |
|---|---|
| `play` | `{"v":1,"type":"play","play_id":"9f2c…","source":"yt","source_id":"dQw4w9WgXcQ","start_s":0}` |
| `play` (nd) | `{"v":1,"type":"play","play_id":"9f2c…","source":"nd","source_id":"2kU5YVK0cM1xgD6Ckzu1Xb","start_s":0,"gain_db":-3.5}` |
| `stop` | `{"v":1,"type":"stop","play_id":"9f2c…"}` |
| `reload` | `{"v":1,"type":"reload"}` |
| `state` | same as the client `state`, with an empty `me` and `my_queue`; used only for the bar (owner, next name) |

For `sc`, `source_id` is the numeric SoundCloud track id (widget URL `https://api.soundcloud.com/tracks/<id>`). For `nd`, `source_id` is the Navidrome song id: the player plays `/api/nd/stream/<source_id>` (same origin, player cookie) in an `<audio>` element.

`gain_db` (number, dB, always between -20 and 0) is only present for `nd`: the player sets the `<audio>` volume to `10^(gain_db/20)`. It brings Navidrome files, often mastered louder, to YouTube's level (about -14 LUFS): ReplayGain 2 track gain + 4 dB (ReplayGain targets -18 LUFS), else album gain + 4 dB, else `TEUBBY_ND_DEFAULT_GAIN_DB` (-6), clamped to [-20, 0] (only ever attenuates). `yt` and `sc` have no `gain_db`.

## Player → server

| `type` | Example | When |
|---|---|---|
| `hello` | `{"v":1,"type":"hello","play_id":"9f2c…","status":"playing","position_s":61}` | on every connection; `play_id` and `position_s` are optional, `status` is `playing`, `ended` or `idle` |
| `started` | `{"v":1,"type":"started","play_id":"9f2c…"}` | when the iframe starts playing |
| `progress` | `{"v":1,"type":"progress","play_id":"9f2c…","position_s":65.2}` | every 5 s while playing |
| `ended` | `{"v":1,"type":"ended","play_id":"9f2c…"}` | end of track |
| `failed` | `{"v":1,"type":"failed","play_id":"9f2c…","code":150}` | iframe or audio error: YouTube number (2, 5, 100, 101, 150, 153), `"sc_error"` or `"nd_error"` |

Messages carrying a `play_id` other than the current play's are ignored, and so is anything sent by a replaced player.

### Reconciliation on `hello`

| Player reports | Server action |
|---|---|
| same `play_id` as the current play, `playing` | nothing |
| same `play_id`, `ended` | closes the play (`eof`), sends the next `play` |
| anything else while a track is current (reloaded or crashed tab, missing or stale `play_id`) | `play` of the current track with `start_s` = last `progress` position |
| anything else, nothing current | `play` of the next track if a queue is not empty, otherwise nothing |

### Server-side timers
- No `started` within 45 s of `play` (`TEUBBY_START_TIMEOUT`): `stop`, the item returns to the head of its owner's queue, and the next `play` is sent.
- No `progress` for 30 s while playing (`TEUBBY_STALL_TIMEOUT`): `room.player_stalled` becomes true and admins get a notice. Nothing is restarted.
- At the end of a track, if more than 4 h have passed since the last `hello` (`TEUBBY_PLAYER_RELOAD`), the server sends `reload` instead of the next `play`.

### Player page rules
State machine `idle → loading → playing → ended | idle`, with `stop` accepted at any time. The page never moves to the next track on its own, and it keeps playing if the WebSocket drops. It does not reconnect after 4001 or 4003. No inline script or style (CSP).
