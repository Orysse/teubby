// "/": pick where to go. Finish a pending room invite, then the remembered room, the only room, or a list.
import { loadSession } from './ui.js';
import { _ } from './i18n.js';
import { PENDING_KEY, fetchRooms, joinRoom, lastRoom, roomUrl, showGone } from './rooms.js';

const go = async (slug) => { location.replace(roomUrl(slug) + location.search); await new Promise(() => {}); }; // keeps ?spotify=…

export async function run() {
  const session = await loadSession(); // 401: goes to /login, the pending code stays in sessionStorage
  let note = '';
  const code = (() => { try { return sessionStorage.getItem(PENDING_KEY); } catch { return null; } })();
  if (code) {
    const { status, body } = await joinRoom(code, session?.csrf);
    if (status === 200 && typeof body?.slug === 'string') {
      try { sessionStorage.removeItem(PENDING_KEY); } catch { /* ignore */ }
      await go(body.slug);
    } else if (status === 404) {
      try { sessionStorage.removeItem(PENDING_KEY); } catch { /* ignore */ }
      note = _('Ce lien n’est plus valable.');
    } else note = _('Impossible de rejoindre la salle pour le moment. Recharge la page pour réessayer.'); // the code is kept
  }

  const rooms = await fetchRooms();
  if (!rooms) { showGone(_('Connexion impossible'), _('Tes salles n’ont pas pu être chargées. Recharge la page.'), [], { plain: true, note }); return; }
  const slugs = rooms.map((r) => r.slug), last = lastRoom();
  if (!note && last && slugs.includes(last)) await go(last);
  if (!note && rooms.length === 1) await go(slugs[0]);
  if (rooms.length === 0) {
    showGone(_('Aucune salle'), _('Tu n’es membre d’aucune salle. Demande un lien d’invitation.'), [], { plain: true, note });
    if (session?.is_admin) document.getElementById('gone-more').hidden = false; // a global admin can still reach /admin
  } else showGone(_('Choisis une salle'), rooms.length > 1 ? _('Tu es membre de plusieurs salles.') : '', rooms, { plain: true, note });
}
