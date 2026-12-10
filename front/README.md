# teubby-front

The pages of Teubby: the room page (`/r/<slug>`, `/` picks a room), the room manage page, the admin page (`/admin`), the room player (`/player`) and the player login (`/player/login`), as plain HTML, CSS and ES modules, served by nginx. The server lives in [teubby-back](https://github.com/Orysse/teubby-back); its HTTP and WebSocket contract is in teubby-back's `docs/protocol.md`. Design notes: [BRIEF.md](BRIEF.md), [DESIGN.md](DESIGN.md).

## Routing

Both images share one host. The HTTPRoute sends `/ws/`, `/auth/`, `/api/`, `/healthz` and `POST /player/login` to teubby-back (`/login`, `/join`, `/join-room`, `/admin` and `/r/…` are not under `/auth/` or `/api/`, so they stay here), everything else here. This nginx serves:

| Path | File |
|---|---|
| `GET /` | `index.html`; no room in the path, so `static/home.js` decides where to go (see below) |
| `GET /r/<slug>` | `index.html`, the room page (nginx regex `^/r/[^/]+/?# teubby-front

The pages of Teubby: the room page (`/r/<slug>`, `/` picks a room), the room manage page, the admin page (`/admin`), the room player (`/player`) and the player login (`/player/login`), as plain HTML, CSS and ES modules, served by nginx. The server lives in [teubby-back](https://github.com/Orysse/teubby-back); its HTTP and WebSocket contract is in teubby-back's `docs/protocol.md`. Design notes: [BRIEF.md](BRIEF.md), [DESIGN.md](DESIGN.md).

## Routing

Both images share one host. The HTTPRoute sends `/ws/`, `/auth/`, `/api/`, `/healthz` and `POST /player/login` to teubby-back (`/login`, `/join`, `/join-room`, `/admin` and `/r/…` are not under `/auth/` or `/api/`, so they stay here), everything else here. This nginx serves:

| Path | File |
|---|---|
; the script reads the slug from the path) |
| `GET /r/<slug>/manage` | `manage.html` (pause, queues, room invitations, members; room managers and admins; regex `^/r/[^/]+/manage# teubby-front

The pages of Teubby: the room page (`/r/<slug>`, `/` picks a room), the room manage page, the admin page (`/admin`), the room player (`/player`) and the player login (`/player/login`), as plain HTML, CSS and ES modules, served by nginx. The server lives in [teubby-back](https://github.com/Orysse/teubby-back); its HTTP and WebSocket contract is in teubby-back's `docs/protocol.md`. Design notes: [BRIEF.md](BRIEF.md), [DESIGN.md](DESIGN.md).

## Routing

Both images share one host. The HTTPRoute sends `/ws/`, `/auth/`, `/api/`, `/healthz` and `POST /player/login` to teubby-back (`/login`, `/join`, `/join-room`, `/admin` and `/r/…` are not under `/auth/` or `/api/`, so they stay here), everything else here. This nginx serves:

| Path | File |
|---|---|
) |
| `GET /join-room` | `join_room.html` (join a room from an invite link, `#code=…`) |
| `GET /admin` | `admin.html` (rooms, invitations and local accounts; global admins only, on the lobby socket) |
| `GET /login` | `login.html` (Pocket-ID button + local sign-in form) |
| `GET /join` | `join.html` (account creation from an invite link, `?code=…`) |
| `GET /player` | `player.html` |
| `GET /player/login` | `player_login.html` (any other method: 403) |
| `GET /static/…` | JS, CSS, fonts (with their OFL licences) |
| `GET /version.txt` | the `VERSION` file, `Cache-Control: no-store`; the kiosk and the client poll it to spot a new deploy |
| `GET /healthz` | `ok` (only reachable from the cluster, since the route sends `/healthz` to the back) |

Anything else is a 404.

## How the pages find their session

- Rooms. The room page opens `/ws/client?room=<slug>`; the lobby socket (`/ws/client`, no room) serves `/admin`. `static/rooms.js` holds what the pages share: `GET /api/rooms`, the header room selector, and the "gone" screen. If the socket fails before the first `state` (the back answers 404 for an unknown room or a non-member, which the browser only reports as a failed upgrade), the page checks `GET /api/rooms` and shows "Salle introuvable" when the slug is not listed. Close code 4004 shows "Tu as été retiré de cette salle." and does not reconnect. The page remembers the slug in `localStorage["teubby.room"]`.
- `/` (`static/home.js`, loaded by `client.js` when the path has no slug): first completes a pending room invite (`sessionStorage["teubby.pendingRoomCode"]`, set by `/join-room` when you are not logged in; `POST /api/rooms/join` with the session CSRF token), then `GET /api/rooms` (401 goes to `/login`): the remembered room if still listed, the only room, a short list, or "Tu n'es membre d'aucune salle" (with an `/admin` link when `invite.list` is answered, i.e. for a global admin).
- `/join-room#code=…` reads the code from the fragment, strips it from the address bar and never puts it in a URL or query: it goes in the JSON body of `POST /api/rooms/join`.
- The lobby sends no `me`, so `/admin` finds out whether you are an admin by sending `invite.list` (answered, or `forbidden`). It lists rooms from the `rooms` message and assumes the back sends every room to a global admin.
- `static/client.js` calls `GET /api/session` first. On 401 (or a player session) it goes to `/login`; on `{"kind":"user","csrf":…,"local":…}` it fills the logout form's hidden `csrf` field, shows "Changer le mot de passe" to local users (`POST /auth/local/password`, session CSRF), then opens `/ws/client`. Admins get an "Admin" link in the header.
- `static/admin.js` runs the same session check and opens the lobby `/ws/client`. On 401 it goes to `/login`; a `forbidden` answer shows "Réservé aux admins". Otherwise it drives `room.create`/`rename`/`delete`/`set_role`/`members` and, through `static/invites.js`, the `invite.*` (with an optional room) and `account.*` commands. `static/manage.js` runs on the room socket for `me.can_manage` users: `admin.pause`/`admin.resume`, `skip`, `admin.clear_queue`, `member.*` and (through the same `invites.js`) `room_invite.*`; others see "Réservé aux gestionnaires de la salle". `static/ui.js` holds the DOM helpers, toasts, confirm dialog and session check shared by both pages.
- `static/player.js` calls `GET /api/session`; on 401 it goes to `/player/login`, otherwise it opens `/ws/player`.
- `static/player_login.js` calls `GET /api/prelogin`, which sets the `teubby_csrf_pre` cookie and returns the same token; the script puts it in the form and enables the submit button.

- `static/login.js` and `static/join.js` (via `static/local_auth.js`) call `GET /api/prelogin?for=local` (the route lives in one constant) and send its token as `X-CSRF-Token` on `POST /auth/local/login` and `/auth/local/register`. `/join` reads `code` from the URL, validates it with `GET /auth/local/invite`, then strips it from the address bar.

No inline script or style: the CSP in `nginx.conf` forbids them. It also allows the YouTube IFrame API, the SoundCloud widget, the youtube-nocookie mirror, ytimg/sndcdn thumbnails and the same-host `wss://` connection. `Permissions-Policy` allows autoplay (and EME for YouTube) for the page and the player iframes only.

## Image

`nix build .#image` gives `ghcr.io/orysse/teubby-front:<VERSION>`: nginx as `65534:65534` on port `8080`, read-only root filesystem friendly (writes only to `/tmp`, so mount an `emptyDir` there). A tag `vX.Y.Z` publishes `X.Y.Z` and `X.Y` (see `.github/workflows/build.yml`). The version lives in `VERSION`.

```sh
nix flake check        # nginx -t on the config, node --check on the JS
nix run .#preview      # the image's nginx on http://localhost:8080 (pages only, no back)
```

Static files are not fingerprinted, so JS and CSS are served with `Cache-Control: no-cache` (ETag revalidation); fonts are cached 30 days; pages are never cached stale.
