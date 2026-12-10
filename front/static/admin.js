// /admin: room controls, rotation queues, invitations and local accounts, over its own /ws/client connection.
import { connect } from './ws.js';
import { h, fill, plural, toast, confirmDialog, loadSession } from './ui.js';
import { initInvites } from './invites.js';

const $ = (id) => document.getElementById(id);
const ERRORS = { forbidden: 'Réservé aux admins.', not_found: 'Introuvable : la liste a changé.', busy: 'Le serveur est occupé. Réessaie dans un instant.', bad_request: 'Requête invalide.', internal_error: 'Erreur interne. Réessaie.' };

await loadSession(); // 401: goes to /login

let state = null, conn = { state: 'connecting' }, fatalCode = null, isAdmin = false;

const ws = connect({
  path: '/ws/client',
  fatal: [4001, 4003],
  onStatus: (s) => { conn = s; renderStrips(); },
  onFatal: (code) => { fatalCode = code; renderStrips(); },
  onMessage: (m) => {
    if (m.type === 'state') onState(m);
    else if (m.type === 'notice') toast(m.message, m.level);
    else if (isAdmin && invites.handle(m)) { /* invites, accounts */ }
    else if (m.type === 'error') {
      if (m.code === 'incompatible_version') { fatalCode = 'version'; renderStrips(); return; }
      toast(ERRORS[m.code] || m.message || 'Erreur.', 'error');
    }
  },
});

function send(msg) {
  if (!ws.send(msg)) { toast('Connexion perdue, action non envoyée.', 'warn'); return false; }
  return true;
}

const invites = initInvites({ h, send, toast, confirmDialog });

function onState(m) {
  state = m;
  if (!m.me.is_admin) { // not an admin: nothing else to do here
    ws.stop(); isAdmin = false;
    $('admin-body').hidden = true; $('admin-status').hidden = true; $('denied').hidden = false;
    $('h-denied').focus();
    return;
  }
  if (!isAdmin) { isAdmin = true; $('admin-body').hidden = false; $('admin-status').hidden = true; invites.refresh(); }
  render();
}

$('btn-pause').addEventListener('click', () => state && send({ type: state.room.paused ? 'admin.resume' : 'admin.pause' }));
$('btn-skip').addEventListener('click', () => state?.now && send({ type: 'skip', play_id: state.now.play_id }));

function render() {
  const { room, now, rotation } = state;
  $('room-paused').textContent = room.paused ? 'En pause' : 'En cours';
  $('btn-pause').textContent = room.paused ? 'Reprendre la lecture' : 'Mettre en pause';
  $('room-player').textContent = !room.player_online ? 'Hors ligne' : room.player_stalled ? 'En ligne, ne répond plus' : 'En ligne';
  $('room-now').replaceChildren(...(now
    ? [h('strong', { text: now.track.title }), ` · ${now.track.uploader} · ajouté par ${now.owner.name}`]
    : ['Rien en lecture']));
  $('btn-skip').disabled = !now;

  $('files-meta').textContent = rotation.length ? plural(rotation.length, 'personne', 'personnes') : '';
  $('files-empty').hidden = rotation.length > 0;
  fill($('files'), rotation.map((r, i) => h('li', {},
    h('span', { class: 'adminrot__rank', text: String(i + 1) }),
    h('span', { class: 'adminrot__name', text: r.name }),
    h('span', { class: 'adminrot__len', text: plural(r.queue_len, 'morceau', 'morceaux') }),
    h('button', {
      type: 'button', class: 'btn btn--small btn--quiet btn--danger', text: 'Vider la file', 'data-focus': 'clear-' + r.sub,
      'aria-label': `Vider la file de ${r.name}`, disabled: r.queue_len === 0,
      onclick: async () => {
        if (await confirmDialog(`Vider la file de ${r.name} ?`, `Ses ${plural(r.queue_len, 'morceau', 'morceaux')} seront supprimés.`, 'Vider la file')) send({ type: 'admin.clear_queue', user_sub: r.sub });
      },
    }))));
}

function renderStrips() {
  const msgs = [];
  if (fatalCode === 4003) msgs.push(['Ta session a expiré. ', h('a', { href: '/login', text: 'Se reconnecter' })]);
  else if (fatalCode === 4001 || fatalCode === 'version') msgs.push(['Connexion fermée. ', h('a', { href: '/admin', text: 'Recharger la page' })]);
  else if (conn.state === 'retry') msgs.push([state ? 'Connexion perdue, nouvelle tentative en cours. Les infos affichées peuvent être périmées.' : 'Connexion au serveur impossible, nouvelle tentative en cours.']);
  fill($('strips'), msgs.map(([text, extra]) => h('p', { class: 'strip strip--warn' }, text, extra)));
}
