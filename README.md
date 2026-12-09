# teubby-back

Teubby plays YouTube, SoundCloud and Navidrome tracks on the office room's screen and speakers. Everyone adds tracks from their phone or laptop by pasting a link or searching. Each person has their own queue, and the server takes one track from each queue in turn.

This repo is the **server** (Go, one binary, SQLite): the only source of truth for queues, rotation, votes and rights. It handles OIDC login, sessions, CSRF and player tokens. The pages (`/`, `/player`, `/player/login`, `/static/`) live in [teubby-front](https://github.com/Orysse/teubby-front); both images sit behind the same host and are path-routed.

- **Player**: `/player`, full screen in Chromium (kiosk) on the room PC. It is the only sound output and plays through the official iframes (an `<audio>` element for Navidrome).
- **Client**: `/`, on everyone's device. Queue, votes, what's playing, optional muted mirror.
- Server and pages talk over WebSocket (`/ws/client`, `/ws/player`) and two small JSON endpoints (`/api/session`, `/api/prelogin`). The contract is in [docs/protocol.md](docs/protocol.md), the original design in [docs/designs/teubby.md](docs/designs/teubby.md) (it predates the front/back split).
- `yt-dlp` is only used to search, to list YouTube playlists on import, and to read metadata when a track is added. If it breaks, adding stops but playback continues.
- Navidrome (optional) is reached through its Subsonic API with a service account; the server proxies its audio (`/api/nd/stream/`, player only) and covers (`/api/nd/cover/`).

## Image

`nix build .#image` gives `ghcr.io/orysse/teubby-back:<VERSION>` (a docker archive in `result`). It contains the static `teubby` binary, yt-dlp, deno, CA certificates and tzdata, runs `teubby serve` as `65534:65534` and listens on `8080`. A tag `vX.Y.Z` pushed to GitHub publishes `X.Y.Z` and `X.Y` (see `.github/workflows/build.yml`). The version lives in `VERSION`.

## Kubernetes

- **Routing** (HTTPRoute, same host as the front): `/ws/`, `/auth/`, `/api/`, `/healthz` and `POST /player/login` go to this service; everything else goes to teubby-front. The backend must accept WebSocket upgrades.
- **Data**: mount a volume on `/data` (the image sets `TEUBBY_DB_PATH=/data/teubby.db`), writable by uid/gid 65534 (`fsGroup: 65534`). Run **one replica** (SQLite, and the room state lives in the process); use `strategy: Recreate`.
- **Backups**: `serve` writes `<db dir>/backups/teubby-YYYYMMDD.db` once a day (checked at startup and every hour) and keeps the 7 newest. Copy that directory off the volume if you want off-site copies.
- **Secret**: mount the OIDC client secret as a file and point `TEUBBY_OIDC_CLIENT_SECRET_FILE` at it. The Pocket-ID client's callback URL is `https://<host>/auth/callback`.
- **Proxies**: set `TEUBBY_TRUSTED_PROXIES` to the CIDR the gateway's Envoy connects from (the pod CIDR with Cilium), otherwise `X-Forwarded-For` is ignored and the player-login rate limit keys on the proxy's IP.
- **Probes**: `GET /healthz` (503 when the database is unreachable). The root filesystem can be read-only: the image only writes to `/tmp` (yt-dlp cache) and `/data`.

## Players (CLI via kubectl exec)

The CLI only needs `TEUBBY_DB_PATH`, which the container already has:

```sh
kubectl exec -n teubby deploy/teubby-back -- teubby player create salle   # prints the token once
kubectl exec -n teubby deploy/teubby-back -- teubby player list
kubectl exec -n teubby deploy/teubby-back -- teubby player revoke <id>    # disconnects it within 5 s
```

On the kiosk, open `https://<host>/player/login`, paste the token and submit. The session lasts 365 days.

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
| `TEUBBY_ADMIN_GROUP` | empty | OIDC group (claim `groups`, scope `groups` requested when set) whose members are admins. Read at login: removal from the group takes effect at the next login. |
| `TEUBBY_DB_PATH` | required (image: `/data/teubby.db`) | SQLite file; backups go next to it in `backups/` |
| `TEUBBY_YTDLP_PATH` | required (image: `/bin/yt-dlp`) | yt-dlp binary |
| `TEUBBY_PRESENCE_GRACE` | `150s` | time before an absent person's queue is deleted |
| `TEUBBY_START_TIMEOUT` | `45s` | `play` without `started`: the track goes back to the head of its owner's queue |
| `TEUBBY_STALL_TIMEOUT` | `30s` | no `progress`: player flagged stalled |
| `TEUBBY_FAILURE_BREAKER` | `3` | consecutive failures before the room pauses |
| `TEUBBY_PLAYER_RELOAD` | `4h` | player page reload interval |
| `TEUBBY_LONG_TRACK_WARN` | `600s` | warning when a track is added |
| `TEUBBY_MAX_QUEUE` | `30` | per person |
| `TEUBBY_MAX_FOLDERS` / `TEUBBY_MAX_FOLDER_ITEMS` | `20` / `200` | personal folders per person / saved tracks per folder |
| `TEUBBY_PLAYS_RETENTION` | `2160h` | play history (90 days). Tracks themselves are never purged: folders keep referencing them |
| `TEUBBY_NAVIDROME_URL` | empty | Navidrome base URL (e.g. `http://navidrome.music.svc:4533`) for the `nd` source. Unset: `nd` is disabled (`source_disabled`). The three Navidrome variables go together |
| `TEUBBY_NAVIDROME_USER` | empty | Navidrome service account (Subsonic token auth) |
| `TEUBBY_NAVIDROME_PASSWORD_FILE` | empty | file containing that account's password |
| `TEUBBY_SPOTIFY_CLIENT_ID` | empty | Spotify app client id for playlist imports (client credentials) |
| `TEUBBY_SPOTIFY_CLIENT_SECRET_FILE` | empty | file containing the app secret. Spotify imports are enabled only with a client id **and** a non-empty readable file; otherwise the server starts anyway, logs `spotify import disabled` and answers `source_disabled` |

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

## "The music stopped"

1. `curl https://teubby.example.com/healthz` and look at the fields:
   - `paused: true`: an admin paused the room, or the breaker tripped after 3 failures. An admin resumes it from the client page.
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
nix flake check             # builds the package, which runs the tests
nix build .#image
```

After a Go dependency change, update `vendorHash` in `nix/package.nix` (build once and copy the `got:` hash).

Every schema migration first writes `<db>.bak-<version>` and refuses to run if that file already exists. To roll back, deploy the previous image tag and restore that copy by hand.
