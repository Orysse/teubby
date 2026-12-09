// Source tag shared by the client and the kiosk: "YT" on screen, "YouTube" for screen readers.
const TAGS = { yt: ['YT', 'YouTube'], sc: ['SC', 'SoundCloud'], nd: ['ND', 'Navidrome'], sp: ['SP', 'Spotify'], dz: ['DZ', 'Deezer'] };
export function srcTag(source) {
  const [short, name] = TAGS[source] || [String(source).toUpperCase(), String(source)];
  const el = (cls, text) => Object.assign(document.createElement('span'), { className: cls, textContent: text });
  const tag = el('src', '');
  const vis = el('', short);
  vis.setAttribute('aria-hidden', 'true');
  tag.append(vis, el('sr-only', name + ' '));
  return tag;
}
