// /r/<slug>/manage: pause, queues, room invitations and members, over the room's /ws/client?room=<slug>.
import { connect } from './ws.js';
import { h, fill, plural, toast, toastNotice, confirmDialog, loadSession, features, nowGuard, FEATURE_DISABLED } from './ui.js';
import { _ } from './i18n.js';
import { initInvites, when } from './invites.js';
import { slugFromPath, roomUrl, roomGuard, ROLES } from './rooms.js';

const $ = (id) => document.getElementById(id);
const ERRORS = {
  feature_disabled: FEATURE_DISABLED,
  forbidden: _('Réservé aux gestionnaires de la salle.'), not_found: _('Introuvable : la liste a changé.'), room_not_found: _('Cette salle n’existe plus.'),
  busy: _('Le serveur est occupé. Réessaie dans un instant.'), bad_request: _('Requête invalide.'), internal_error: _('Erreur interne. Réessaie.'),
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
    if (code === 4004) guard.gone(_('Tu as été retiré de cette salle.'), '');
    else { fatalCode = code; renderStrips(); }
  },
  onMessage: (m) => {
    if (m.type === 'state') onState(m);
    else if (m.type === 'rooms') guard.setRooms(Array.isArray(m.rooms) ? m.rooms : []);
    else if (m.type === 'notice') toastNotice(m);
    else if (allowed && invites.handle(m)) { /* room invitations */ }
    else if (m.type === 'members' && m.request_id === memberReq) renderMembers(m.members || []);
    else if (m.type === 'error') {
      if (m.code === 'incompatible_version') { fatalCode = 'version'; renderStrips(); return; }
      toast(ERRORS[m.code] || m.message || _('Erreur.'), 'error');
    }
  },
});

function send(msg) {
  if (!ws.send(msg)) { toast(_('Connexion perdue, action non envoyée.'), 'warn'); return false; }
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
  $('manage-title').textContent = _('Gérer la salle : {name}', { name: room.name || slug });
  document.title = _('Teubby - gérer {name}', { name: room.name || slug });
  $('room-paused').textContent = room.paused ? _('En pause') : _('En cours');
  $('btn-pause').textContent = room.paused ? _('Reprendre la lecture') : _('Mettre en pause');
  $('room-player').textContent = !room.player_online ? _('Hors ligne') : room.player_stalled ? _('En ligne, ne répond plus') : _('En ligne');
  $('room-now').replaceChildren(...(now
    ? [h('strong', { text: now.track.title }), _(' · {uploader} · ajouté par {owner}', { uploader: now.track.uploader, owner: now.owner.name })]
    : [_('Rien en lecture')]));
  $('btn-skip').disabled = !now;

  $('files-meta').textContent = rotation.length ? plural(rotation.length, 'personne', 'personnes') : '';
  $('files-empty').hidden = rotation.length > 0;
  fill($('files'), rotation.map((r, i) => h('li', {},
    h('span', { class: 'adminrot__rank', text: String(i + 1) }),
    h('span', { class: 'adminrot__name', text: r.name }),
    h('span', { class: 'adminrot__len', text: plural(r.queue_len, 'morceau', 'morceaux') + (r.playlist ? _(' + playlist') : '') }),
    h('button', {
      type: 'button', class: 'btn btn--small btn--quiet btn--danger', text: _('Vider la file'), 'data-focus': 'clear-' + r.sub,
      'aria-label': _('Vider la file de {name}', { name: r.name }), disabled: r.queue_len === 0 && !r.playlist,
      onclick: async () => {
        if (await confirmDialog(_('Vider la file de {name} ?', { name: r.name }), _('Ses {count} seront supprimés et sa playlist active arrêtée.', { count: plural(r.queue_len, 'morceau', 'morceaux') }), _('Vider la file'))) send({ type: 'admin.clear_queue', user_sub: r.sub });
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
      h('p', { class: 'inv__meta', text: _('Membre depuis le {date}', { date: when(m.joined_at) }) })),
    canRemove(m) ? h('button', {
      type: 'button', class: 'btn btn--small btn--quiet btn--danger', text: _('Retirer'), 'data-focus': 'rm-' + m.sub, 'aria-label': _('Retirer {name} de la salle', { name: m.name }),
      onclick: async () => {
        if (!await confirmDialog(_('Retirer {name} ?', { name: m.name }), _('Sa file de cette salle est vidée. Il lui faudra un nouveau lien d’invitation pour revenir.'), _('Retirer'))) return;
        send({ type: 'member.remove', sub: m.sub }); toast(_('{name} retiré de la salle.', { name: m.name })); listMembers();
      },
    }) : null)));
}

function renderStrips() {
  const msgs = [];
  if (fatalCode === 4003) msgs.push([_('Ta session a expiré. '), h('a', { href: '/login', text: _('Se reconnecter') })]);
  else if (fatalCode === 4001 || fatalCode === 'version') msgs.push([_('Connexion fermée. '), h('a', { href: location.pathname, text: _('Recharger la page') })]);
  else if (conn.state === 'retry') msgs.push([state ? _('Connexion perdue, nouvelle tentative en cours. Les infos affichées peuvent être périmées.') : _('Connexion au serveur impossible, nouvelle tentative en cours.')]);
  fill($('strips'), msgs.map(([text, extra]) => h('p', { class: 'strip strip--warn' }, text, extra)));
}
