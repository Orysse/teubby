import { connect } from './ws.js';
import { srcTag } from './src.js';
import { initAccount } from './account.js';
import { h, fill, plural, toast, toastNotice, confirmDialog, loadSession, features, nowGuard, FEATURE_DISABLED } from './ui.js';
import { _ } from './i18n.js';
import { initBoard } from './board.js';
import { lyricsFor, lineAt } from './lyrics.js';
import { slugFromPath, roomUrl, rememberRoom, renderRoomSelect, initRoomSelect, roomGuard } from './rooms.js';

// "/" has no room: it sends you to one (home.js). Everything below is the room page /r/<slug>.
const slug = slugFromPath();
if (!slug) { await (await import('./home.js')).run(); await new Promise(() => {}); }

const $ = (id) => document.getElementById(id);
const MAX_QUEUE = 500, MAX_FOLDERS = 20, MAX_FOLDER_ITEMS = 200;
const ERRORS = {
  invalid_url: _("Ce lien n'est pas pris en charge. Utilise un lien YouTube ou SoundCloud."),
  live_not_allowed: _('Les directs et premières ne sont pas acceptés.'),
  not_embeddable: _("Cette vidéo n'autorise pas la lecture intégrée."),
  unavailable: _('Vidéo introuvable ou sans durée.'),
  preview_only: _('SoundCloud ne donne que 30 s de ce morceau.'),
  resolver_unavailable: _('Analyse du lien impossible pour le moment. Réessaie.'),
  queue_full: _('Ta file est pleine ({n} morceaux).', { n: MAX_QUEUE }),
  not_found: _("Ce morceau n'existe plus."),
  forbidden: _("Tu n'as pas le droit de faire ça."),
  vote_not_allowed: _('Vote impossible pour ce morceau.'),
  busy: _('Le serveur est occupé. Réessaie dans un instant.'),
  bad_request: _('Requête invalide.'),
  internal_error: _('Erreur interne. Réessaie.'),
  last_room: _('Tu ne peux pas quitter ta dernière salle.'),
  room_not_found: _("Cette salle n'existe plus."),
  folder_limit: _('Tu as déjà {n} dossiers.', { n: MAX_FOLDERS }),
  folder_full: _('Ce dossier est plein ({n} morceaux).', { n: MAX_FOLDER_ITEMS }),
  name_taken: _('Tu as déjà un dossier avec ce nom.'),
  invalid_name: _('Le nom doit faire entre 1 et 40 caractères.'),
  source_disabled: _('Navidrome n’est pas configuré.'),
  nd_error: _('Navidrome ne répond pas. Réessaie.'),
  feature_disabled: FEATURE_DISABLED,
  playlist_unavailable: _('Playlist privée, éditoriale ou générée : import impossible.'),
  playlist_empty: _('Ce dossier est vide : ajoute des morceaux avant d’en faire ta playlist active.'),
};
// Codes whose meaning differs for playlist.import (source_disabled is Navidrome elsewhere).
const IMPORT_ERRORS = {
  invalid_url: _("Ce lien n'est pas une playlist YouTube, Deezer ou Spotify."),
  source_disabled: _("Spotify n'est pas configuré."),
  busy: _('Un import est déjà en cours.'),
};
const FATAL = [4001, 4003, 4004];

let state = null;          // last `state` of the current connection
const onAir = nowGuard();  // skip and vote clicks just after the track changed are dropped
let clockOffset = 0;       // server_time - Date.now(), measured when the state arrived
let lyricsOpen = localStorage.getItem('teubby.lyrics') === '1';
let lyr = { key: '', l: null, cur: -2 }; // lyrics of the track playing; cur: highlighted line
let pending = null;        // {id, before, playId, timer} while a queue.add runs
let reqSeq = 0;
let conn = { state: 'connecting' };
let fatalCode = null;
let leaving = false;       // room.leave sent: the next 4004 or rooms update is our own doing
let newIds = new Set();
let seenQueue = false;

const fmt = (s) => {
  s = Math.max(0, Math.floor(s));
  const m = Math.floor(s / 60), r = s % 60;
  return s >= 3600 ? `${Math.floor(m / 60)}:${String(m % 60).padStart(2, '0')}:${String(r).padStart(2, '0')}` : `${m}:${String(r).padStart(2, '0')}`;
};
const safeUrl = (u) => (typeof u === 'string' && /^https:\/\//.test(u) ? u : null);
const safeImg = (u) => (typeof u === 'string' && /^(https:\/\/|\/api\/nd\/cover\/)/.test(u) ? u : null);
const SOURCES = { yt: 'YouTube', sc: 'SoundCloud', nd: 'Navidrome' };
const isUrl = (s) => /^https?:\/\//i.test(s);

// --- front version: a discreet strip when a new one is deployed (no auto-reload on the client) ---
const fetchVersion = () => fetch('/version.txt', { cache: 'no-store' }).then((r) => (r.ok ? r.text() : null)).then((t) => t?.trim() || null).catch(() => null);
let baseline = fetchVersion(), newVersion = false;
async function checkVersion() {
  const v = await fetchVersion(); // errors are ignored: null
  if (!v || newVersion) return;
  const b = await baseline;
  if (!b) baseline = Promise.resolve(v); // the load-time read failed: adopt the first good one
  else if (v !== b) { newVersion = true; renderStrips(); }
}
setInterval(checkVersion, 5 * 60 * 1000);
document.addEventListener('visibilitychange', () => { if (!document.hidden) checkVersion(); });

// --- session: the back says which cookie we carry; the CSRF token serves the logout form and the password change ---
const session = await loadSession();
const feat = features(session);
if (session) document.querySelector('.foot__logout input[name="csrf"]').value = session.csrf;

// --- websocket ---
const guard = roomGuard(slug, () => ws.stop());
initRoomSelect(slug);
const refreshBoard = initBoard(slug, feat.achievements);
const ws = connect({
  path: `/ws/client?room=${encodeURIComponent(slug)}`,
  fatal: FATAL,
  onStatus: (s) => {
    if (s.state === 'retry' && !state) guard.check(); // unknown room or not a member: the upgrade got a 404
    // Back after a drop: a running import is announced again by the server, or it ended while we were away.
    if (s.state === 'open' && conn.state === 'retry') { jobs.clear(); renderImports(); }
    if (s.state === 'open') checkVersion();
    conn = s; renderStrips(); renderStale();
  },
  onFatal: (code) => {
    if (code === 4004) { guard.gone(leaving ? _('Tu as quitté cette salle.') : _('Tu as été retiré de cette salle.'), ''); return; }
    fatalCode = code; renderStrips(); renderStale();
  },
  onMessage: (m) => {
    if (m.type === 'state') onState(m);
    else if (m.type === 'notice') toastNotice(m);
    else if (m.type === 'rooms') onRooms(m.rooms);
    else if (m.type === 'folders') onFolders(m);
    else if (m.type === 'search_results') onResults(m);
    else if (m.type === 'import_progress') onImportProgress(m);
    else if (m.type === 'import_done') onImportDone(m);
    else if (m.type === 'spotify') onSpotify(m);
    else if (m.type === 'spotify_playlists') onSpotifyPlaylists(m);
    else if (m.type === 'error') onError(m);
  },
});

function send(msg) {
  if (!ws.send(msg)) { toast(_('Connexion perdue, action non envoyée.'), 'warn'); return false; }
  return true;
}

initAccount({ toast, csrf: session?.csrf, local: session?.local === true && feat.local_accounts });

function onRooms(list) {
  if (!Array.isArray(list)) return;
  guard.setRooms(list);
  renderRoomSelect(list, slug);
  if (leaving && !list.some((r) => r.slug === slug)) guard.gone(_('Tu as quitté cette salle.'), '', list);
}

function onError(m) {
  if (m.code === 'incompatible_version') { fatalCode = 'version'; renderStrips(); return; }
  const text = ERRORS[m.code] || m.message || _('Erreur.');
  if (afterCreate?.id === m.request_id) afterCreate = null;
  saves.delete(m.request_id);
  if (sp.req && sp.req === m.request_id) { spotifyFailed(m.code, text, m.message); return; }
  // spotify.disconnect carries no request_id: a request-less source_disabled can only be Spotify.
  if (m.code === 'source_disabled' && !m.request_id) { sp.enabled = false; renderSpotify(); return; }
  if (imp?.id === m.request_id) { importFailed(IMPORT_ERRORS[m.code] || ERRORS[m.code] || m.message || 'Erreur.'); return; }
  const fp = [...fpending].find(([, p]) => p.id === m.request_id);
  if (fp) { ferrors.set(fp[0], text); endFolderAdd(fp[0], false); return; }
  if (search.dead.has(m.request_id)) return; // answer to a search we gave up on
  const sr = Object.entries(search.tabs).find(([, t]) => t.req === m.request_id);
  if (sr) { searchFailed(sr[0], m.code, text); return; }
  const ar = [...adding].find(([, p]) => p.id === m.request_id);
  if (ar) { endAdd(ar[0], false); toast(text, 'error'); return; }
  if (pending && m.request_id === pending.id) { endPending(false); showAddError(text); }
  else toast(text, 'error');
}

function onState(s) {
  if (!('my_queue' in s)) s.my_queue = state?.my_queue ?? []; // left out when unchanged: keep the same array
  state = s;
  onAir.seen(s.now);
  clockOffset = s.server_time - Date.now();
  // Mark items added since the previous state as new (not on the first state).
  const ids = new Set(s.my_queue.map((q) => q.item_id));
  if (seenQueue) for (const id of ids) if (!prevIds.has(id)) newIds.add(id);
  newIds = new Set([...newIds].filter((id) => ids.has(id)));
  prevIds = ids; seenQueue = true;
  if (pending && (s.my_queue.length !== pending.before || (s.now?.play_id ?? '') !== pending.playId)) endPending(true);
  // Same heuristic for results added by key. shortcut: two adds in flight at once both end on the first state change.
  for (const [key, p] of [...adding]) if (s.my_queue.length !== p.before || (s.now?.play_id ?? '') !== p.playId) endAdd(key, true);
  refreshBoard(s.now?.play_id ?? '');
  render();
}
let prevIds = new Set();
let shownPlaylist = 0; // active playlist the folders were last drawn with

// --- add area: one field, search on submit, or a pasted link ---
const searchEmpty = () => Object.fromEntries(Object.keys(SOURCES).map((k) => [k, {}]));
// tabs[src] = {req, timer, results: [{key, track}], error}; the caches are valid for `q` only.
const search = { q: '', active: 'yt', ndOff: !feat.navidrome, tabs: searchEmpty(), dead: new Set() };
const adding = new Map();   // track key -> {id, before, playId, timer}: queue.add by key in flight

function showAddError(text) {
  const e = $('add-error');
  e.textContent = text || '';
  e.hidden = !text;
  $('add-q').setAttribute('aria-invalid', text ? 'true' : 'false');
}
function syncAddBtn() {
  if (pending) return;
  $('add-btn').textContent = isUrl($('add-q').value.trim()) ? _('Ajouter le lien') : _('Chercher');
}
function endPending(ok) {
  clearTimeout(pending.timer);
  pending = null;
  $('add-btn').disabled = false;
  $('add-q').readOnly = false;
  if (ok) { $('add-q').value = ''; showAddError(''); }
  syncAddBtn();
}
function addLink(url) {
  showAddError('');
  const id = 'r' + ++reqSeq;
  if (!send({ type: 'queue.add', request_id: id, url })) return;
  pending = {
    id, before: state?.my_queue.length ?? 0, playId: state?.now?.play_id ?? '',
    // yt-dlp can take up to 20 s; after that, stop waiting.
    timer: setTimeout(() => { if (pending) { endPending(false); showAddError(_('Pas de réponse du serveur. Vérifie ta file et réessaie.')); } }, 25000),
  };
  $('add-btn').disabled = true; $('add-btn').textContent = _('Analyse du lien…'); $('add-q').readOnly = true;
}
$('add-form').addEventListener('submit', (ev) => {
  ev.preventDefault();
  if (pending) return;
  const q = $('add-q').value.trim();
  if (!q) { showAddError(_('Écris un titre ou colle un lien pour continuer.')); $('add-q').focus(); return; }
  if (isUrl(q)) { const pl = playlistOf(q); if (pl) showChoice(pl, q); else addLink(q); return; }
  if (q.length > 100) { showAddError(_('Une recherche fait 100 caractères au maximum.')); $('add-q').focus(); return; }
  showAddError('');
  runSearch(search.active, q, true);
});
$('add-q').addEventListener('input', () => { hideChoice(); if (!pending) { showAddError(''); syncAddBtn(); } });

// Search runs only on submit or tab switch (yt-dlp is expensive), never per keystroke.
function runSearch(src, q, force) {
  if (q !== search.q) { // new query: drop every cache and ignore late answers
    for (const t of Object.values(search.tabs)) { clearTimeout(t.timer); if (t.req) search.dead.add(t.req); }
    search.tabs = searchEmpty(); search.q = q;
  }
  const t = search.tabs[src];
  if (t.req || (!force && (t.results || t.error))) { renderSearch(); return; }
  const id = rid();
  if (!send({ type: 'search', request_id: id, source: src, query: q })) { renderSearch(); return; }
  t.error = null; t.results = null; t.req = id;
  t.timer = setTimeout(() => {
    if (t.req !== id) return;
    t.req = null; t.error = _('Pas de réponse du serveur. Réessaie.'); search.dead.add(id); renderSearch();
  }, 25000);
  renderSearch();
}
function onResults(m) {
  if (search.dead.has(m.request_id)) return;
  const t = search.tabs[m.source];
  if (!t || t.req !== m.request_id) return;
  clearTimeout(t.timer); t.req = null;
  t.results = (Array.isArray(m.results) ? m.results : []).filter((r) => r && typeof r.key === 'string' && r.track);
  t.albums = (Array.isArray(m.albums) ? m.albums : []).filter((a) => a && typeof a.id === 'string' && typeof a.url === 'string');
  renderSearch();
}
function searchFailed(src, code, text) {
  const t = search.tabs[src];
  clearTimeout(t.timer); t.req = null;
  if (code === 'source_disabled' || code === 'feature_disabled') { // Navidrome not configured: hide its tab for the session
    search.ndOff = true; search.tabs[src] = {};
    if (search.active === src) { search.active = 'yt'; toast(text, 'warn'); if (search.q) runSearch('yt', search.q, false); }
  } else t.error = text;
  renderSearch();
}
function selectTab(src) {
  search.active = src;
  const q = $('add-q').value.trim();
  if (q && !isUrl(q) && q.length <= 100) runSearch(src, q, false); // same query: cached result or a fresh search on this source
  renderSearch();
}
const tabEls = [...document.querySelectorAll('#search-tabs [role="tab"]')];
for (const b of tabEls) b.addEventListener('click', () => selectTab(b.dataset.source));
// Manual activation: arrows only move focus, Enter/Space picks the source (each pick can cost a 20 s search).
$('search-tabs').addEventListener('keydown', (ev) => {
  const tabs = tabEls.filter((b) => !b.hidden), i = tabs.indexOf(document.activeElement), n = tabs.length;
  const to = { ArrowRight: (i + 1) % n, ArrowLeft: (i - 1 + n) % n, Home: 0, End: n - 1 }[ev.key];
  if (to == null || i < 0) return;
  ev.preventDefault(); tabs[to].focus();
});

function addByKey(key) {
  if (adding.has(key)) return;
  const id = rid();
  if (!send({ type: 'queue.add', request_id: id, track: key })) return;
  adding.set(key, {
    id, before: state?.my_queue.length ?? 0, playId: state?.now?.play_id ?? '',
    timer: setTimeout(() => { if (adding.has(key)) { endAdd(key, false); toast(_('Pas de réponse du serveur. Vérifie ta file et réessaie.'), 'warn'); } }, 25000),
  });
  renderSearch();
}
function endAdd(key, ok) {
  clearTimeout(adding.get(key)?.timer);
  adding.delete(key);
  if (ok) toast(_('Ajouté à ta file.'));
  renderSearch();
}

function resultRow(r) {
  const t = r.track, busy = adding.has(r.key), key = r.key;
  const row = h('li', {},
    thumbOf(t),
    h('div', { class: 'queue__text' },
      h('p', { class: 'queue__title' }, titleOf(t)),
      h('p', { class: 'queue__by' }, srcTag(t.source), t.uploader)),
    h('span', { class: 'queue__dur', text: t.duration_s > 0 ? fmt(t.duration_s) : '' }),
    h('div', { class: 'queue__acts' },
      // aria-disabled, not disabled: the button keeps keyboard focus while the row is busy.
      h('button', {
        type: 'button', class: 'btn btn--small btn--ghost', 'data-focus': 'add-' + key, 'aria-disabled': busy ? 'true' : null,
        'aria-label': _('Ajouter {title} à ma file', { title: t.title }), text: busy ? _('Ajout…') : _('Ajouter'), onclick: () => addByKey(key),
      }),
      saveButton(t, 'save-r-' + key, key)));
  dragSource(row, { kind: 'result', ref: key });
  return row;
}

// A Navidrome album: imported as a new folder, like a playlist.
function albumRow(a) {
  const meta = [a.artist, a.year || null, plural(a.song_count, 'morceau', 'morceaux')].filter(Boolean).join(' · ');
  return h('li', {},
    thumbOf({ thumbnail_url: a.thumbnail_url, source: 'nd' }),
    h('div', { class: 'queue__text' },
      h('p', { class: 'queue__title' }, a.name),
      h('p', { class: 'queue__by' }, h('span', { class: 'tag', text: _('Album') }), meta)),
    h('span', { class: 'queue__dur', text: a.duration_s > 0 ? fmt(a.duration_s) : '' }),
    h('div', { class: 'queue__acts' },
      h('button', {
        type: 'button', class: 'btn btn--small btn--ghost', 'data-focus': 'album-' + a.id,
        'aria-label': _('Importer l’album {title} comme dossier', { title: a.name }), text: _('Importer l’album'),
        onclick: () => { if (imp || jobs.size) toast(IMPORT_ERRORS.busy, 'warn'); else startImport(a.url, 'album'); },
      })));
}

function renderSearch() {
  const a = search.active, t = search.tabs[a], label = SOURCES[a];
  for (const b of tabEls) {
    const s = b.dataset.source, on = s === a;
    b.setAttribute('aria-selected', String(on));
    b.tabIndex = on ? 0 : -1;
    b.classList.toggle('is-busy', !!search.tabs[s].req);
    if (s === 'nd') b.hidden = search.ndOff;
  }
  $('search-panel').setAttribute('aria-labelledby', 'tab-' + a);
  $('search-panel').setAttribute('aria-busy', String(!!t.req));
  const st = $('search-status');
  st.classList.toggle('is-error', !!t.error);
  let text = '';
  if (t.req) text = _('Recherche sur {source}…', { source: label }) + (a === 'nd' ? '' : _(' Cela peut prendre quelques secondes.'));
  else if (t.error) text = t.error;
  else if (t.results) text = t.results.length ? _('{count} sur {source} pour « {q} »', { count: plural(t.results.length, 'résultat', 'résultats'), source: label, q: search.q }) : _('Aucun résultat sur {source} pour « {q} ».', { source: label, q: search.q });
  else text = search.q ? _('Valide pour chercher « {q} » sur {source}.', { q: search.q, source: label }) : _('Tape un titre ou un artiste puis valide avec Entrée. Colle un lien pour l’ajouter directement.');
  if (st.textContent !== text) st.textContent = text;
  fill($('results'), [...(t.albums || []).map(albumRow), ...(t.results || []).map(resultRow)]);
}

// --- actions ---
$('btn-skip').addEventListener('click', () => state?.now && onAir.settled() && send({ type: 'skip', play_id: state.now.play_id }));
$('btn-vote').addEventListener('click', () => {
  if (!state?.now || !state.me.in_rotation || !onAir.settled()) return;
  send({ type: state.vote.i_voted ? 'vote.unskip' : 'vote.skip', play_id: state.now.play_id });
});
$('btn-leave').addEventListener('click', async () => {
  if (await confirmDialog(_('Quitter la rotation ?'), _('Ta file sera vidée et ta playlist active arrêtée. Tu restes membre de la salle et tu pourras revenir en ajoutant un nouveau lien.'), _('Je pars'))) send({ type: 'leave' });
});
$('btn-room-leave').addEventListener('click', async () => {
  const ok = await confirmDialog(_('Quitter cette salle ?'),
    _('« Je pars » te retire seulement de la rotation : tu restes membre de la salle. Quitter la salle supprime ton appartenance : tu ne la verras plus dans tes salles et il te faudra un nouveau lien d’invitation pour y revenir.'),
    _('Quitter la salle'));
  if (ok) { leaving = true; if (!send({ type: 'room.leave' })) leaving = false; }
});

// --- render ---
function render() {
  const s = state;
  rememberRoom(slug);
  $('room-name').textContent = s.room.name || slug;
  document.title = `Teubby - ${s.room.name || slug}`;
  $('manage-link').hidden = !s.me.can_manage;
  $('manage-link').href = `${roomUrl(slug)}/manage`;
  // Declarative mode: membership comes from the OIDC groups. The front cannot tell declared rooms from others, so hide it everywhere.
  $('btn-room-leave').hidden = feat.rooms_mode === 'declarative';
  $('me-name').textContent = s.me.name;
  $('me-admin').hidden = !s.me.is_admin;
  $('admin-link').hidden = !s.me.is_admin;
  renderOnAir();
  renderLyrics();
  renderStrips();
  renderRotation();
  renderQueue();
  if (state.me.active_playlist !== shownPlaylist) { shownPlaylist = state.me.active_playlist; renderFolders(); }
  $('btn-leave').hidden = !s.me.in_rotation;
  renderStale();
  mirrorUpdate();
  tick();
}

function renderStale() { document.body.classList.toggle('is-stale', !!state && conn.state !== 'open'); }

function renderOnAir() {
  const n = state.now, isMine = n && n.owner.sub === state.me.sub;
  $('onair-actions').hidden = !n;
  $('progress-wrap').hidden = !n;
  $('onair-meta').hidden = !n;
  const title = $('onair-title');
  if (!n) {
    title.textContent = _('Rien en lecture');
    $('onair-meta').hidden = false;
    $('onair-uploader').textContent = state.rotation.length ? _('La suite arrive.') : _('Ajoute un lien pour lancer la file.');
    $('onair-owner').parentElement.hidden = true;
    return;
  }
  $('onair-owner').parentElement.hidden = false;
  const url = safeUrl(n.track.url);
  title.replaceChildren(url ? h('a', { href: url, target: '_blank', rel: 'noopener noreferrer', text: n.track.title }) : n.track.title);
  $('onair-uploader').replaceChildren(srcTag(n.track.source), n.track.uploader);
  $('onair-owner').textContent = isMine ? _('toi') : n.owner.name;
  $('t-total').textContent = fmt(n.track.duration_s);
  const canSkip = isMine || state.me.is_admin || state.me.can_manage;
  $('btn-skip').hidden = !canSkip;
  // Everyone but the owner can vote, admins included (they can also force-skip).
  $('vote').hidden = isMine;
  if (!isMine) {
    const v = state.vote;
    const b = $('btn-vote');
    // Only rotation members vote. aria-disabled (not disabled) keeps the button focusable so the hint is read.
    const canVote = state.me.in_rotation;
    b.textContent = v.i_voted ? _('Retirer mon vote') : _('Voter pour passer');
    b.setAttribute('aria-pressed', String(v.i_voted));
    b.setAttribute('aria-disabled', String(!canVote));
    $('vote-hint').hidden = canVote;
    $('vote-count').textContent = `${v.count} / ${v.threshold}`;
    $('vote-voters').textContent = v.voters.length ? _('Ont voté : {names}', { names: v.voters.join(', ') }) : _('Personne n’a voté.');
  }
}

function renderStrips() {
  const msgs = [];
  if (fatalCode === 4003) msgs.push(['warn', _('Ta session a expiré.'), h('a', { href: '/login', text: _('Se reconnecter') })]);
  else if (fatalCode === "version" || fatalCode === 4001) {
    msgs.push(['warn', _('Connexion fermée. '),
      h('a', { href: location.pathname, text: _('Recharger la page') })]);
  } else if (conn.state === 'retry' || conn.state === 'connecting') {
    msgs.push(['warn', state ? _('Connexion perdue, nouvelle tentative en cours. Les infos affichées peuvent être périmées.') : _('Connexion au serveur…')]);
  }
  if (state) {
    const g = state.me.grace_remaining_s;
    if (g != null) msgs.push(['warn', _('Reconnexion en cours : tu quittes la rotation dans {s} s si tu ne reviens pas.', { s: g })]);
    if (!state.room.player_online) msgs.push(['warn', _('Le lecteur de la salle est hors ligne : rien ne sera diffusé.')]);
    else if (state.room.player_stalled) msgs.push(['warn', _('Le lecteur ne répond plus depuis un moment.')]);
    if (state.room.paused) msgs.push(['info', _('Lecture en pause par un gestionnaire.')]);
  }
  if (newVersion) msgs.push(['info', _('Nouvelle version disponible — '), h('button', { type: 'button', class: 'btn btn--small btn--quiet', 'data-focus': 'reload', text: _('Recharger'), onclick: () => location.reload() })]);
  fill($('strips'), msgs.map(([lvl, text, extra]) => h('p', { class: `strip strip--${lvl}` }, text, extra)));
}

// --- shared bits: thumbnails, titles, "Ranger" buttons ---
const trackRef = (t) => `${t.source}:${t.source_id}`;
function thumbOf(t, small) {
  const url = safeImg(t.thumbnail_url), cls = small ? 'thumb thumb--sm' : 'thumb', px = small ? 40 : 48;
  return url ? h('img', { class: cls, src: url, alt: '', loading: 'lazy', width: px, height: px, referrerpolicy: 'no-referrer' })
    : h('span', { class: `${cls} thumb--empty`, 'aria-hidden': 'true', text: String(t.source).toUpperCase() });
}
function titleOf(t) {
  const link = safeUrl(t.url);
  return link ? h('a', { href: link, target: '_blank', rel: 'noopener noreferrer', text: t.title }) : t.title;
}
function saveButton(t, key, ref = trackRef(t)) {
  const b = h('button', {
    type: 'button', class: 'btn btn--small btn--quiet', 'data-focus': key, 'aria-haspopup': 'menu',
    'aria-label': _('Ranger {title} dans un dossier', { title: t.title }), text: _('Ranger'),
  });
  b.addEventListener('click', () => openSaveMenu(b, ref));
  return b;
}

// --- À venir: rotation with each person's next track and an ETA ---
let etaEls = [];   // [{el, i, mine}] updated every tick without touching the rest of the DOM
function fmtEta(s) {
  const m = Math.round(s / 60);
  if (m < 1) return _('dans moins d’une minute');
  if (m < 60) return _('dans ~{m} min', { m });
  return _('dans ~{h} h {m}', { h: Math.floor(m / 60), m: String(m % 60).padStart(2, '0') });
}
function updateEtas() {
  if (!state) return;
  const n = state.now;
  let acc = n ? Math.max(0, n.track.duration_s - expectedPos()) : 0;
  const etas = state.rotation.map((r) => { const v = acc; acc += r.next?.duration_s || 0; return v; });
  for (const { el, i, mine } of etaEls) {
    const t = mine ? _('Tu passes {eta}', { eta: fmtEta(etas[i]) }) : fmtEta(etas[i]);
    if (el.textContent !== t) el.textContent = t;
  }
}

function renderRotation() {
  const { rotation, me } = state, manage = me.can_manage || me.is_admin;
  $('rotation-meta').textContent = rotation.length ? plural(rotation.length, 'personne', 'personnes') : '';
  const hint = $('rotation-hint');
  hint.hidden = rotation.length > 0 && me.in_rotation;
  hint.textContent = !rotation.length ? _('Personne dans la rotation.') : _('Ajoute un morceau pour entrer dans la rotation.');
  etaEls = [];
  fill($('rotation'), rotation.map((r, i) => {
    const mine = r.sub === me.sub, nx = r.next;
    const li = h('li', { class: mine ? 'is-me' : null, 'aria-current': mine ? 'true' : null },
      h('span', { class: 'rotation__rank', text: String(i + 1) }),
      h('span', { class: 'rotation__name', text: mine ? _('{name} (moi)', { name: r.name }) : r.name }),
      h('span', { class: 'rotation__len' }, plural(r.queue_len, 'morceau', 'morceaux'),
        r.playlist ? h('span', { class: 'tag tag--quiet', title: _('Sa playlist active joue quand sa file est vide'), text: _('+ playlist') }) : null,
        manage && i > 0 ? upButton(_('Faire passer {name} avant {prev}', { name: r.name, prev: rotation[i - 1].name }), 'up-r-' + r.sub, () => moveMember(r.sub, i - 1)) : null));
    if (manage) { // drag a person onto another to take their place in the order of turns
      dragSource(li, { kind: 'member', sub: r.sub });
      dropZone(li, (d) => d.kind === 'member' && d.sub !== r.sub, (d) => moveMember(d.sub, i));
    }
    if (nx) {
      const eta = h('span', { class: 'rotation__eta' });
      etaEls.push({ el: eta, i, mine });
      const blk = h('div', { class: 'rotation__next' },
        thumbOf(nx, true),
        h('div', { class: 'queue__text' },
          h('p', { class: 'queue__title' }, titleOf(nx)),
          h('p', { class: 'queue__by' }, srcTag(nx.source), fmt(nx.duration_s))),
        saveButton(nx, 'save-next-' + r.sub));
      dragSource(blk, { kind: 'track', ref: trackRef(nx) });
      li.append(eta, blk);
    } else li.append(h('span', { class: 'rotation__eta rotation__eta--none', text: _('Rien en attente.') }));
    return li;
  }));
  updateEtas();
}

const svgIcon = (d) => { const s = document.createElementNS('http://www.w3.org/2000/svg', 'svg'); s.setAttribute('viewBox', '0 0 14 14'); s.setAttribute('aria-hidden', 'true');
  const p = document.createElementNS('http://www.w3.org/2000/svg', 'path'); p.setAttribute('d', d); s.append(p); return s; };
const XICON = () => svgIcon('M2 2l10 10M12 2L2 12');
const CHEVRON = () => svgIcon('M5 2l5 5-5 5');
const UPICON = () => svgIcon('M2 9l5-5 5 5');
const TOPICON = () => svgIcon('M2 2h10M2 11l5-5 5 5');
const BOTTOMICON = () => svgIcon('M2 12h10M2 3l5 5 5-5');
const iconButton = (cls, label, title, key, onclick, icon) =>
  h('button', { type: 'button', class: 'btn btn--small queue__rm ' + cls, 'data-focus': key, 'aria-label': label, title, onclick }, icon);
const upButton = (label, key, onclick) => iconButton('queue__up', label, _('Monter'), key, onclick, UPICON());
const moveItem = (id, index) => send({ type: 'queue.move', request_id: rid(), item_id: id, index });
const moveMember = (sub, index) => send({ type: 'rotation.move', request_id: rid(), sub, index });

// --- Ma file. Rows are cached by item: a state that leaves my queue alone
// costs nothing, a move only reorders nodes, even with hundreds of tracks. ---
let queueRows = new Map(), shownQueue = null;
function queueRow(it) {
  const t = it.track, id = it.item_id;
  const li = h('li', { draggable: 'true', 'data-qid': id },
    thumbOf(t),
    h('div', { class: 'queue__text' },
      h('p', { class: 'queue__title' }, titleOf(t)),
      h('p', { class: 'queue__by' }, srcTag(t.source), newIds.has(id) ? h('span', { class: 'tag', text: _('nouveau') }) : null, t.uploader)),
    h('span', { class: 'queue__dur', text: fmt(t.duration_s) }),
    h('div', { class: 'queue__acts' },
      iconButton('queue__up queue__top', _('Mettre {title} en haut de ma file', { title: t.title }), _('En haut'), 'top-q-' + id, () => moveItem(id, 0), TOPICON()),
      iconButton('queue__up queue__bottom', _('Mettre {title} en bas de ma file', { title: t.title }), _('En bas'), 'bot-q-' + id, () => moveItem(id, MAX_QUEUE), BOTTOMICON()),
      saveButton(t, 'save-q-' + id),
      iconButton('', _('Retirer {title}', { title: t.title }), _('Retirer'), 'rm-' + id,
        () => send({ type: 'queue.remove', request_id: rid(), item_id: id }), XICON())));
  li.trackRef = trackRef(t);
  return li;
}
function renderQueue() {
  const q = state.my_queue, pl = activeFolder();
  $('queue-meta').textContent = `${q.length} / ${MAX_QUEUE}`;
  $('queue-empty').hidden = q.length > 0;
  $('queue-empty').textContent = pl
    ? _('Rien en attente : ta playlist active « {name} » joue à ton tour.', { name: pl.name })
    : _('Rien en attente. Cherche un morceau ou colle un lien ci-dessus pour entrer dans la rotation.');
  $('queue-shuffle').hidden = q.length < 2;
  $('queue-clear').hidden = q.length === 0;
  $('playlist-bar').hidden = !pl;
  if (pl) $('playlist-name').textContent = pl.name;
  if (q === shownQueue) return;
  shownQueue = q;
  const rows = new Map();
  fill($('queue'), q.map((it, i) => {
    const key = it.item_id + (newIds.has(it.item_id) ? 'n' : ''); // the "nouveau" tag is part of the row
    const li = queueRows.get(key) ?? queueRow(it);
    rows.set(key, li);
    li.dataset.i = i;
    li.classList.toggle('is-first', i === 0);
    li.classList.toggle('is-last', i === q.length - 1);
    return li;
  }));
  queueRows = rows;
}
$('queue-shuffle').addEventListener('click', () => send({ type: 'queue.shuffle', request_id: rid() }));
$('queue-clear').addEventListener('click', async () => {
  const n = state?.my_queue.length;
  if (n && await confirmDialog(_('Vider ta file ?'), _('{count} seront retirés de ta file.', { count: plural(n, 'morceau', 'morceaux') }), _('Vider'))) {
    send({ type: 'queue.clear', request_id: rid() });
  }
});

// --- active playlist: one of my folders plays at my turn when my queue is empty, and loops ---
const activeFolder = () => (state?.me.active_playlist && folders?.find((f) => f.id === state.me.active_playlist)) || null;
const setPlaylist = (fid) => send(fid ? { type: 'playlist.activate', request_id: rid(), folder_id: fid } : { type: 'playlist.deactivate', request_id: rid() });
$('playlist-stop').addEventListener('click', () => setPlaylist(0));

// --- drag and drop (desktop). Every drag has a button alternative. ---
let drag = null; // payload of the drag in progress: {kind:'track',ref,qid?} | {kind:'item',fid,entry} | {kind:'folder',fid} | {kind:'result',ref} | {kind:'member',sub}
function startDrag(ev, el, payload) {
  ev.stopPropagation();
  drag = payload;
  if (!drag) { ev.preventDefault(); return; }
  ev.dataTransfer.effectAllowed = 'copyMove';
  ev.dataTransfer.setData('application/x-teubby', JSON.stringify(drag)); // Firefox needs data to start a drag
  el.classList.add('is-dragging');
}
function endDrag(el) {
  drag = null; el.classList.remove('is-dragging');
  for (const z of document.querySelectorAll('.is-drop, .is-drop-before, .is-drop-after')) z.classList.remove('is-drop', 'is-drop-before', 'is-drop-after');
}
function dragSource(el, payload) {
  el.draggable = true;
  el.addEventListener('dragstart', (ev) => startDrag(ev, el, typeof payload === 'function' ? payload() : payload));
  el.addEventListener('dragend', () => endDrag(el));
}
function dropZone(el, accept, onDrop) {
  el.addEventListener('dragover', (ev) => {
    if (!drag || !accept(drag)) return;
    ev.preventDefault(); ev.dataTransfer.dropEffect = 'copy'; el.classList.add('is-drop');
  });
  el.addEventListener('dragleave', (ev) => { if (!el.contains(ev.relatedTarget)) el.classList.remove('is-drop'); });
  el.addEventListener('drop', (ev) => {
    if (!drag || !accept(drag)) return;
    ev.preventDefault(); el.classList.remove('is-drop');
    const d = drag; drag = null; onDrop(d);
  });
}

// Reordering my queue: one set of listeners on the list, whatever its length.
// A line above or below the hovered row shows where the track lands.
{
  const list = $('queue');
  let mark = null; // {li, after}
  const unmark = () => { mark?.li.classList.remove('is-drop-before', 'is-drop-after'); mark = null; };
  const rowOf = (ev) => ev.target.closest?.('#queue > li');
  list.addEventListener('dragstart', (ev) => {
    const li = rowOf(ev);
    if (li) startDrag(ev, li, { kind: 'track', ref: li.trackRef, qid: Number(li.dataset.qid) }); // kind track: can also be saved in a folder
  });
  list.addEventListener('dragend', (ev) => { const li = rowOf(ev); if (li) endDrag(li); unmark(); });
  list.addEventListener('dragover', (ev) => {
    const li = rowOf(ev);
    if (!drag?.qid || !li) return;
    ev.preventDefault(); ev.dataTransfer.dropEffect = 'move';
    const r = li.getBoundingClientRect(), after = ev.clientY > r.top + r.height / 2;
    if (mark?.li === li && mark.after === after) return;
    unmark();
    mark = { li, after };
    li.classList.add(after ? 'is-drop-after' : 'is-drop-before');
  });
  list.addEventListener('dragleave', (ev) => { if (!list.contains(ev.relatedTarget)) unmark(); });
  list.addEventListener('drop', (ev) => {
    if (!drag?.qid || !mark) return;
    ev.preventDefault();
    const from = state.my_queue.findIndex((it) => it.item_id === drag.qid);
    let to = Number(mark.li.dataset.i) + (mark.after ? 1 : 0);
    if (from < to) to--; // the index once the track has left its place
    const qid = drag.qid;
    unmark(); drag = null;
    if (from >= 0 && to !== from) moveItem(qid, to);
  });
}
dropZone(document.querySelector('.panel--queue'), (d) => ['item', 'folder', 'result'].includes(d.kind),
  (d) => (d.kind === 'result' ? addByKey(d.ref) : toQueue(d.fid, d.kind === 'item' ? d.entry : undefined)));
dragSource($('onair-text'), () => state?.now && { kind: 'track', ref: trackRef(state.now.track) });

// --- save menu ("Ranger dans…") ---
const menu = $('save-menu');
let menuKey = null, menuClosedAt = 0, menuAnchorKey = null;
function openSaveMenu(anchor, ref) {
  const key = anchor.dataset.focus;
  if (key === menuAnchorKey && performance.now() - menuClosedAt < 250) return; // click on the anchor that just light-dismissed the menu
  menuKey = key;
  const item = (text, run, extra) => h('button', { type: 'button', role: 'menuitem', class: 'menu__item', onclick: () => { menu.hidePopover(); run(); } }, text, extra);
  menu.replaceChildren(
    h('div', { class: 'menu__title', role: 'presentation', text: _('Ranger dans…') }),
    ...(folders || []).map((f) => item(f.name, () => saveTrack(f, ref), h('span', { class: 'menu__count', text: String(f.items.length) }))),
    h('div', { class: 'menu__sep', role: 'separator' }),
    item(_('Nouveau dossier…'), async () => {
      const name = await nameDialog(_('Nouveau dossier'), _('Créer'), '');
      if (name) createFolder(name, (f) => saveTrack(f, ref));
    }));
  menu.showPopover();
  const r = anchor.getBoundingClientRect(), w = menu.offsetWidth, hh = menu.offsetHeight;
  const below = r.bottom + 4 + hh <= innerHeight || r.top - 4 - hh < 0;
  menu.style.left = Math.max(8, Math.min(r.right - w, innerWidth - w - 8)) + 'px';
  menu.style.top = Math.max(8, below ? r.bottom + 4 : r.top - 4 - hh) + 'px';
  menu.querySelector('.menu__item').focus();
}
menu.addEventListener('toggle', (ev) => {
  if (ev.newState !== 'closed') return;
  menuClosedAt = performance.now(); menuAnchorKey = menuKey;
  // The anchor may have been re-rendered while the menu was open.
  if (menuKey && (document.activeElement === document.body || !document.activeElement)) document.querySelector(`[data-focus="${CSS.escape(menuKey)}"]`)?.focus();
});
menu.addEventListener('keydown', (ev) => {
  const items = [...menu.querySelectorAll('.menu__item')], i = items.indexOf(document.activeElement);
  const to = { ArrowDown: (i + 1) % items.length, ArrowUp: (i - 1 + items.length) % items.length, Home: 0, End: items.length - 1 }[ev.key];
  if (to == null) return;
  ev.preventDefault(); items[to].focus();
});
menu.addEventListener('focusout', (ev) => { if (menu.matches(':popover-open') && ev.relatedTarget && !menu.contains(ev.relatedTarget)) menu.hidePopover(); });
$('btn-save-now').addEventListener('click', (ev) => { if (state?.now) openSaveMenu(ev.currentTarget, trackRef(state.now.track)); });
$('btn-save-now').dataset.focus = 'save-now';

// --- name dialog (create / rename) ---
function nameDialog(title, ok, initial) {
  const d = $('name-dialog'), input = $('name-input');
  d.returnValue = '';
  $('name-title').textContent = title; $('name-ok').textContent = ok;
  input.value = initial; $('name-error').hidden = true; input.removeAttribute('aria-invalid');
  return new Promise((resolve) => {
    d.addEventListener('close', () => resolve(d.returnValue === 'ok' ? input.value.trim() : null), { once: true });
    d.showModal(); input.select();
  });
}
$('name-form').addEventListener('submit', (ev) => {
  if (ev.submitter?.value !== 'ok' || $('name-input').value.trim()) return;
  ev.preventDefault();
  $('name-error').textContent = ERRORS.invalid_name; $('name-error').hidden = false;
  $('name-input').setAttribute('aria-invalid', 'true'); $('name-input').focus();
});
$('name-input').addEventListener('keydown', (ev) => { // Enter must confirm, not hit the first (cancel) button
  if (ev.key === 'Enter') { ev.preventDefault(); $('name-form').requestSubmit($('name-ok')); }
});

// --- folders ---
let folders = null;                 // last `folders` message, null until received
let afterCreate = null;             // {id, name, then}: folder.create sent, waiting for its id to show up
const saves = new Map();            // request_id -> {fid, before}: single saves awaiting confirmation
const fpending = new Map();         // folder id -> {id, before, timer}: folder.add by URL in flight
const ferrors = new Map();          // folder id -> inline error text
const drafts = new Map();           // folder id -> text typed in its paste field (survives re-render)
const OPEN_KEY = 'teubby.folders.open';
let openSet = new Set((() => { try { return JSON.parse(localStorage.getItem(OPEN_KEY)) || []; } catch { return []; } })());
const saveOpen = () => { try { localStorage.setItem(OPEN_KEY, JSON.stringify([...openSet])); } catch { /* private mode */ } };
const rid = () => 'r' + ++reqSeq;

function onFolders(m) {
  folders = m.folders || [];
  openSet = new Set([...openSet].filter((id) => folders.some((f) => f.id === id)));
  saveOpen();
  for (const [, s] of saves) {
    const f = folders.find((x) => x.id === s.fid);
    if (f && f.items.length > s.before) toast(_('Rangé dans « {name} ».', { name: f.name }));
  }
  saves.clear();
  if (state) renderQueue(); // the active playlist's name comes from the folders
  for (const [fid, p] of [...fpending]) {
    const f = folders.find((x) => x.id === fid);
    if (!f || f.items.length !== p.before) endFolderAdd(fid, true, true);
  }
  if (afterCreate) {
    const f = folders.find((x) => x.name === afterCreate.name);
    if (f) { const { then } = afterCreate; afterCreate = null; then?.(f); }
  }
  renderFolders();
}

function createFolder(name, then) {
  const id = rid();
  afterCreate = { id, name, then };
  if (!send({ type: 'folder.create', request_id: id, name })) afterCreate = null;
}
function saveTrack(f, ref) {
  const id = rid();
  saves.set(id, { fid: f.id, before: f.items.length });
  if (!send({ type: 'folder.add', request_id: id, folder_id: f.id, track: ref })) saves.delete(id);
}
function toQueue(fid, entry) {
  send({ type: 'folder.to_queue', request_id: rid(), folder_id: fid, entry_id: entry });
}
function setOpen(fid, on) {
  if (on) openSet.add(fid); else openSet.delete(fid);
  saveOpen(); renderFolders();
}
function endFolderAdd(fid, ok, silent) {
  const p = fpending.get(fid);
  if (p) clearTimeout(p.timer);
  fpending.delete(fid);
  if (ok) { drafts.delete(fid); ferrors.delete(fid); }
  if (!silent) renderFolders();
}
function addByUrl(f) {
  if (fpending.has(f.id)) return;
  const url = (drafts.get(f.id) || '').trim();
  if (!url) { ferrors.set(f.id, _('Colle un lien pour continuer.')); renderFolders(); return; }
  if (!/^https?:\/\//i.test(url)) { ferrors.set(f.id, ERRORS.invalid_url); renderFolders(); return; }
  ferrors.delete(f.id);
  const id = rid();
  if (!send({ type: 'folder.add', request_id: id, folder_id: f.id, url })) return;
  // yt-dlp can take up to 20 s; after that, stop waiting.
  fpending.set(f.id, { id, before: f.items.length, timer: setTimeout(() => { ferrors.set(f.id, _('Pas de réponse du serveur. Vérifie le dossier et réessaie.')); endFolderAdd(f.id, false); }, 25000) });
  renderFolders();
}

function folderNode(f) {
  const open = openSet.has(f.id), bodyId = 'fbody-' + f.id, busy = fpending.has(f.id);
  const active = state?.me.active_playlist === f.id;
  const li = h('li', { class: 'folder' + (open ? ' is-open' : '') + (active ? ' is-active' : '') });
  const head = h('div', { class: 'folder__head' },
    h('button', { type: 'button', class: 'folder__toggle', 'data-focus': 'ft-' + f.id, 'aria-expanded': String(open), 'aria-controls': open ? bodyId : null, onclick: () => setOpen(f.id, !open) },
      CHEVRON(),
      h('span', { class: 'folder__name' }, active ? h('span', { class: 'tag', text: _('playlist active') }) : null, f.name),
      h('span', { class: 'folder__count', text: plural(f.items.length, 'morceau', 'morceaux') })),
    // aria-pressed: a toggle; an empty folder cannot become the playlist (aria-disabled keeps it focusable)
    h('button', {
      type: 'button', class: 'btn btn--small btn--quiet folder__play', 'data-focus': 'fpl-' + f.id, 'aria-pressed': String(active),
      'aria-disabled': !active && !f.items.length ? 'true' : null,
      title: _('Quand ta file est vide, ce dossier joue à ton tour, en boucle'),
      'aria-label': active ? _('Arrêter la playlist active {name}', { name: f.name }) : _('Jouer {name} comme playlist active', { name: f.name }),
      text: active ? _('Arrêter') : _('Playlist active'),
      onclick: () => { if (active || f.items.length) setPlaylist(active ? 0 : f.id); },
    }));
  dragSource(head, { kind: 'folder', fid: f.id });
  li.append(head);
  for (const [id, r] of reports) if (r.folder_id === f.id) li.append(reportNode(id, r));
  dropZone(li, (d) => d.kind === 'track' || d.kind === 'result', (d) => saveTrack(f, d.ref));
  if (!open) return li;

  const err = ferrors.get(f.id);
  const input = h('input', {
    class: 'input', id: 'furl-' + f.id, type: 'text', inputmode: 'url', autocomplete: 'off', spellcheck: 'false',
    placeholder: _('Colle un lien pour le ranger ici'), 'data-focus': 'furl-' + f.id, 'aria-describedby': 'ferr-' + f.id,
    'aria-invalid': err ? 'true' : null, readonly: busy,
  });
  input.value = drafts.get(f.id) || '';
  input.addEventListener('input', () => { drafts.set(f.id, input.value); if (ferrors.delete(f.id)) { input.removeAttribute('aria-invalid'); document.getElementById('ferr-' + f.id).hidden = true; } });
  const form = h('form', { class: 'add folder__add', novalidate: true },
    h('label', { class: 'sr-only', for: 'furl-' + f.id, text: _('Lien à ranger dans {name}', { name: f.name }) }), input,
    h('button', { class: 'btn btn--primary', type: 'submit', 'data-focus': 'fadd-' + f.id, disabled: busy, text: busy ? _('Analyse du lien…') : _('Ajouter') }),
    h('p', { class: 'field-error', id: 'ferr-' + f.id, role: 'alert', hidden: !err, text: err || '' }));
  form.addEventListener('submit', (ev) => { ev.preventDefault(); addByUrl(f); });

  const tools = h('div', { class: 'folder__tools' },
    h('button', { type: 'button', class: 'btn btn--small btn--quiet', 'data-focus': 'fall-' + f.id, disabled: !f.items.length, text: _('Tout mettre dans la file'), onclick: () => toQueue(f.id) }),
    h('button', { type: 'button', class: 'btn btn--small btn--quiet', 'data-focus': 'fren-' + f.id, text: _('Renommer'), onclick: async () => {
      const name = await nameDialog(_('Renommer le dossier'), _('Renommer'), f.name);
      if (name && name !== f.name) send({ type: 'folder.rename', request_id: rid(), folder_id: f.id, name });
    } }),
    h('button', { type: 'button', class: 'btn btn--small btn--quiet btn--danger', 'data-focus': 'fdel-' + f.id, text: _('Supprimer'), onclick: async () => {
      const n = f.items.length;
      if (await confirmDialog(_('Supprimer « {name} » ?', { name: f.name }), n ? _('Les {count} seront supprimés.', { count: plural(n, 'morceau rangé', 'morceaux rangés') }) : _('Ce dossier est vide.'), _('Supprimer'))) send({ type: 'folder.delete', request_id: rid(), folder_id: f.id });
    } }));

  const items = f.items.length
    ? h('ul', { class: 'queue queue--folder' }, ...f.items.map((it) => {
      const t = it.track;
      const row = h('li', {},
        thumbOf(t),
        h('div', { class: 'queue__text' }, h('p', { class: 'queue__title' }, titleOf(t)), h('p', { class: 'queue__by' }, srcTag(t.source), t.uploader)),
        h('span', { class: 'queue__dur', text: fmt(t.duration_s) }),
        h('div', { class: 'queue__acts' },
          h('button', { type: 'button', class: 'btn btn--small btn--quiet', 'data-focus': `fq-${f.id}-${it.entry_id}`, 'aria-label': _('Mettre {title} dans la file', { title: t.title }), text: _('Vers la file'), onclick: () => toQueue(f.id, it.entry_id) }),
          h('button', { type: 'button', class: 'btn btn--small queue__rm', 'data-focus': `fx-${f.id}-${it.entry_id}`, 'aria-label': _('Retirer {title} du dossier', { title: t.title }), title: _('Retirer'),
            onclick: () => send({ type: 'folder.remove', request_id: rid(), folder_id: f.id, entry_id: it.entry_id }) }, XICON())));
      dragSource(row, { kind: 'item', fid: f.id, entry: it.entry_id });
      return row;
    }))
    : h('p', { class: 'hint', text: _('Dossier vide. Colle un lien ou range un morceau ici.') });
  li.append(h('div', { class: 'folder__body', id: bodyId }, form, tools, items));
  return li;
}
function renderFolders() {
  if (!folders) return;
  $('folders-meta').textContent = `${folders.length} / ${MAX_FOLDERS}`;
  $('folders-empty').hidden = folders.length > 0;
  fill($('folders'), folders.map(folderNode));
}
$('folder-new').addEventListener('click', async () => {
  const name = await nameDialog(_('Nouveau dossier'), _('Créer'), '');
  if (name) createFolder(name, (f) => setOpen(f.id, true));
});

// --- playlist import ---
const jobs = new Map();       // job_id -> last import_progress; every message is applied by job_id, so tabs and replays are idempotent
const finished = new Set();   // job_ids already closed: late progress and a second import_done are ignored
const cancelling = new Set(); // job_ids with a cancel sent
const reports = new Map();    // job_id -> {folder_id, name, unmatched, open}: "Non trouvés" lists, kept until dismissed
let imp = null;               // {id, from, url, timer}: playlist.import sent, no progress or error yet

// A playlist link, not a single track: {kind: 'playlist' | 'both' (video + playlist), url: what to import}.
function playlistOf(raw) {
  let u; try { u = new URL(raw); } catch { return null; }
  if (/^\/(album|playlist)\/[\w-]+(\/show)?\/?$/.test(u.hash.slice(1))) return { kind: 'playlist', url: raw }; // a Navidrome link
  const host = u.hostname.replace(/^(www|m|music|open)\./, '');
  if (host === 'youtube.com' || host === 'youtu.be') {
    const list = u.searchParams.get('list');
    if (!list) return null;
    const video = host === 'youtu.be' || u.searchParams.has('v');
    if (video && list.startsWith('RD')) return null; // a video with its auto-generated mix: just a track
    return { kind: video ? 'both' : 'playlist', url: 'https://www.youtube.com/playlist?list=' + encodeURIComponent(list) };
  }
  const ok = (host === 'deezer.com' && /^\/([a-z]{2}(-[a-z]{2})?\/)?playlist\/\d+/i.test(u.pathname))
    || (host === 'spotify.com' && /^\/(intl-[a-z]+\/)?playlist\/\w+/.test(u.pathname));
  return ok ? { kind: 'playlist', url: raw } : null;
}

const importField = (from) => $(from === 'add' ? 'add-q' : 'import-url');
function startImport(url, from) {
  const id = rid();
  if (!send({ type: 'playlist.import', request_id: id, url })) return;
  if (from === 'add' || from === 'folders') importField(from).value = '';
  imp = { id, from, url, timer: setTimeout(() => { if (imp?.id === id) importFailed(_('Pas de réponse du serveur. Vérifie tes dossiers et réessaie.')); }, 30000) };
  syncAddBtn(); renderImportForm();
}
function endImp() {
  if (!imp) return;
  clearTimeout(imp.timer); imp = null;
  renderImportForm();
}
function importFailed(text) {
  const { from, url } = imp;
  endImp();
  if (from === 'spotify') { sp.msg = text; renderSpotify(); return; }
  if (from === 'album') { toast(text, 'error'); renderSearch(); return; }
  if (!importField(from).value) importField(from).value = url; // give the link back
  if (from === 'add') { showAddError(text); syncAddBtn(); } else showImportError(text);
}
function showImportError(text) {
  const e = $('import-error');
  e.textContent = text || ''; e.hidden = !text;
  $('import-url').setAttribute('aria-invalid', text ? 'true' : 'false');
}
function renderImportForm() {
  const busy = !!imp || jobs.size > 0;
  $('import-url').readOnly = busy;
  const b = $('import-btn');
  b.setAttribute('aria-disabled', String(busy)); // aria-disabled keeps keyboard focus on the button
  b.textContent = busy ? _('Import en cours…') : _('Importer une playlist');
  for (const x of document.querySelectorAll('.splaylists .btn')) x.setAttribute('aria-disabled', String(busy));
}
$('import-form').addEventListener('submit', (ev) => {
  ev.preventDefault();
  if (imp || jobs.size) return;
  const url = $('import-url').value.trim();
  if (!isUrl(url)) { showImportError(url ? IMPORT_ERRORS.invalid_url : _('Colle le lien d’une playlist pour continuer.')); $('import-url').focus(); return; }
  showImportError('');
  startImport(url, 'folders');
});
$('import-url').addEventListener('input', () => showImportError(''));

// Pasted into the main field: offer the import instead of adding one track.
function hideChoice() { $('add-choice').hidden = true; }
function showChoice(pl, q) {
  const both = pl.kind === 'both', add = $('add-q');
  $('add-choice-text').textContent = both ? _('Ce lien contient une vidéo et sa playlist.') : _('Ce lien est une playlist, pas un morceau.');
  const btn = (text, cls, run) => h('button', { type: 'button', class: 'btn btn--small ' + cls, text, onclick: () => { hideChoice(); run(); } });
  const acts = [
    both ? btn(_('Ajouter la vidéo'), 'btn--ghost', () => addLink(q)) : null,
    btn(_('Importer comme dossier'), 'btn--primary', () => { showAddError(''); if (imp || jobs.size) showAddError(IMPORT_ERRORS.busy); else startImport(pl.url, 'add'); }),
    btn(_('Annuler'), 'btn--quiet', () => add.focus()),
  ].filter(Boolean);
  $('add-choice-acts').replaceChildren(...acts);
  $('add-choice').hidden = false;
  acts[0].focus();
}

function onImportProgress(m) {
  if (finished.has(m.job_id)) return;
  jobs.set(m.job_id, m);
  endImp();
  renderImports();
}
function onImportDone(m) {
  if (finished.has(m.job_id)) return;
  finished.add(m.job_id); jobs.delete(m.job_id); cancelling.delete(m.job_id);
  endImp();
  const found = _('{matched}/{total} trouvés', { matched: m.matched, total: m.total });
  if (m.cancelled) toast(_('Import annulé : {found}.', { found }), 'warn');
  else if (m.truncated) toast(_('Import terminé, tronqué à {n} : {found}.', { n: MAX_FOLDER_ITEMS, found }), 'warn');
  else toast(_('Import terminé : {found}.', { found }));
  const unmatched = (Array.isArray(m.unmatched) ? m.unmatched : []).filter((u) => u && u.title);
  if (unmatched.length) reports.set(m.job_id, { folder_id: m.folder_id, name: m.name, unmatched, open: false });
  renderImports();
  renderFolders();
}

function jobNode(j) {
  const name = j.name || _('Playlist'), un = typeof j.unmatched === 'number' ? j.unmatched : (j.unmatched?.length ?? 0);
  const fill = h('div', { class: 'import-job__fill' });
  fill.style.width = (j.total > 0 ? Math.min(100, (j.done / j.total) * 100) : 0).toFixed(1) + '%';
  const stop = cancelling.has(j.job_id);
  return h('li', { class: 'import-job' },
    h('div', { class: 'import-job__top' },
      h('span', { class: 'import-job__name' }, srcTag(j.source), name),
      h('span', { class: 'import-job__count', text: `${j.done}/${j.total}` })),
    h('div', { class: 'import-job__bar', role: 'progressbar', 'aria-label': _('Import de {name}', { name }), 'aria-valuemin': 0, 'aria-valuemax': j.total, 'aria-valuenow': j.done, 'aria-valuetext': _('{done} sur {total}', { done: j.done, total: j.total }) }, fill),
    h('div', { class: 'import-job__bottom' },
      h('span', { class: 'import-job__stats', text: _('{matched} trouvés · {unmatched} non trouvés', { matched: j.matched, unmatched: un }) }),
      h('button', {
        type: 'button', class: 'btn btn--small btn--quiet', 'data-focus': 'imp-cancel-' + j.job_id, 'aria-disabled': stop ? 'true' : null,
        'aria-label': _("Annuler l'import de {name}", { name }), text: stop ? _('Annulation…') : _('Annuler'),
        onclick: () => { if (!stop && send({ type: 'playlist.import_cancel', job_id: j.job_id })) { cancelling.add(j.job_id); renderImports(); } },
      })));
}
function renderImports() {
  renderImportForm();
  const list = $('imports'), hadFocus = list.contains(document.activeElement);
  fill(list, [...jobs.values()].map(jobNode));
  if (hadFocus && !list.contains(document.activeElement)) $('import-url').focus(); // the row (and its button) is gone
}
function reportNode(id, r) {
  const det = h('details', { class: 'unmatched__list', open: r.open },
    h('summary', { 'data-focus': 'unm-' + id, text: _('Non trouvés ({n})', { n: r.unmatched.length }) }),
    h('ul', { tabindex: 0, 'aria-label': _('Morceaux non trouvés pour {name}', { name: r.name }) },
      ...r.unmatched.map((u) => h('li', { text: u.artist ? `${u.artist} – ${u.title}` : u.title }))));
  det.addEventListener('toggle', () => { r.open = det.open; });
  return h('div', { class: 'unmatched' }, det,
    h('button', {
      type: 'button', class: 'btn btn--small btn--quiet', 'data-focus': 'unm-x-' + id, text: _('Fermer'), 'aria-label': _('Fermer la liste des morceaux non trouvés de {name}', { name: r.name }),
      onclick: () => { reports.delete(id); renderFolders(); document.querySelector(`[data-focus="ft-${CSS.escape(String(r.folder_id))}"]`)?.focus(); },
    }));
}

// --- Spotify connect (private playlists). The back end owns the OAuth flow: connecting is a plain navigation. ---
const sp = { enabled: false, connected: false, name: '', open: false, req: null, items: null, msg: '', timer: null };

function onSpotify(m) {
  const hadFocus = $('spotify').contains(document.activeElement);
  const was = sp.connected;
  Object.assign(sp, { enabled: feat.spotify && !!m.enabled, connected: feat.spotify && !!m.enabled && !!m.connected, name: typeof m.name === 'string' ? m.name : '' });
  if (!sp.connected) { clearTimeout(sp.timer); Object.assign(sp, { open: false, req: null, items: null, msg: '' }); }
  renderSpotify();
  // The control that had focus is gone (connect <-> disconnect): hand focus to its successor.
  if (hadFocus && was !== sp.connected && sp.enabled) (sp.connected ? $('spotify-list') : $('spotify-login')).focus();
}
function loadPlaylists() {
  const id = rid();
  if (!send({ type: 'spotify.playlists', request_id: id })) return;
  clearTimeout(sp.timer);
  Object.assign(sp, { open: true, req: id, items: null, msg: '' });
  sp.timer = setTimeout(() => { if (sp.req === id) spotifyFailed('timeout', _('Pas de réponse du serveur. Réessaie.')); }, 25000);
  renderSpotify();
}
function onSpotifyPlaylists(m) {
  if (!sp.req || m.request_id !== sp.req) return;
  clearTimeout(sp.timer); sp.req = null;
  sp.items = (Array.isArray(m.playlists) ? m.playlists : []).filter((p) => p && typeof p.id === 'string' && p.name);
  renderSpotify();
}
function spotifyFailed(code, text, message) {
  clearTimeout(sp.timer); sp.req = null;
  if (code === 'source_disabled' || code === 'feature_disabled') sp.enabled = false; // connect not configured on this server: hide the section
  else sp.msg = message || text;
  renderSpotify();
}
function importSpotify(p) {
  if (imp || jobs.size) { toast(IMPORT_ERRORS.busy, 'warn'); return; }
  sp.msg = '';
  startImport('https://open.spotify.com/playlist/' + encodeURIComponent(p.id), 'spotify');
}
function renderSpotify() {
  $('spotify').hidden = !sp.enabled;
  if (!sp.enabled) return;
  const c = sp.connected;
  $('spotify-login').hidden = $('spotify-hint').hidden = c;
  $('spotify-who').hidden = $('spotify-list').hidden = $('spotify-out').hidden = !c;
  $('spotify-who').replaceChildren(...(sp.name ? [_('Spotify : '), h('strong', { text: sp.name })] : [_('Spotify connecté')]));
  $('spotify-list').setAttribute('aria-expanded', String(c && sp.open));
  const show = c && sp.open, list = sp.items;
  const msg = !show ? '' : sp.msg || (sp.req ? _('Chargement de tes playlists…') : list && !list.length ? _('Aucune playlist sur ce compte.') : '');
  $('spotify-msg').textContent = msg;
  $('spotify-msg').hidden = !msg;
  $('spotify-msg').classList.toggle('is-error', !!sp.msg);
  $('spotify-playlists').hidden = !(show && list?.length);
  const busy = !!imp || jobs.size > 0;
  fill($('spotify-playlists'), show && list ? list.map((p) => h('li', {},
    h('div', { class: 'queue__text' },
      h('p', { class: 'queue__title', text: p.name }),
      h('p', { class: 'queue__by' }, p.public === false ? h('span', { class: 'tag tag--quiet', text: _('privée') }) : null,
        [p.owner, plural(Number(p.tracks) || 0, 'morceau', 'morceaux')].filter(Boolean).join(' · '))),
    h('button', {
      type: 'button', class: 'btn btn--small btn--quiet', 'data-focus': 'sp-' + p.id, 'aria-disabled': String(busy),
      'aria-label': _('Importer la playlist {name}', { name: p.name }), text: _('Importer'), onclick: () => importSpotify(p),
    }))) : []);
}
$('spotify-list').addEventListener('click', () => {
  if (!sp.open) { loadPlaylists(); return; }
  clearTimeout(sp.timer); Object.assign(sp, { open: false, req: null, msg: '' });
  renderSpotify();
});
$('spotify-out').addEventListener('click', async () => {
  if (await confirmDialog(_('Déconnecter Spotify ?'), _('Tu ne pourras plus importer tes playlists privées tant que tu ne te reconnectes pas.'), _('Déconnecter'))) send({ type: 'spotify.disconnect' });
});
{ // The server redirects back to /?spotify=connected|error after the OAuth round trip.
  const url = new URL(location.href), r = url.searchParams.get('spotify');
  if (r) {
    if (r === 'connected') toast(_('Spotify connecté.')); else if (r === 'error') toast(_('Connexion Spotify échouée.'), 'error');
    url.searchParams.delete('spotify');
    history.replaceState(null, '', url.pathname + url.search + url.hash);
  }
}

renderSearch();
renderImportForm();

// --- progress, ticking locally ---
function expectedPos() {
  const n = state?.now;
  if (!n) return 0;
  const p = n.position_s + (Date.now() + clockOffset - n.position_at) / 1000;
  return Math.min(Math.max(p, 0), n.track.duration_s || p);
}
let lastAria = -1;
function tick() {
  updateEtas();
  const n = state?.now;
  if (!n) return;
  const pos = expectedPos(), dur = n.track.duration_s || 1;
  lyricsTick(pos);
  $('progress-fill').style.width = Math.min(100, (pos / dur) * 100).toFixed(2) + '%';
  $('t-elapsed').textContent = fmt(pos);
  const sec = Math.floor(pos);
  if (sec !== lastAria && sec % 5 === 0) { // announce rarely: aria values change every 5 s
    lastAria = sec;
    const bar = $('progress');
    bar.setAttribute('aria-valuenow', String(Math.round((pos / dur) * 100)));
    bar.setAttribute('aria-valuetext', _('{done} sur {total}', { done: fmt(pos), total: fmt(dur) }));
  }
  mirrorDrift(pos);
}
setInterval(tick, 250);

// --- muted mirror (youtube-nocookie), opt-in ---
const YT_ORIGIN = 'https://www.youtube-nocookie.com';
let mirrorOn = localStorage.getItem('teubby.mirror') === '1';
let mirrorPlay = null, mirrorWin = null, mirrorTime = null, lastSeek = 0;

function setMirror(on) {
  mirrorOn = on;
  try { localStorage.setItem('teubby.mirror', on ? '1' : '0'); } catch { /* private mode */ }
  mirrorUpdate();
}
$('btn-mirror').addEventListener('click', () => setMirror(!mirrorOn));

function mirrorUpdate() {
  const b = $('btn-mirror');
  b.setAttribute('aria-pressed', String(mirrorOn));
  b.textContent = mirrorOn ? _('Miroir muet : activé') : _('Miroir muet : désactivé');
  const frame = $('mirror-frame');
  const n = state?.now;
  $('mirror').hidden = !(mirrorOn && n);
  if (!mirrorOn || !n) { if (mirrorPlay) { frame.replaceChildren(); mirrorPlay = mirrorWin = null; } return; }
  if (n.track.source !== 'yt') {
    if (mirrorPlay !== 'note') { frame.replaceChildren(h('p', { class: 'mirror__note', text: _('Le miroir ne gère que YouTube.') })); mirrorPlay = 'note'; }
    return;
  }
  if (mirrorPlay === n.play_id) return;
  mirrorPlay = n.play_id; mirrorTime = null;
  const id = encodeURIComponent(n.track.source_id);
  const src = `${YT_ORIGIN}/embed/${id}?autoplay=1&mute=1&controls=0&disablekb=1&playsinline=1&rel=0&enablejsapi=1&start=${Math.floor(expectedPos())}&origin=${encodeURIComponent(location.origin)}`;
  const f = h('iframe', { src, title: _('Miroir muet du morceau en cours'), allow: 'autoplay; encrypted-media', referrerpolicy: 'strict-origin-when-cross-origin' });
  f.addEventListener('load', () => { // subscribe to currentTime updates
    mirrorWin = f.contentWindow;
    mirrorWin.postMessage(JSON.stringify({ event: 'listening', id: 1, channel: 'widget' }), YT_ORIGIN);
  });
  frame.replaceChildren(f);
}
window.addEventListener('message', (ev) => {
  if (ev.origin !== YT_ORIGIN || ev.source !== mirrorWin) return;
  let d; try { d = typeof ev.data === 'string' ? JSON.parse(ev.data) : ev.data; } catch { return; }
  if (d?.event === 'infoDelivery' && typeof d.info?.currentTime === 'number') mirrorTime = d.info.currentTime;
  else if (d?.event === 'onReady') mirrorWin?.postMessage(JSON.stringify({ event: 'listening', id: 1, channel: 'widget' }), YT_ORIGIN);
});
function mirrorDrift(pos) {
  if (!mirrorOn || !mirrorWin || mirrorTime == null || mirrorPlay !== state.now?.play_id) return;
  if (Math.abs(mirrorTime - pos) > 2 && Date.now() - lastSeek > 4000) {
    lastSeek = Date.now();
    mirrorWin.postMessage(JSON.stringify({ event: 'command', func: 'seekTo', args: [pos, true] }), YT_ORIGIN);
  }
}

mirrorUpdate();

// --- lyrics: a panel under the progress bar, and the karaoke toggle for the room screen ---
function renderLyrics() {
  const n = state.now, key = n ? n.track.source + ':' + n.track.source_id : '';
  if (key !== lyr.key) {
    lyr = { key, l: null, cur: -2 };
    $('lyrics').replaceChildren();
    if (n) lyricsFor(n.track).then((l) => {
      if (lyr.key !== key || !l) return;
      lyr.l = l;
      const lines = l.synced ? l.synced.map((x) => x.text || '♪') : l.plain.split('\n');
      $('lyrics').replaceChildren(...lines.map((t) => h('p', { class: 'lyrics__line', text: t })));
      $('lyrics').classList.toggle('lyrics--synced', !!l.synced);
      showLyrics();
      tick();
    });
  }
  showLyrics();
}
function showLyrics() {
  const karaoke = !!state?.room.karaoke;
  $('btn-lyrics').hidden = !lyr.l;
  $('btn-lyrics').setAttribute('aria-pressed', String(lyricsOpen));
  $('lyrics').hidden = !(lyr.l && lyricsOpen);
  $('btn-karaoke').hidden = !(lyr.l?.synced || karaoke); // the kiosk only shows synced lyrics; stay visible to switch it off
  $('btn-karaoke').setAttribute('aria-pressed', String(karaoke));
}
function lyricsTick(pos) {
  const s = lyr.l?.synced;
  if (!s || !lyricsOpen) return;
  const i = lineAt(s, pos + 0.3); // a little ahead: reading lags singing
  if (i === lyr.cur) return;
  const box = $('lyrics'), lines = box.children;
  lines[lyr.cur]?.classList.remove('is-current');
  lyr.cur = i;
  const el = lines[i];
  if (!el) return;
  el.classList.add('is-current');
  box.scrollTo({ top: el.offsetTop - box.clientHeight / 2 + el.clientHeight / 2, behavior: 'smooth' });
}
$('btn-lyrics').addEventListener('click', () => {
  lyricsOpen = !lyricsOpen;
  try { localStorage.setItem('teubby.lyrics', lyricsOpen ? '1' : '0'); } catch { /* private mode */ }
  lyr.cur = -2;
  showLyrics();
  tick();
});
$('btn-karaoke').addEventListener('click', () => state && send({ type: state.room.karaoke ? 'karaoke.off' : 'karaoke.on' }));
