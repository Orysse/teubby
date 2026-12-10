# Teubby — front brief

## Purpose
Office "watch together": coworkers paste YouTube/SoundCloud links into a personal queue; the
server plays queues in round-robin (one track per person) on a kiosk in the room.

- **Audience**: ~20 EPITA coworkers, at their desk (laptop first), sometimes on a phone.
- **Mode**: operate. Quiet tool, one loud element.
- **Primary task (client)**: see what is playing and who is next, in 3 s. Adding a link comes second.
- **Primary task (kiosk)**: play the video full screen; tell the room whose track it is and what's next.

## Screens (v1)
1. **Client** `/` (`web/templates/client.html`), in order:
   1. On-air banner: title, uploader, "ajouté par <name>", elapsed / duration, progress bar.
      Owner/admin: "Passer". Others: skip vote (`count / threshold`, voters on hover/focus).
   2. Rotation: names in play order with `queue_len`; me highlighted with "dans N morceaux".
   3. Add field: paste a URL, submit, inline error from `error.code`.
   4. My queue: dense list (thumbnail, title, uploader, duration, remove). Max 30.
   5. Footer actions: "Je pars" (leave rotation, confirm), logout. "Quitter cette salle" (membership, confirm). Room controls (pause/resume, clear a queue, room invitations, members) live on `/r/<slug>/manage` ("Gérer la salle" in the header for managers); global admin (rooms, account invitations) on `/admin`. The header has a room selector.
   6. Optional muted mirror (youtube-nocookie iframe), off by default, toggle.
   - States: nothing playing, player offline, player stalled, paused, disconnected/reconnecting
     (`grace_remaining_s`), notices (toast).
2. **Kiosk** `/player` (`web/templates/player.html`): iframe full screen, thin bottom bar
   (owner + title, next person). No interaction. Waiting screen when idle.
3. **Player login** `/player/login`: one token field, one button.

## Content inventory
| Item | Status |
|---|---|
| Copy (French, neutral labels) | to write during build, real lengths |
| Track titles, thumbnails | live from `state` (yt / sndcdn thumbnails) |
| Brand | EPITA Forge: colors and fonts given (see DESIGN.md) |
| Logo | none needed; wordmark "Teubby" in Space Grotesk |

## References
- **Spotify "À suivre"**: density of the queue row (small cover, title over artist, duration right).
- **EPITA Forge** (internal design system): palette, type pair, square corners, 1 px borders,
  compact inputs, small solid badges.

## Constraints
- No framework, no build step: plain HTML (`html/template`) + one CSS + vanilla JS modules in
  `web/static/`, embedded in the Go binary.
- Strict CSP: no inline script or style; CSRF token read from `<meta name="csrf-token">`.
- Fonts self-hosted in `web/static/fonts/` (OFL), no Google Fonts request.
- Light theme only. WCAG AA.
- Contract: `docs/protocol.md` (WS v1). Render the last `state` received; never invent state.

## Done when
- Clean at 1440 px and 375 px in a real browser.
- WCAG AA: contrast pairs checked, full keyboard use, visible focus.
- Zero CSP violations in the console with the real YouTube and SoundCloud iframes.
