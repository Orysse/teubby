# teubby

Teubby plays YouTube, SoundCloud and Navidrome tracks on the screens and speakers of one or more rooms ("salles"). Everyone adds tracks from their phone or laptop by pasting a link or searching. In each room, each person has their own queue, and the server takes one track from each queue in turn.

The **server** (Go, one binary, SQLite or PostgreSQL) is the only source of truth for rooms, memberships, queues, rotation, votes and rights. It handles OIDC login, local accounts created from invite links, sessions, CSRF and player tokens. The pages (`/`, `/player`, `/player/login`, `/static/`) are static files served by nginx from a second image; both images sit behind the same host and are path-routed.

## Layout

| Path | What |
|---|---|
| `/` (`cmd/`, `internal/`, `go.mod`) | the Go back end, image `ghcr.io/orysse/teubby-back` |
| [`front/`](front/README.md) | the pages (HTML, CSS, ES modules) and their `nginx.conf`, image `ghcr.io/orysse/teubby-front`; design notes in `front/BRIEF.md` and `front/DESIGN.md` |
| [`charts/teubby`](charts/teubby/README.md) | the Helm chart (both images, Ingress or HTTPRoute) |
| `nix/kiosk.nix` | the NixOS module for a room's kiosk PC (`nixosModules.teubby-kiosk`) |
| `docs/` | the HTTP and WebSocket contract ([docs/protocol.md](docs/protocol.md)), designs, reviews |
| `flake.nix`, `VERSION` | one flake builds and checks everything; one version for both images and the chart |

- **Rooms**: each room has its own kiosk player, queues, rotation, votes, pause and breaker, and its own members (`member` or `manager`). Global admins see and manage every room; people join a room through a room invite link (`/join-room#code=…`). See [Rooms](docs/protocol.md#rooms).
- **Player**: `/player`, full screen in Chromium (kiosk) on a room's PC; one per room. It is the only sound output and plays through the official iframes (an `<audio>` element for Navidrome).
- **Client**: `/`, on everyone's device. Room picker, queue (drag and drop, move to top or bottom, shuffle, clear), votes, what's playing, optional muted mirror. In French or English: the browser's language picks, a footer button switches (`localStorage` `teubby.lang`); the strings are French in the code and `front/static/i18n_en.js` holds the English.
- **Active playlist**: in a room, a person can make one of their folders their active playlist. When their turn comes with an empty queue, its next track plays, and it starts over after the last one; their queue always goes first. It keeps them in the rotation until they stop it, leave, or delete the folder.
- Server and pages talk over WebSocket (`/ws/client`, `/ws/player`) and a few JSON endpoints (`/api/session`, `/api/prelogin`, `/api/rooms`, `/api/rooms/join`). The contract is in [docs/protocol.md](docs/protocol.md), the original design in [docs/designs/teubby.md](docs/designs/teubby.md) (it predates the front/back split).
- `yt-dlp` is only used to search, to list YouTube playlists on import, and to read metadata when a track is added. If it breaks, adding stops but playback continues.
- Navidrome (optional) is reached through its Subsonic API with a service account; the server proxies its audio (`/api/nd/stream/`, player only) and covers (`/api/nd/cover/`).

## Local development

`teubby-dev` runs the whole thing on your machine, with no OIDC provider, nginx or yt-dlp:

```sh
go run -tags dev ./cmd/teubby-dev    # from the repository root, then open http://localhost:8090/auth/login
```

- **Logins**: the login page offers three fake users: Alice (global admin), Bob (manager of the default room) and Carol (member). Open a private window to be two of them at once. Alice has a 30-track folder, "Dev mix", to queue or use as an active playlist.
- **Player**: by default an in-process fake player "plays" each track for `-track-time` (15 s). With `-player page` it prints a token for `/player/login` instead; real playback also needs `-ytdlp "$(command -v yt-dlp)"`, since the default resolver makes up tracks without touching the network.
- **Playlist import**: without `-ytdlp`, any YouTube playlist link imports 25 made-up tracks; Deezer and Spotify links answer `source_disabled`. With `-ytdlp`, YouTube and Deezer links import for real; Spotify needs app credentials and stays off.
- **Data**: a new SQLite database in a temporary directory, deleted on exit; `-db <file>` keeps one between runs. It reads no `TEUBBY_*` variable, so it never reaches a real database.
- **Never in production**: every file has `//go:build dev`, so `go build ./...`, the Nix package and the images leave it out (`go list ./...` doesn't list it), and it refuses to listen on anything but loopback. `cmd/teubby`'s tests vet it with `-tags dev` so it keeps compiling.

## Images

Both are docker archives in `result`; load them with `docker load < result`.

- `nix build .#image` gives `ghcr.io/orysse/teubby-back:<VERSION>`. It contains the static `teubby` binary, yt-dlp, deno, CA certificates and tzdata, runs `teubby serve` as `65534:65534` and listens on `8080`.
- `nix build .#front-image` gives `ghcr.io/orysse/teubby-front:<VERSION>`: nginx serving `front/` as `65534:65534` on `8080`, writing only to `/tmp`. Its `/version.txt` holds `VERSION`; kiosks and clients poll it to reload after a deploy. `nix run .#front-preview` serves it on http://localhost:8080 (pages only, no back).
- `nix flake check` runs the Go tests, `nginx -t` on the front config and `node --check` on every front script.

## Releases

There is one version for the back, the front and the chart: the `VERSION` file at the root (and `version`/`appVersion` in `charts/teubby/Chart.yaml`, kept equal). To release:

1. Set `VERSION` and the chart's `version`/`appVersion` to `X.Y.Z`, commit.
2. Tag `vX.Y.Z` and push the tag.

`.github/workflows/build.yml` then pushes `ghcr.io/orysse/teubby-back` and `ghcr.io/orysse/teubby-front` as `X.Y.Z` and `X.Y`, and the chart to `oci://ghcr.io/orysse/charts/teubby:X.Y.Z`. Every push and PR runs the flake check, builds both images and lints the chart.

## Kubernetes

- **Routing** (Ingress or HTTPRoute, same host as the front): `/ws/`, `/auth/`, `/api/` and `/healthz` go to this service (the kiosk login form posts to `/auth/player/login`); everything else goes to the front. Until 1.0 the back also accepts the old `POST /player/login`; an HTTPRoute can keep routing it there. The backend must accept WebSocket upgrades.
- **Data**, SQLite (default): mount a volume on `/data` (the image sets `TEUBBY_DB_PATH=/data/teubby.db`), writable by uid/gid 65534 (`fsGroup: 65534`).
- **Data**, PostgreSQL: set `TEUBBY_DATABASE_URL_FILE` (or `TEUBBY_DATABASE_URL`, or the `TEUBBY_DATABASE_HOST`… parts, see [Environment variables](#environment-variables)); no volume is needed. The schema is created and migrated at startup (`schema_migrations`, under an advisory lock).
- Run **one replica** with either engine (the rooms' state lives in the process); use `strategy: Recreate`.
- **Backups**: with SQLite, `serve` writes `<db dir>/backups/teubby-YYYYMMDD.db` once a day (checked at startup and every hour) and keeps the 7 newest; copy that directory off the volume if you want off-site copies. With PostgreSQL, backups are the database's job (e.g. CloudNativePG backups): `serve` logs it once and `teubby backup` refuses.
- **SQLite to PostgreSQL**: `teubby import-sqlite <teubby.db>` copies a SQLite database into the configured, freshly migrated and still empty PostgreSQL in one transaction and prints the row count of every table. The chart README has the [switchover procedure](charts/teubby/README.md#switching-from-sqlite-to-postgresql).
- **Secret**: mount the OIDC client secret as a file and point `TEUBBY_OIDC_CLIENT_SECRET_FILE` at it. The Pocket-ID client's callback URL is `https://<host>/auth/callback`.
- **Proxies**: set `TEUBBY_TRUSTED_PROXIES` to the CIDR the gateway's Envoy connects from (the pod CIDR with Cilium), otherwise `X-Forwarded-For` is ignored and the login rate limits (player and local accounts) key on the proxy's IP.
- **Probes**: `GET /healthz` (503 when the database is unreachable). It names no room: `paused`, `player_stalled` and `consecutive_failures` report the worst room, `player_online` is true only when every room has its player connected. The root filesystem can be read-only: the image only writes to `/tmp` (yt-dlp cache) and `/data`.

## Players and rooms (CLI via kubectl exec)

The CLI only needs the database variables (`TEUBBY_DB_PATH` or the `TEUBBY_DATABASE_*` ones), which the container already has:

```sh
kubectl exec -n teubby deploy/teubby-back -- teubby room list                          # id, slug, name
kubectl exec -n teubby deploy/teubby-back -- teubby player create salle                # room "default"; prints the token once
kubectl exec -n teubby deploy/teubby-back -- teubby player create kiosk-b --room bb   # for room "bb"
kubectl exec -n teubby deploy/teubby-back -- teubby player list                        # with each player's room
kubectl exec -n teubby deploy/teubby-back -- teubby player revoke <id>                 # disconnects it within 5 s
```

On the kiosk, open `https://<host>/player/login`, paste the token and submit. The session lasts 365 days. The token decides the room: there is one player per room, and a second player of the same room replaces the first.

Rooms are created, renamed and deleted by global admins from the client page (`room.create`, `room.rename`, `room.delete`), who also name managers (`room.set_role`). Managers pause, resume, skip and clear queues in their room, create its invite links and remove its members. Deleting a room deletes its queues, history, invites, memberships and its player (create a new player for the kiosk); the last room cannot be deleted.

- **Migration**: 007 creates the rooms tables, puts every existing queue, rotation slot, play, room state and player into room `default` ("Salle") and makes every existing user a member (`<db>.bak-6` is written first).
- **New users**: an OIDC user who logs in after the migration belongs to no room until they open a room invite link (any manager or admin creates one with `room_invite.create`); the page shows the lobby only.

## Local accounts (invite links)

For people without an account on the OIDC provider. An admin creates an invite from the client page (`invite.create` over the WebSocket: 1 to 90 days, optional maximum number of uses, a note, and optionally a room the new account joins) and sends the `https://<host>/join#code=…` link (the code sits in the fragment, so it never reaches a server or its logs; the page checks it with `POST /auth/local/invite`). It is shown once; the server stores only its SHA-256. The guest picks a username, a display name and a password, and gets a normal user session. Admins list and revoke invites (`invite.list`, `invite.revoke`) and list and delete local accounts (`account.list`, `account.delete`). Deleting an account removes its sessions, queue, folders and Spotify link, and disconnects it.

- **Never admin**: a `local:` account is never admin, whatever `TEUBBY_ADMINS` says.
- **Passwords**: argon2id (m=64 MiB, t=3, p=1), at most 2 hashes at once; when both slots stay busy for more than 2 s the answer is 503 `busy`. Passwords are 10 to 128 characters, not the username, not a common password; there are no composition rules.
- **Brute force**: per IP, 10 logins per minute and 5 registrations per hour (each IPv6 /48 or IPv4 /24 gets 5 times that), and 60 failed logins per minute across all IPs. Per username and source IP, 5 wrong passwords lock that source out for 15 min, doubling up to 24 h; the owner logging in from elsewhere is not affected. Display names must be unique (ignoring case). The answer never says whether the account is locked, unknown or the password is wrong; the logs do.
- **Routing**: `/auth/local/*` is under `/auth/`, so it already goes to this service. The `/join` page belongs to the front (`front/`).
- **Migration**: 006 adds the `invites` and `local_accounts` tables (`<db>.bak-5` is written first).

Endpoints, flows, limits and threat notes are in [docs/protocol.md](docs/protocol.md#local-accounts).

## Policy file (`TEUBBY_CONFIG_FILE`)

Optional JSON file (the Helm chart renders it from its values) that turns features off and can drive rooms from OIDC groups. Without the file, and for every key it leaves out, the server behaves as before. Unknown keys and invalid values stop the server at startup with a message naming the key. The CLI ignores the file.

```json
{
  "auth": {
    "local_accounts": true,
    "account_invites": true,
    "oidc": { "groups_claim": "groups", "access_groups": [], "admin_groups": [] }
  },
  "rooms": {
    "mode": "ui",
    "room_invites": true,
    "achievements": true,
    "declared": []
  }
}
```

| Key | Default | |
|---|---|---|
| `auth.local_accounts` | `true` | `false`: no local accounts. Every `/auth/local/*` route and `/api/prelogin?for=local` answer 404, `invite.*` and `account.*` answer `feature_disabled`, and existing local sessions count as none (their sockets close with 4003 within 5 s). The accounts stay in the database |
| `auth.account_invites` | `true` | `false`: no new local accounts. `invite.*` answer `feature_disabled`, `/auth/local/invite` and `/auth/local/register` answer 404; login and password change still work. Must be `false` when `local_accounts` is `false` |
| `auth.oidc.groups_claim` | `"groups"` | ID token claim holding the user's groups: an array of strings or a single string. `^[A-Za-z0-9_.:/-]{1,64}$` |
| `auth.oidc.access_groups` | `[]` | not empty: only members of one of these groups (or admins) may log in; others go to `/login?error=access_denied` without a session, and the refusal is logged |
| `auth.oidc.admin_groups` | `[]` | members of any of these groups are global admins. `TEUBBY_ADMIN_GROUP`, if set, counts as one more; `TEUBBY_ADMINS` still works |
| `rooms.mode` | `"ui"` | `ui`: admins create and manage rooms from the client page. `declarative`: rooms come from `declared` (below) |
| `rooms.room_invites` | `true` | `false`: `room_invite.*` answer `feature_disabled` and `POST /api/rooms/join` answers 404 |
| `rooms.achievements` | `true` | `false`: no levels, achievements or leaderboard. Nothing is earned and `GET /api/achievements` answers 404; XP and achievements already earned stay in the database |
| `rooms.declared` | `[]` | declarative mode only: `{"slug", "name", "member_groups", "manager_groups"}` per room. Slugs follow the room rules (2 to 32 of `a-z`, `0-9`, `-`, unique), names 1 to 40 characters |

The scope `groups` is requested whenever `access_groups`, `admin_groups`, `TEUBBY_ADMIN_GROUP` or declarative mode is set. Groups are read at each login and never stored: only the outcome is (the admin flag and the room memberships).

**Declarative rooms**:

- At startup the declared rooms are created, or renamed to their declared name. In declared rooms, local accounts lose their memberships, account invites lose the room, and room invites are revoked.
- Rooms that are not declared are never deleted: the server logs a warning and leaves them as they are (global admins and their current members only, no group sync). Delete them from the client page once they are empty.
- At each OIDC login, the user's role in each declared room follows their groups: in `manager_groups` → manager, else in `member_groups` → member, else no membership. The changes are applied in one transaction. A lost membership drops the user's queue and rotation slot in that room and closes their sockets there with 4004, like `member.remove`.
- **Group changes take effect at the next login** (sessions last up to 30 days; logging out and in again applies them at once). Global admins see every room as usual.
- On declared rooms, `room.rename`, `room.delete`, `room.set_role`, `member.remove` and `room_invite.*` answer `feature_disabled`, and so does `room.create`: groups manage these rooms. `invite.create` cannot target a declared room.
- Local accounts have no groups, so they are never members of a declared room.

### Example: lab assistants

Sign-in only through the institution's OIDC provider, no local accounts and no invite links, one room per lab, managed by groups:

```json
{
  "auth": {
    "local_accounts": false,
    "account_invites": false,
    "oidc": {
      "groups_claim": "groups",
      "access_groups": ["lab-assistants"],
      "admin_groups": ["lab-it"]
    }
  },
  "rooms": {
    "mode": "declarative",
    "room_invites": false,
    "declared": [
      { "slug": "kb01", "name": "Lab KB01", "member_groups": ["lab-kb01"], "manager_groups": ["lab-kb01-leads"] },
      { "slug": "kb02", "name": "Lab KB02", "member_groups": ["lab-kb02"], "manager_groups": ["lab-kb02-leads"] }
    ]
  }
}
```

Only `lab-assistants` (and `lab-it`) members get in; `lab-it` members are global admins; an assistant in `lab-kb01` lands in "Lab KB01", and a `lab-kb01-leads` member manages it (pause, skip, clear queues). The pre-existing `default` room stays, reachable by admins and its old members, until an admin deletes it. Create each room's kiosk player with `teubby player create <name> --room kb01`.

## Deploy the kiosk (room PC)

The room PC stays on NixOS:

```nix
{
  imports = [ teubby.nixosModules.teubby-kiosk ];
  services.teubby-kiosk = { enable = true; url = "https://teubby.example.com/player"; };
}
```

## Environment variables

| Variable | Default | |
|---|---|---|
| `TEUBBY_PUBLIC_ORIGIN` | required | `https://…` (or `http://localhost…` for dev); WebSocket `Origin` is checked against it |
| `TEUBBY_LISTEN_ADDR` | `127.0.0.1:8080` (image: `:8080`) | |
| `TEUBBY_TRUSTED_PROXIES` | `127.0.0.1/32,::1/128` | proxies whose `X-Forwarded-For` is trusted |
| `TEUBBY_OIDC_ISSUER`, `TEUBBY_OIDC_CLIENT_ID` | required | discovery runs at startup: the issuer must be reachable |
| `TEUBBY_OIDC_CLIENT_SECRET_FILE` | required | file containing the secret |
| `TEUBBY_ADMINS` | empty | `sub:<v>,email:<v>` (email only if verified) |
| `TEUBBY_ADMIN_GROUP` | empty | OIDC group whose members are admins (added to `auth.oidc.admin_groups`; claim set by `auth.oidc.groups_claim`, default `groups`). Read at login: removal from the group takes effect at the next login. |
| `TEUBBY_CONFIG_FILE` | empty | JSON policy file, see [Policy file](#policy-file-teubby_config_file) |
| `TEUBBY_DB_PATH` | required with SQLite (image: `/data/teubby.db`) | SQLite file; backups go next to it in `backups/`. Ignored with PostgreSQL |
| `TEUBBY_DATABASE_URL` | empty | `postgres://` or `postgresql://` URL: PostgreSQL instead of SQLite. Never logged |
| `TEUBBY_DATABASE_URL_FILE` | empty | file containing that URL (trimmed), e.g. CloudNativePG's `<cluster>-app` Secret, key `uri`. Exclusive with `TEUBBY_DATABASE_URL` |
| `TEUBBY_DATABASE_HOST` | empty | without a URL: PostgreSQL at this host, the URL built (user and password escaped) from `TEUBBY_DATABASE_PORT` (`5432`), `TEUBBY_DATABASE_NAME`, `TEUBBY_DATABASE_USER`, `TEUBBY_DATABASE_SSLMODE` (`require`) and `TEUBBY_DATABASE_PASSWORD_FILE` (trailing newline stripped); all required but port and sslmode |
| `TEUBBY_YTDLP_PATH` | required (image: `/bin/yt-dlp`) | yt-dlp binary |
| `TEUBBY_PRESENCE_GRACE` | `150s` | time before an absent person's queue is deleted |
| `TEUBBY_START_TIMEOUT` | `45s` | `play` without `started`: the track goes back to the head of its owner's queue |
| `TEUBBY_STALL_TIMEOUT` | `30s` | no `progress`: player flagged stalled |
| `TEUBBY_FAILURE_BREAKER` | `3` | consecutive failures before the room pauses |
| `TEUBBY_PLAYER_RELOAD` | `4h` | player page reload interval |
| `TEUBBY_LONG_TRACK_WARN` | `600s` | warning when a track is added |
| `TEUBBY_MAX_QUEUE` | `500` | per person |
| `TEUBBY_MAX_FOLDERS` / `TEUBBY_MAX_FOLDER_ITEMS` | `20` / `200` | personal folders per person / saved tracks per folder |
| `TEUBBY_PLAYS_RETENTION` | `2160h` | play history (90 days). Tracks themselves are never purged: folders keep referencing them |
| `TEUBBY_NAVIDROME_URL` | empty | Navidrome base URL (e.g. `http://navidrome.music.svc:4533`) for the `nd` source. Unset: `nd` is disabled (`source_disabled`). The three Navidrome variables go together |
| `TEUBBY_NAVIDROME_USER` | empty | Navidrome service account (Subsonic token auth) |
| `TEUBBY_NAVIDROME_PASSWORD_FILE` | empty | file containing that account's password |
| `TEUBBY_SPOTIFY_CLIENT_ID` | empty | Spotify app client id for playlist imports (client credentials) |
| `TEUBBY_SPOTIFY_CLIENT_SECRET_FILE` | empty | file containing the app secret. Spotify imports are enabled only with a client id **and** a non-empty readable file; otherwise the server starts anyway, logs `spotify import disabled` and answers `source_disabled` |
| `TEUBBY_TOKEN_KEY_FILE` | empty | file containing a random secret (e.g. `openssl rand -base64 32`); the key that encrypts users' Spotify refresh tokens is its SHA-256 (AES-256-GCM). Spotify connect (private playlists) is enabled only with the Spotify app **and** a readable key file of at least 32 bytes (trimmed); otherwise the server starts anyway, logs `spotify connect disabled` with the reason (not set, missing, unreadable, too short) and answers `source_disabled`. Changing the secret makes the stored tokens unreadable: those links are dropped and their users must reconnect |
| `TEUBBY_ND_DEFAULT_GAIN_DB` | `-6` | player gain (dB, -20 to 0) of Navidrome songs without ReplayGain tags, see [Loudness](#loudness) |

## Playlist import

A user pastes a YouTube, Deezer or Spotify playlist link; the server fills a new personal folder named after it in the background (forms and messages in [docs/protocol.md](docs/protocol.md#importing-a-playlist)).

- **Limits**: one running import per user; at most `TEUBBY_MAX_FOLDER_ITEMS` tracks (the first ones; the rest is reported as truncated); the new folder counts against `TEUBBY_MAX_FOLDERS`.
- **In memory only**: jobs are lost on restart. The folder keeps what was already imported; paste the link again for the rest (duplicates are skipped).
- **YouTube**: one `yt-dlp --flat-playlist` call lists the videos, which are saved as they are (no per-video check: a video that cannot be embedded fails at play time and is skipped).
- **Deezer and Spotify**: each track is matched in order:
  1. Navidrome (if configured): `search3`, same normalized title (case, accents, punctuation, "feat." and "(Remastered …)" ignored), same primary artist, duration within ±10 % or ±5 s;
  2. MusicBrainz, when the ISRC is known (Spotify and Deezer both give it): a YouTube link on the recording. At most 1 request per second for the whole server;
  3. YouTube search (`ytsearch5:`): the first result within the duration tolerance, live / cover / karaoke / remix / sped up / 8D / 1 hour / loop versions last unless the source title says so. No result within tolerance: the track is reported unmatched.
- **Outbound hosts** (for network policies): `api.deezer.com`, `accounts.spotify.com`, `api.spotify.com`, `musicbrainz.org`, plus YouTube through yt-dlp.
- **Spotify**: editorial and algorithmic playlists (made by Spotify) cannot be read by new apps and give `playlist_unavailable`.
- **Private Spotify playlists**: a user who connected their Spotify account (`/auth/spotify/login`, see below) imports with their own token, so their private and collaborative playlists work too; everyone else goes through the app token, which only reads public playlists.

### Spotify app setup

1. In the [Spotify developer dashboard](https://developer.spotify.com/dashboard), open the app (the one whose client id and secret are configured) and add the redirect URI `https://<host>/auth/spotify/callback` under *Settings*, exactly as `TEUBBY_PUBLIC_ORIGIN` + `/auth/spotify/callback`.
2. Mount a random secret as a file and point `TEUBBY_TOKEN_KEY_FILE` at it (back it up with the database: without it the stored tokens are useless).
3. In development mode an app serves at most 25 users, and each must be added by hand under *User Management* with the email of their Spotify account. Others get an error from Spotify when they connect (`/?spotify=error`). Client-credentials imports of public playlists are not affected.

Tokens: the refresh token is stored encrypted (AES-256-GCM, one random nonce per write, the user's `sub` as associated data); access tokens stay in memory. "Disconnect" deletes the stored token, but Spotify has no API to revoke a grant: users remove the app at <https://www.spotify.com/account/apps/>. If Spotify refuses a refresh token (`invalid_grant`), the link is deleted and the user gets a `spotify_disconnected` notice.

## Loudness

Navidrome files are usually louder than YouTube, which normalizes to about -14 LUFS. The player gets a `gain_db` with every Navidrome `play` and lowers the `<audio>` volume by that much:

- the song's ReplayGain 2 track gain + 4 dB (ReplayGain targets -18 LUFS, so +4 dB lines it up with -14), else its album gain + 4 dB;
- without ReplayGain tags, `TEUBBY_ND_DEFAULT_GAIN_DB` (-6);
- clamped to [-20, 0]: the volume is only ever lowered.

The gain is read from Navidrome (OpenSubsonic `replayGain`) when a song is added and stored with the track. YouTube and SoundCloud tracks get no gain. Tag your library with a ReplayGain 2 scanner (e.g. `rsgain`) for the best result.

## "The music stopped"

1. `curl https://teubby.example.com/healthz` and look at the fields:
   - `paused: true`: a manager or admin paused a room, or its breaker tripped after 3 failures. A manager or admin resumes it from the client page (the logs say which room).
   - `player_online: false`: the kiosk is disconnected. Check the PC (`systemctl status cage-tty1` there) and the network. If the page says "remplacé", another player tab took over.
   - `player_stalled: true`: the kiosk tab is frozen. Restart it with `systemctl restart cage-tty1` on the PC.
   - `db_ok: false`: there is a disk or database problem (check the `/data` volume).
2. `kubectl logs -n teubby deploy/teubby-back` shows the logs. Every play, vote, failure and timeout is logged with `play_id` and `sub`.
3. If adding tracks fails with `resolver_unavailable`, check yt-dlp: `kubectl logs … | grep yt-dlp` and `kubectl exec … -- yt-dlp --version`.

## Updating yt-dlp

yt-dlp and deno come from `nixpkgs-unstable` through this flake. Merge Renovate's lock-file PR (or run `nix flake update`), tag a release, and bump the image tag in the cluster.

## Development

```sh
nix develop                 # go, gopls, yt-dlp, deno
go test -race ./...         # needs gcc for -race
go test -fuzz=^FuzzParse$ -fuzztime=60s ./internal/track
go test -fuzz=FuzzParsePlaylist -fuzztime=60s ./internal/track
nix flake check             # the tests on SQLite (checks.teubby) and on an ephemeral PostgreSQL (checks.teubby-postgres)
TEUBBY_TEST_DATABASE_URL='postgres:///teubby?host=/tmp/pg&user=teubby' go test ./...   # the same against your own server
nix build .#image .#front-image
```

After a Go dependency change, update `vendorHash` in `nix/package.nix` (build once and copy the `got:` hash).

Every SQLite schema migration first writes `<db>.bak-<version>` and refuses to run if that file already exists. To roll back, deploy the previous image tag and restore that copy by hand.

Two engines, one set of queries: the store writes `?` placeholders (rebound to `$n` on PostgreSQL) and SQL both accept (`ON CONFLICT`, `RETURNING id`, no SQLite-only function). Every schema change needs **one file per engine**: `internal/store/migrations/sqlite/NNN_*.sql` (versioned by `PRAGMA user_version`) and `internal/store/migrations/postgres/NNN_*.sql` (versioned by `schema_migrations`; its `001` is the SQLite schema after `007`, so the numbers differ). With `TEUBBY_TEST_DATABASE_URL` set, every test opens PostgreSQL in a fresh schema instead of a SQLite file.
