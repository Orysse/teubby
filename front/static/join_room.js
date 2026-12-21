// /join-room#code=…: join a room from an invite link. The code lives in the fragment, is removed from the address bar
// at once and never goes into a URL: it travels in the body of POST /api/rooms/join.
import { loadSession, features } from './ui.js';
import { _ } from './i18n.js';
import { PENDING_KEY, joinRoom, roomUrl, rememberRoom } from './rooms.js';

const $ = (id) => document.getElementById(id);
const code = new URLSearchParams(location.hash.slice(1)).get('code') || '';
history.replaceState(null, '', location.pathname);

const invalid = () => { $('jr-status').hidden = true; $('jr-retry').hidden = true; $('jr-invalid').hidden = false; };

async function run() {
  $('jr-retry').hidden = true;
  $('jr-status').textContent = _('Vérification du lien…'); $('jr-status').hidden = false;
  const me = await loadSession({ anonymous: true }); // null: network or 5xx
  const f = features(me);
  if (!f.room_invites || f.rooms_mode === 'declarative') {
    $('jr-status').hidden = true; $('jr-disabled').hidden = false;
    return;
  }
  if (!code) return invalid();
  if (me && me.kind !== 'user') { // log in first: the app at "/" finishes the join
    try { sessionStorage.setItem(PENDING_KEY, code); } catch { /* ignore */ }
    location.replace('/login');
    return;
  }
  const { status, body } = me?.csrf ? await joinRoom(code, me.csrf) : { status: 0, body: null };
  if (status === 200 && typeof body?.slug === 'string') { rememberRoom(body.slug); location.replace(roomUrl(body.slug)); return; }
  if (status === 404) return invalid();
  $('jr-status').textContent = _('Impossible de rejoindre la salle pour le moment.');
  $('jr-retry').hidden = false;
}
$('jr-retry').addEventListener('click', run);
await run();
