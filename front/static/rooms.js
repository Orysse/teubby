// Rooms ("guilds"): what the pages share. Text only, never innerHTML.
// Expects, in the page that shows the "gone" block: #gone (a <main>), #gone-box, #gone-title, #gone-text, #gone-note, #gone-links, #gone-more.
import { h, fill } from './ui.js';
import { post } from './local_auth.js';
import { _ } from './i18n.js';

const $ = (id) => document.getElementById(id);
export const ROOM_KEY = 'teubby.room';        // localStorage: the room `/` opens
export const PENDING_KEY = 'teubby.pendingRoomCode'; // sessionStorage: an invite code waiting for a login
export const ROLES = { member: _('membre'), manager: _('gestionnaire'), admin: _('admin') };

export const slugFromPath = () => /^\/r\/([^/]+)/.exec(location.pathname)?.[1] ?? null;
export const roomUrl = (slug) => `/r/${encodeURIComponent(slug)}`;

// Storage can be blocked (private mode): the app works without it.
export const lastRoom = () => { try { return localStorage.getItem(ROOM_KEY); } catch { return null; } };
export const rememberRoom = (slug) => { try { localStorage.setItem(ROOM_KEY, slug); } catch { /* ignore */ } };
export const forgetRoom = (slug) => { try { if (localStorage.getItem(ROOM_KEY) === slug) localStorage.removeItem(ROOM_KEY); } catch { /* ignore */ } };

// GET /api/rooms: the rooms I belong to (all of them for a global admin). 401 goes to /login and never resolves.
// Null when the answer is unusable (network, 5xx).
export async function fetchRooms() {
  const res = await fetch('/api/rooms', { credentials: 'same-origin', cache: 'no-store' }).catch(() => null);
  if (res?.status === 401) { location.replace('/login'); await new Promise(() => {}); }
  const list = res?.ok ? await res.json().catch(() => null) : null;
  return Array.isArray(list) ? list.filter((r) => r && typeof r.slug === 'string') : null;
}

// POST /api/rooms/join {code} with the session CSRF token: {status, body}, status 0 = network failure.
export const joinRoom = (code, csrf) => post('/api/rooms/join', { code }, csrf);

const roomItem = (r) => h('li', {},
  h('a', { class: 'roomlist__item', href: roomUrl(r.slug), 'data-focus': 'room-' + r.slug },
    h('span', { class: 'roomlist__name', text: r.name || r.slug }),
    h('span', { class: 'roomlist__role', text: ROLES[r.role] || '' })));

// Takes over the page: hides the content, shows a title, a text and links to the rooms.
export function showGone(title, text, rooms, { plain = false, note = '' } = {}) {
  for (const e of document.querySelectorAll('body > main:not(#gone), body > footer, .skip-link, .topbar__user, #roomsel')) e.hidden = true;
  $('gone-box').classList.toggle('denied--plain', plain);
  $('gone-title').textContent = title;
  text ||= rooms.length ? _('Tes salles :') : '';
  $('gone-text').textContent = text; $('gone-text').hidden = !text;
  $('gone-links').hidden = rooms.length === 0;
  fill($('gone-links'), rooms.map(roomItem));
  $('gone').hidden = false;
  $('gone-title').focus();
  $('gone-note').textContent = note; $('gone-note').hidden = !note;
}

// Header selector: current room name + the other rooms. Close it on Escape, outside click and focus leaving.
export function renderRoomSelect(rooms, slug) {
  const cur = rooms.find((r) => r.slug === slug), others = rooms.filter((r) => r.slug !== slug);
  if (cur) $('room-name').textContent = cur.name || cur.slug;
  fill($('room-list'), others.length ? others.map(roomItem) : [h('li', { class: 'roomsel__none', text: _('Aucune autre salle.') })]);
}
export function initRoomSelect(slug) {
  const d = $('roomsel');
  $('room-name').textContent = slug;
  d.hidden = false;
  d.addEventListener('keydown', (ev) => { if (ev.key === 'Escape' && d.open) { d.open = false; d.querySelector('summary').focus(); } });
  d.addEventListener('focusout', (ev) => { if (d.open && ev.relatedTarget && !d.contains(ev.relatedTarget)) d.open = false; });
  document.addEventListener('click', (ev) => { if (d.open && !d.contains(ev.target)) d.open = false; });
}

// The room socket cannot serve this room: unknown or not a member (the browser only sees a failed upgrade),
// removed (close 4004) or left. One "gone" screen at most; the socket is stopped.
export function roomGuard(slug, stop) {
  let shown = false, busy = false, known = [];
  async function gone(title, text, list) {
    if (shown) return;
    shown = true; stop(); forgetRoom(slug);
    showGone(title, text, (list ?? (await fetchRooms()) ?? known).filter((r) => r.slug !== slug));
  }
  return {
    gone,
    setRooms(list) { known = list; },
    // Call on each failed connection attempt before the first state.
    async check() {
      if (shown || busy) return;
      busy = true;
      const list = await fetchRooms();
      busy = false;
      if (list && !list.some((r) => r.slug === slug)) gone(_('Salle introuvable'), _('La salle « {slug} » n’existe pas, ou tu n’en es pas membre.', { slug }), list);
    },
  };
}
