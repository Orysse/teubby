---
colors:
  ink: "#14161F"          # text
  ink-muted: "#5A5F73"    # secondary text (AA on surface and neutral)
  surface: "#FFFFFF"
  neutral: "#F3F3F3"      # EPITA Neutre: page bands, table headers
  line: "#D9DAE0"         # 1 px borders
  blue: "#2E3C9F"         # Bleu EPITA: on-air banner, primary buttons, focus
  citron: "#D6FF62"       # EPITA Citron: progress bar on blue, "me" marker
  rose: "#FFC8F2"         # EPITA Rose: new item / info badge only
  danger: "#B3261E"       # errors, destructive
  on-blue: "#FFFFFF"
typography:
  display: { family: "Space Grotesk", source: "self-hosted woff2, OFL", weights: [500, 700] }
  ui: { family: "Raleway", source: "self-hosted woff2, OFL", weights: [400, 500, 700], features: "lnum, tnum for times" }
  scale_px: { xs: 12, sm: 14, base: 16, lg: 20, xl: 28, banner: 36 }
  line_height: { tight: 1.15, base: 1.5 }
spacing: { unit_px: 4, scale: [4, 8, 12, 16, 24, 32, 48] }
radii: { none: 0, sm: 2 }   # Forge is square; 2 px only on inputs/badges
motion:
  durations_ms: { fast: 120, base: 200 }
  easing: "cubic-bezier(.2,0,0,1)"
  moves: [progress bar (linear, driven by state), toast in/out, button press]
  never: [entrance animations, hover lift, layout shifts on state push]
  reduced_motion: "progress still updates; no transitions"
signal: "The full-width Bleu EPITA on-air banner with a Citron progress bar; everything else is white, ink and 1 px lines."
---

# Design rationale

**Why Forge.** Teubby is an internal EPITA tool; it should look like the other Forge apps, not like
a music app. The palette, the Space Grotesk / Raleway pair and the square corners come from Forge
as given. Nothing is invented on top.

**The signal.** One band in Bleu EPITA at the top of the client page holds what the room is
hearing: title (Space Grotesk 36/28 px), "ajouté par", times, and a Citron progress bar. It is the
only saturated area. The rotation, the add field and the queue sit below on white with 1 px
`line` borders and `neutral` row headers, like the Forge table.

Citron appears in exactly two places: the progress bar on blue, and the "me" marker in the
rotation (Citron fill, ink text). Rose is reserved for a "nouveau" badge on a just-added item.

**Kiosk.** The iframe fills the screen. A 56 px bottom bar in Bleu EPITA repeats the signal at
room scale: owner name + title in white, "Ensuite : <name>" right-aligned, Citron progress line on
top of the bar. Idle screen: blue field, wordmark, "En attente d'un morceau".

**Queue row (Spotify trait).** 48 px thumbnail, title over uploader, duration right in tabular
figures, remove button revealed on hover and always present for keyboard/touch.

**Deliberately absent.** Dark mode, gradients, shadows (borders instead), cards in a grid,
mono micro-labels, entrance animations, icons beyond a few strokes (play, skip, remove, leave).

## Accessibility (contrast to verify in build)
- `on-blue` #FFF on `blue` #2E3C9F ≈ 9.6:1 — AA ok for all text.
- `ink` on `citron` #D6FF62 — high, ok. **Citron is never text and never on white** (≈1.2:1).
- `ink-muted` #5A5F73 on `neutral` #F3F3F3 ≈ 5.9:1 — AA ok.
- `danger` on white ≈ 6.5:1.
- Focus: 2 px `blue` outline + 2 px white offset; on the banner, 2 px `citron` outline.
- Progress bar has `role="progressbar"` with aria values; times in text, not only the bar.
- Vote and skip buttons are real `<button>`s; state changes announced through one `aria-live="polite"` region.

## Defaults reviewed
- **Space Grotesk** is on the "reflex font" list. Kept because Forge prescribes it for titles.
- **Square corners, 1 px borders**: Forge trait, not a default.
- No other item from the default list is used.
