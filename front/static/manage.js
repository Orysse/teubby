// /r/<slug>/manage: pause, queues, room invitations and members, over the room's /ws/client?room=<slug>.
import { connect } from './ws.js';
import { h, fill, plural, toast, confirmDialog, loadSession, features, nowGuard, FEATURE_DISABLED } from './ui.js';
import { initInvites, when } from './invites.js';
import { slugFromPath, roomUrl, roomGuard, ROLES } from './rooms.js';

const $ = (id) => document.getElementById(id);
const ERRORS = {
  feature_disabled: FEATURE_DISABLED,
  forbidden: 'Réservé aux gestionnaires de la salle.', not_found: 'Introuvable : la liste a changé.', room_not_found: 'Cette salle n’existe plus.',
  busy: 'Le serveur est occupé. Réessaie dans un instant.', bad_request: 'Requête invalide.', internal_error: 'Erreur interne. Réessaie.',
};

const slug = slugFromPath();
const feat = features(await loadSession()); // 401: goes to /login
const declarative = feat.rooms_mode === 'declarative', roomInvites = feat.room_invites && !declarative;
$('panel-invites').hidden = !roomInvites; $('members-note').hidden = !declarative;
$('back-link').href = $('denied-back').href = slug ? roomUrl(slug) : '/';

let state = null, conn = { state: 'connecting' }, fatalCode = null, allowed = false, memberReq = null, seq = 0;
const onAir = nowGuard(); // a double click on Passer must not skip the next track too

const guard = roomGuard(slug, () => ws.stop());
const ws = connect({
  path: `/ws/client?room=${encodeURIComponent(slug)}`,
  fatal: [4001, 4003, 4004],
  onStatus: (s) => { conn = s; if (s.state === 'retry' && !state) guard.check(); renderStrips(); },
  onFatal: (code) => {
    if (code === 4004) guard.gone('Tu as été retiré de cette salle.', '');
    else { fatalCode = code; renderStrips(); }
  },
  onMessage: (m) => {
    if (m.type === 'state') onState(m);
    else if (m.type === 'rooms') guard.setRooms(Array.isArray(m.rooms) ? m.rooms : []);
    else if (m.type === 'notice') toast(m.message, m.level);
    else if (allowed && invites.handle(m)) { /* room invitations */ }
    else if (m.type === 'members' && m.request_id === memberReq) renderMembers(m.members || []);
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

const invites = initInvites({ h, send, toast, confirmDialog, kind: 'room_invite', accounts: false, list: roomInvites });

function listMembers() { memberReq = 'm' + ++seq; send({ type: 'member.list', request_id: memberReq }); }

function onState(m) {
  state = m;
  onAir.seen(m.now);
  if (!m.me.can_manage) { // a plain member: nothing to do here
    ws.stop(); allowed = false;
    $('manage-body').hidden = true; $('manage-status').hidden = true; $('denied').hidden = false;
    $('h-denied').focus();
    return;
  }
  if (!allowed) { allowed = true; $('manage-body').hidden = false; $('manage-status').hidden = true; invites.refresh(); listMembers(); }
  render();
}

$('btn-pause').addEventListener('click', () => state && send({ type: state.room.paused ? 'admin.resume' : 'admin.pause' }));
$('btn-skip').addEventListener('click', () => state?.now && onAir.settled() && send({ type: 'skip', play_id: state.now.play_id }));
$('members-refresh').addEventListener('click', listMembers);

function render() {
  const { room, now, rotation } = state;
  $('manage-title').textContent = `Gérer la salle : ${room.name || slug}`;
  document.title = `Teubby - gérer ${room.name || slug}`;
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
  if (members) renderMembers(members); // my role may have changed
}

// Managers cannot remove managers or admins; only an admin removes a manager; nobody removes themself here ("Quitter cette salle").
let members = null;
const canRemove = (m) => !declarative && state && m.sub !== state.me.sub && (m.role === 'member' || (m.role === 'manager' && state.me.role === 'admin'));
function renderMembers(list) {
  members = list;
  $('members-meta').textContent = plural(list.length, 'membre', 'membres');
  $('members-empty').hidden = list.length > 0;
  fill($('members'), list.map((m) => h('li', { class: 'inv__row' },
    h('div', { class: 'inv__main' },
      h('p', { class: 'inv__title' }, m.name, m.role !== 'member' ? h('span', { class: 'inv__status', text: ROLES[m.role] || m.role }) : null),
      h('p', { class: 'inv__meta', text: `Membre depuis le ${when(m.joined_at)}` })),
    canRemove(m) ? h('button', {
      type: 'button', class: 'btn btn--small btn--quiet btn--danger', text: 'Retirer', 'data-focus': 'rm-' + m.sub, 'aria-label': `Retirer ${m.name} de la salle`,
      onclick: async () => {
        if (!await confirmDialog(`Retirer ${m.name} ?`, 'Sa file de cette salle est vidée. Il lui faudra un nouveau lien d’invitation pour revenir.', 'Retirer')) return;
        send({ type: 'member.remove', sub: m.sub }); toast(`${m.name} retiré de la salle.`); listMembers();
      },
    }) : null)));
}

function renderStrips() {
  const msgs = [];
  if (fatalCode === 4003) msgs.push(['Ta session a expiré. ', h('a', { href: '/login', text: 'Se reconnecter' })]);
  else if (fatalCode === 4001 || fatalCode === 'version') msgs.push(['Connexion fermée. ', h('a', { href: location.pathname, text: 'Recharger la page' })]);
  else if (conn.state === 'retry') msgs.push([state ? 'Connexion perdue, nouvelle tentative en cours. Les infos affichées peuvent être périmées.' : 'Connexion au serveur impossible, nouvelle tentative en cours.']);
  fill($('strips'), msgs.map(([text, extra]) => h('p', { class: 'strip strip--warn' }, text, extra)));
}
