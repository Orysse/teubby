# teubby-front

The pages of Teubby: the client (`/`), the room player (`/player`) and the player login (`/player/login`), as plain HTML, CSS and ES modules, served by nginx. The server lives in [teubby-back](https://github.com/Orysse/teubby-back); its HTTP and WebSocket contract is in teubby-back's `docs/protocol.md`. Design notes: [BRIEF.md](BRIEF.md), [DESIGN.md](DESIGN.md).

## Routing

Both images share one host. The HTTPRoute sends `/ws/`, `/auth/`, `/api/`, `/healthz` and `POST /player/login` to teubby-back, everything else here. This nginx serves:

| Path | File |
|---|---|
| `GET /` | `index.html` |
| `GET /player` | `player.html` |
| `GET /player/login` | `player_login.html` (any other method: 403) |
| `GET /static/…` | JS, CSS, fonts (with their OFL licences) |
| `GET /version.txt` | the `VERSION` file, `Cache-Control: no-store`; the kiosk and the client poll it to spot a new deploy |
| `GET /healthz` | `ok` (only reachable from the cluster, since the route sends `/healthz` to the back) |

Anything else is a 404.

## How the pages find their session

- `static/client.js` calls `GET /api/session` first. On 401 (or a player session) it goes to `/auth/login`; on `{"kind":"user","csrf":…}` it fills the logout form's hidden `csrf` field, then opens `/ws/client`.
- `static/player.js` calls `GET /api/session`; on 401 it goes to `/player/login`, otherwise it opens `/ws/player`.
- `static/player_login.js` calls `GET /api/prelogin`, which sets the `teubby_csrf_pre` cookie and returns the same token; the script puts it in the form and enables the submit button.

No inline script or style: the CSP in `nginx.conf` forbids them. It also allows the YouTube IFrame API, the SoundCloud widget, the youtube-nocookie mirror, ytimg/sndcdn thumbnails and the same-host `wss://` connection. `Permissions-Policy` allows autoplay (and EME for YouTube) for the page and the player iframes only.

## Image

`nix build .#image` gives `ghcr.io/orysse/teubby-front:<VERSION>`: nginx as `65534:65534` on port `8080`, read-only root filesystem friendly (writes only to `/tmp`, so mount an `emptyDir` there). A tag `vX.Y.Z` publishes `X.Y.Z` and `X.Y` (see `.github/workflows/build.yml`). The version lives in `VERSION`.

```sh
nix flake check        # nginx -t on the config, node --check on the JS
nix run .#preview      # the image's nginx on http://localhost:8080 (pages only, no back)
```

Static files are not fingerprinted, so JS and CSS are served with `Cache-Control: no-cache` (ETag revalidation); fonts are cached 30 days; pages are never cached stale.
