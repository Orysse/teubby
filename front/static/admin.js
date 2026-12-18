// /admin: rooms, invitations and local accounts for global admins, over the lobby /ws/client (no room, no state).
// Admin rights come from /api/session (is_admin); the server still checks every command.
import { connect } from './ws.js';
import { h, fill, plural, toast, toastNotice, confirmDialog, loadSession, features, FEATURE_DISABLED } from './ui.js';
import { _ } from './i18n.js';
import { initInvites, when } from './invites.js';
import { roomUrl, ROLES } from './rooms.js';

const $ = (id) => document.getElementById(id);
const ERRORS = {
  feature_disabled: FEATURE_DISABLED, forbidden: _('Réservé aux admins.'), not_found: _('Introuvable : la liste a changé.'), busy: _('Le serveur est occupé. Réessaie dans un instant.'),
  bad_request: _('Requête invalide.'), internal_error: _('Erreur interne. Réessaie.'),
  room_not_found: _('Cette salle n’existe plus.'), slug_taken: _('Cette adresse est déjà prise.'),
  invalid_slug: _('Adresse invalide : 2 à 32 caractères, lettres minuscules, chiffres et tirets, sans tiret au début ni à la fin.'),
  invalid_name: _('Le nom de la salle est vide ou trop long.'), last_room: _('Impossible : il faut garder au moins une salle.'),
};
const SLUG = /^[a-z0-9](?:[a-z0-9-]{0,30}[a-z0-9])$/;

const session = await loadSession(); // 401: goes to /login
if (!session?.is_admin) {
  $('admin-body').hidden = true; $('admin-status').hidden = true; $('denied').hidden = false; $('h-denied').focus();
  await new Promise(() => {}); // stop here: no socket for non-admins
}

const feat = features(session), declarative = feat.rooms_mode === 'declarative';
$('panel-invites').hidden = !feat.account_invites;
$('panel-accounts').hidden = !feat.local_accounts;
$('room-form').hidden = declarative; $('rooms-note').hidden = !declarative; // declarative: rooms come from the OIDC groups, read-only
$('inv-room').closest('.inv__field').hidden = declarative; // left on "Aucune salle": the invite joins no room

let conn = { state: 'connecting' }, fatalCode = null, isAdmin = false, rooms = [], creating = null, seq = 0;
const open = new Map();      // slug -> members[] | null: rooms whose "Membres" view is expanded
const memberReqs = new Map(); // request_id -> slug

const ws = connect({
  path: '/ws/client',
  fatal: [4001, 4003],
  onStatus: (s) => { conn = s; renderStrips(); },
  onFatal: (code) => { fatalCode = code; renderStrips(); },
  onOpen: () => { becomeAdmin(); invites.refresh(); for (const slug of open.keys()) loadMembers(slug); },
  onMessage: (m) => {
    if (m.type === 'rooms') onRooms(m.rooms);
    else if (m.type === 'notice') toastNotice(m);
    else if (m.type === 'invites' || m.type === 'accounts') { becomeAdmin(); invites.handle(m); }
    else if (isAdmin && invites.handle(m)) { /* invite_created, create errors */ }
    else if (m.type === 'members' && memberReqs.has(m.request_id)) {
      const slug = memberReqs.get(m.request_id); memberReqs.delete(m.request_id);
      if (open.has(slug)) { open.set(slug, m.members || []); renderRooms(); }
    } else if (m.type === 'error') {
      if (m.code === 'incompatible_version') { fatalCode = 'version'; renderStrips(); return; }
      creating = null;
      toast(ERRORS[m.code] || m.message || _('Erreur.'), 'error');
    }
  },
});

function send(msg) {
  if (!ws.send(msg)) { toast(_('Connexion perdue, action non envoyée.'), 'warn'); return false; }
  return true;
}

const invites = initInvites({ h, send, toast, confirmDialog, accounts: feat.local_accounts, list: feat.account_invites });

function becomeAdmin() {
  if (isAdmin) return;
  isAdmin = true; $('admin-body').hidden = false; $('admin-status').hidden = true;
  renderRooms();
}

// --- rooms ---
function onRooms(list) {
  if (!Array.isArray(list)) return;
  rooms = list;
  for (const slug of [...open.keys()]) if (!rooms.some((r) => r.slug === slug)) open.delete(slug);
  if (creating && rooms.some((r) => r.slug === creating)) {
    $('room-form').reset(); hint(); creating = null; toast(_('Salle créée.'));
  }
  if (isAdmin) renderRooms();
}

function loadMembers(slug) {
  const id = 'm' + ++seq;
  memberReqs.set(id, slug);
  send({ type: 'room.members', request_id: id, slug });
}

function renderRooms() {
  $('rooms-meta').textContent = rooms.length ? plural(rooms.length, 'salle', 'salles') : '';
  $('rooms-empty').hidden = rooms.length > 0;
  // The invitation form can also attach an invite to a room.
  const sel = $('inv-room'), cur = sel.value;
  sel.replaceChildren(h('option', { value: '', text: _('Aucune salle') }), ...rooms.map((r) => h('option', { value: r.slug, text: r.name || r.slug })));
  sel.value = rooms.some((r) => r.slug === cur) ? cur : '';

  fill($('room-list'), rooms.map((r) => {
    const name = r.name || r.slug, expanded = open.has(r.slug), members = open.get(r.slug);
    return h('li', { class: 'inv__row inv__row--wrap' },
      h('div', { class: 'inv__main' },
        h('p', { class: 'inv__title' }, name, h('span', { class: 'inv__user', text: r.slug })),
        h('p', { class: 'inv__meta' }, h('a', { class: 'inv__link', href: roomUrl(r.slug), text: roomUrl(r.slug) }))),
      declarative ? null : h('div', { class: 'inv__acts' },
        h('button', {
          type: 'button', class: 'btn btn--small btn--quiet', text: _('Membres'), 'data-focus': 'mem-' + r.slug, 'aria-expanded': String(expanded),
          'aria-controls': 'members-' + r.slug, 'aria-label': _('Membres de {name}', { name }),
          onclick: () => { if (open.has(r.slug)) open.delete(r.slug); else { open.set(r.slug, null); loadMembers(r.slug); } renderRooms(); },
        }),
        h('button', {
          type: 'button', class: 'btn btn--small btn--quiet', text: _('Renommer'), 'data-focus': 'ren-' + r.slug, 'aria-label': _('Renommer {name}', { name }),
          onclick: async () => { const n = await askName(_('Renommer « {name} »', { name }), name); if (n && n !== name) send({ type: 'room.rename', slug: r.slug, name: n }); },
        }),
        h('button', {
          type: 'button', class: 'btn btn--small btn--quiet btn--danger', text: _('Supprimer'), 'data-focus': 'del-' + r.slug, 'aria-label': _('Supprimer {name}', { name }),
          onclick: async () => {
            if (await confirmDialog(_('Supprimer la salle « {name} » ?', { name }), _('La salle, ses files et ses invitations seront supprimées. Cette action est définitive. La dernière salle ne peut pas être supprimée.'), _('Supprimer la salle'))) send({ type: 'room.delete', slug: r.slug });
          },
        })),
      expanded ? membersView(r, members) : null);
  }));
}

function membersView(r, members) {
  const box = h('div', { class: 'inv__sub', id: 'members-' + r.slug });
  if (members === null) { box.append(h('p', { class: 'inv__empty', text: _('Chargement…') })); return box; }
  if (!members.length) { box.append(h('p', { class: 'inv__empty', text: _('Aucun membre.') })); return box; }
  box.append(h('ul', { class: 'inv__list', 'aria-label': _('Membres de {name}', { name: r.name || r.slug }) }, ...members.map((m) => {
    const promote = m.role === 'member', canSet = m.role === 'member' || m.role === 'manager';
    return h('li', { class: 'inv__row' },
      h('div', { class: 'inv__main' },
        h('p', { class: 'inv__title' }, m.name, h('span', { class: 'inv__status', text: ROLES[m.role] || m.role })),
        h('p', { class: 'inv__meta', text: _('Membre depuis le {date}', { date: when(m.joined_at) }) })),
      canSet ? h('button', {
        type: 'button', class: 'btn btn--small btn--quiet', 'data-focus': `role-${r.slug}-${m.sub}`, text: promote ? _('Promouvoir gestionnaire') : _('Rétrograder'),
        'aria-label': _('{action} : {name}', { action: promote ? _('Promouvoir gestionnaire') : _('Rétrograder'), name: m.name }),
        onclick: () => { send({ type: 'room.set_role', slug: r.slug, sub: m.sub, role: promote ? 'manager' : 'member' }); loadMembers(r.slug); },
      }) : null);
  })));
  return box;
}

// Name prompt for a rename; resolves null on cancel.
function askName(title, initial) {
  const d = $('name-dialog'), input = $('name-input');
  d.returnValue = '';
  $('name-title').textContent = title; input.value = initial;
  return new Promise((resolve) => {
    d.addEventListener('close', () => resolve(d.returnValue === 'ok' ? input.value.trim() : null), { once: true });
    d.showModal(); input.select();
  });
}
$('name-input').addEventListener('keydown', (ev) => { if (ev.key === 'Enter') { ev.preventDefault(); $('name-dialog').close('ok'); } });

// --- create form, with a live hint on the address ---
function slugProblem(v) {
  if (v.length < 2) return _('trop court (2 caractères minimum)');
  if (/^-|-$/.test(v)) return _('pas de tiret au début ni à la fin');
  if (!/^[a-z0-9-]+$/.test(v)) return _('lettres minuscules, chiffres et tirets seulement');
  return null;
}
function hint() {
  const v = $('room-slug').value, p = v && slugProblem(v);
  $('room-slug-hint').textContent = !v ? _('2 à 32 caractères : lettres minuscules, chiffres, tirets (pas au début ni à la fin).')
    : p ? _('Adresse invalide : {problem}.', { problem: p }) : _('Adresse : {url}', { url: `${location.origin}/r/${v}` });
}
$('room-slug').addEventListener('input', (ev) => { ev.target.value = ev.target.value.toLowerCase(); hint(); });
const roomError = (t, el) => { $('room-error').textContent = t || ''; $('room-error').hidden = !t; for (const i of $('room-form').querySelectorAll('input')) i.removeAttribute('aria-invalid'); if (el) { el.setAttribute('aria-invalid', 'true'); el.focus(); } };
$('room-form').addEventListener('submit', (ev) => {
  ev.preventDefault();
  const slug = $('room-slug').value.trim(), name = $('room-new-name').value.trim();
  if (!SLUG.test(slug)) return roomError(ERRORS.invalid_slug, $('room-slug'));
  if (!name) return roomError(_('Donne un nom à la salle.'), $('room-new-name'));
  roomError('');
  if (send({ type: 'room.create', slug, name })) creating = slug;
});

function renderStrips() {
  const msgs = [];
  if (fatalCode === 4003) msgs.push([_('Ta session a expiré. '), h('a', { href: '/login', text: _('Se reconnecter') })]);
  else if (fatalCode === 4001 || fatalCode === 'version') msgs.push([_('Connexion fermée. '), h('a', { href: '/admin', text: _('Recharger la page') })]);
  else if (conn.state === 'retry') msgs.push([isAdmin ? _('Connexion perdue, nouvelle tentative en cours. Les infos affichées peuvent être périmées.') : _('Connexion au serveur impossible, nouvelle tentative en cours.')]);
  fill($('strips'), msgs.map(([text, extra]) => h('p', { class: 'strip strip--warn' }, text, extra)));
}
