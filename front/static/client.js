import { connect } from './ws.js';

const $ = (id) => document.getElementById(id);
const ERRORS = {
  invalid_url: "Ce lien n'est pas pris en charge. Utilise un lien YouTube ou SoundCloud.",
  live_not_allowed: 'Les directs et premières ne sont pas acceptés.',
  not_embeddable: "Cette vidéo n'autorise pas la lecture intégrée.",
  unavailable: 'Vidéo introuvable ou sans durée.',
  preview_only: 'SoundCloud ne donne que 30 s de ce morceau.',
  resolver_unavailable: 'Analyse du lien impossible pour le moment. Réessaie.',
  queue_full: 'Ta file est pleine (30 morceaux).',
  not_found: "Ce morceau n'existe plus.",
  forbidden: "Tu n'as pas le droit de faire ça.",
  vote_not_allowed: 'Vote impossible pour ce morceau.',
  busy: 'Le serveur est occupé. Réessaie dans un instant.',
  bad_request: 'Requête invalide.',
  internal_error: 'Erreur interne. Réessaie.',
};
const FATAL = [4001, 4003];
const MAX_QUEUE = 30;

let state = null;          // last `state` of the current connection
let clockOffset = 0;       // server_time - Date.now(), measured when the state arrived
let pending = null;        // {id, before, playId, timer} while a queue.add runs
let reqSeq = 0;
let conn = { state: 'connecting' };
let fatalCode = null;
let newIds = new Set();
let seenQueue = false;

// --- DOM helper: text only, never innerHTML ---
function h(tag, props = {}, ...kids) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) {
    if (v == null || v === false) continue;
    if (k === 'class') e.className = v;
    else if (k === 'text') e.textContent = v;
    else if (k.startsWith('on')) e.addEventListener(k.slice(2), v);
    else e.setAttribute(k, v === true ? '' : v);
  }
  for (const c of kids) if (c != null) e.append(c);
  return e;
}

// Replace a container's children and keep keyboard focus on the same logical control.
function fill(container, nodes) {
  const key = container.contains(document.activeElement) ? document.activeElement.dataset?.focus : null;
  container.replaceChildren(...nodes);
  if (key) container.querySelector(`[data-focus="${CSS.escape(key)}"]`)?.focus();
}

const fmt = (s) => {
  s = Math.max(0, Math.floor(s));
  const m = Math.floor(s / 60), r = s % 60;
  return s >= 3600 ? `${Math.floor(m / 60)}:${String(m % 60).padStart(2, '0')}:${String(r).padStart(2, '0')}` : `${m}:${String(r).padStart(2, '0')}`;
};
const plural = (n, one, many) => `${n} ${n > 1 ? many : one}`;
const safeUrl = (u) => (typeof u === 'string' && /^https:\/\//.test(u) ? u : null);

// --- toasts ---
function toast(message, level = 'info') {
  if (!message) return;
  const t = h('p', { class: `toast toast--${['warn', 'error'].includes(level) ? level : 'info'}`, text: message });
  $('toasts').append(t);
  setTimeout(() => { t.classList.add('is-leaving'); setTimeout(() => t.remove(), 220); }, level === 'info' ? 6000 : 9000);
  while ($('toasts').children.length > 4) $('toasts').firstElementChild.remove();
}

// --- confirm dialog ---
function confirmDialog(title, text, ok) {
  const d = $('confirm');
  $('confirm-title').textContent = title;
  $('confirm-text').textContent = text;
  $('confirm-ok').textContent = ok;
  return new Promise((resolve) => {
    d.addEventListener('close', () => resolve(d.returnValue === 'ok'), { once: true });
    d.showModal();
  });
}

// --- session: the back says which cookie we carry; the CSRF token is only for the logout form ---
{
  const res = await fetch('/api/session', { credentials: 'same-origin', cache: 'no-store' }).catch(() => null);
  const me = res?.ok ? await res.json().catch(() => null) : null;
  if (res?.status === 401 || (me && me.kind !== 'user')) {
    location.replace('/auth/login');
    await new Promise(() => {}); // never connect the WebSocket while the browser navigates away
  }
  // 503 or network error: carry on, the WebSocket reports the problem and logout needs a reload.
  if (me) document.querySelector('.foot__logout input[name="csrf"]').value = me.csrf;
}

// --- websocket ---
const ws = connect({
  path: '/ws/client',
  fatal: FATAL,
  onStatus: (s) => { conn = s; renderStrips(); renderStale(); },
  onFatal: (code) => { fatalCode = code; renderStrips(); renderStale(); },
  onMessage: (m) => {
    if (m.type === 'state') onState(m);
    else if (m.type === 'notice') toast(m.message, m.level);
    else if (m.type === 'error') onError(m);
  },
});

function send(msg) {
  if (!ws.send(msg)) { toast('Connexion perdue, action non envoyée.', 'warn'); return false; }
  return true;
}

function onError(m) {
  if (m.code === 'incompatible_version') { fatalCode = 'version'; renderStrips(); return; }
  const text = ERRORS[m.code] || m.message || 'Erreur.';
  if (pending && m.request_id === pending.id) { endPending(false); showAddError(text); }
  else toast(text, 'error');
}

function onState(s) {
  state = s;
  clockOffset = s.server_time - Date.now();
  // Mark items added since the previous state as new (not on the first state).
  const ids = new Set(s.my_queue.map((q) => q.item_id));
  if (seenQueue) for (const id of ids) if (!prevIds.has(id)) newIds.add(id);
  newIds = new Set([...newIds].filter((id) => ids.has(id)));
  prevIds = ids; seenQueue = true;
  if (pending && (s.my_queue.length !== pending.before || (s.now?.play_id ?? '') !== pending.playId)) endPending(true);
  render();
}
let prevIds = new Set();

// --- add form ---
function showAddError(text) {
  const e = $('add-error');
  e.textContent = text || '';
  e.hidden = !text;
  $('add-url').setAttribute('aria-invalid', text ? 'true' : 'false');
}
function endPending(ok) {
  clearTimeout(pending.timer);
  pending = null;
  $('add-btn').disabled = false;
  $('add-btn').textContent = 'Ajouter';
  $('add-url').readOnly = false;
  if (ok) { $('add-url').value = ''; showAddError(''); }
}
$('add-form').addEventListener('submit', (ev) => {
  ev.preventDefault();
  if (pending) return;
  const url = $('add-url').value.trim();
  if (!url) { showAddError('Colle un lien pour continuer.'); $('add-url').focus(); return; }
  if (!/^https?:\/\//i.test(url)) { showAddError(ERRORS.invalid_url); $('add-url').focus(); return; }
  showAddError('');
  const id = 'r' + ++reqSeq;
  if (!send({ type: 'queue.add', request_id: id, url })) return;
  pending = {
    id, before: state?.my_queue.length ?? 0, playId: state?.now?.play_id ?? '',
    // yt-dlp can take up to 20 s; after that, stop waiting.
    timer: setTimeout(() => { if (pending) { endPending(false); showAddError('Pas de réponse du serveur. Vérifie ta file et réessaie.'); } }, 25000),
  };
  $('add-btn').disabled = true; $('add-btn').textContent = 'Analyse du lien…'; $('add-url').readOnly = true;
});
$('add-url').addEventListener('input', () => { if (!pending) showAddError(''); });

// --- actions ---
$('btn-skip').addEventListener('click', () => state?.now && send({ type: 'skip', play_id: state.now.play_id }));
$('btn-vote').addEventListener('click', () => {
  if (!state?.now) return;
  send({ type: state.vote.i_voted ? 'vote.unskip' : 'vote.skip', play_id: state.now.play_id });
});
$('btn-pause').addEventListener('click', () => send({ type: state?.room.paused ? 'admin.resume' : 'admin.pause' }));
$('btn-leave').addEventListener('click', async () => {
  if (await confirmDialog('Quitter la rotation ?', 'Ta file sera vidée. Tu pourras revenir en ajoutant un nouveau lien.', 'Je pars')) send({ type: 'leave' });
});

// --- render ---
function render() {
  const s = state;
  $('me-name').textContent = s.me.name;
  $('me-admin').hidden = !s.me.is_admin;
  renderOnAir();
  renderStrips();
  renderRotation();
  renderQueue();
  $('btn-pause').hidden = !s.me.is_admin;
  $('btn-pause').textContent = s.room.paused ? 'Reprendre la lecture' : 'Mettre en pause';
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
    title.textContent = 'Rien en lecture';
    $('onair-meta').hidden = false;
    $('onair-uploader').textContent = state.rotation.length ? 'La suite arrive.' : 'Ajoute un lien pour lancer la file.';
    $('onair-owner').parentElement.hidden = true;
    return;
  }
  $('onair-owner').parentElement.hidden = false;
  const url = safeUrl(n.track.url);
  title.replaceChildren(url ? h('a', { href: url, target: '_blank', rel: 'noopener noreferrer', text: n.track.title }) : n.track.title);
  $('onair-uploader').textContent = n.track.uploader;
  $('onair-owner').textContent = isMine ? 'toi' : n.owner.name;
  $('t-total').textContent = fmt(n.track.duration_s);
  const canSkip = isMine || state.me.is_admin;
  $('btn-skip').hidden = !canSkip;
  $('vote').hidden = canSkip;
  if (!canSkip) {
    const v = state.vote;
    const b = $('btn-vote');
    b.textContent = v.i_voted ? 'Retirer mon vote' : 'Voter pour passer';
    b.setAttribute('aria-pressed', String(v.i_voted));
    b.classList.toggle('btn--on-blue', true);
    $('vote-count').textContent = `${v.count} / ${v.threshold}`;
    $('vote-voters').textContent = v.voters.length ? 'Ont voté : ' + v.voters.join(', ') : 'Personne n’a voté.';
  }
}

function renderStrips() {
  const msgs = [];
  if (fatalCode === 4003) msgs.push(['warn', 'Ta session a expiré.', h('a', { href: '/auth/login', text: 'Se reconnecter' })]);
  else if (fatalCode === "version" || fatalCode === 4001) {
    msgs.push(['warn', 'Connexion fermée. ',
      h('a', { href: '/', text: 'Recharger la page' })]);
  } else if (conn.state === 'retry' || conn.state === 'connecting') {
    msgs.push(['warn', state ? 'Connexion perdue, nouvelle tentative en cours. Les infos affichées peuvent être périmées.' : 'Connexion au serveur…']);
  }
  if (state) {
    const g = state.me.grace_remaining_s;
    if (g != null) msgs.push(['warn', `Reconnexion en cours : tu quittes la rotation dans ${g} s si tu ne reviens pas.`]);
    if (!state.room.player_online) msgs.push(['warn', 'Le lecteur de la salle est hors ligne : rien ne sera diffusé.']);
    else if (state.room.player_stalled) msgs.push(['warn', 'Le lecteur ne répond plus depuis un moment.']);
    if (state.room.paused) msgs.push(['info', 'Lecture en pause par un admin.']);
  }
  fill($('strips'), msgs.map(([lvl, text, extra]) => h('p', { class: `strip strip--${lvl}` }, text, extra)));
}

function renderRotation() {
  const { rotation, me, now } = state;
  $('rotation-meta').textContent = rotation.length ? plural(rotation.length, 'personne', 'personnes') : '';
  const hint = $('rotation-hint');
  hint.hidden = rotation.length > 0 && me.in_rotation;
  hint.textContent = !rotation.length ? 'Personne dans la rotation.' : 'Ajoute un morceau pour entrer dans la rotation.';
  const offset = now && now.owner.sub !== me.sub ? 1 : 0;
  fill($('rotation'), rotation.map((r, i) => {
    const mine = r.sub === me.sub;
    const li = h('li', { class: mine ? 'is-me' : null, 'aria-current': mine ? 'true' : null },
      h('span', { class: 'rotation__rank', text: String(i + 1) }),
      h('span', { class: 'rotation__name', text: mine ? `${r.name} (moi)` : r.name }),
      h('span', { class: 'rotation__len', text: plural(r.queue_len, 'morceau', 'morceaux') }));
    if (mine) { const n = i + offset; li.append(h('span', { class: 'rotation__eta', text: n === 0 ? 'Tu es le prochain' : `dans ${plural(n, 'morceau', 'morceaux')}` })); }
    if (me.is_admin && r.queue_len > 0) {
      li.append(h('button', {
        type: 'button', class: 'btn btn--ghost btn--danger rotation__clear', 'data-focus': 'clear-' + r.sub,
        'aria-label': `Vider la file de ${r.name}`, text: 'Vider la file',
        onclick: async () => { if (await confirmDialog(`Vider la file de ${r.name} ?`, `Ses ${plural(r.queue_len, 'morceau', 'morceaux')} seront supprimés.`, 'Vider la file')) send({ type: 'admin.clear_queue', user_sub: r.sub }); },
      }));
    }
    return li;
  }));
}

const XICON = () => { const s = document.createElementNS('http://www.w3.org/2000/svg', 'svg'); s.setAttribute('viewBox', '0 0 14 14'); s.setAttribute('aria-hidden', 'true');
  const p = document.createElementNS('http://www.w3.org/2000/svg', 'path'); p.setAttribute('d', 'M2 2l10 10M12 2L2 12'); s.append(p); return s; };

function renderQueue() {
  const q = state.my_queue;
  $('queue-meta').textContent = `${q.length} / ${MAX_QUEUE}`;
  $('queue-empty').hidden = q.length > 0;
  fill($('queue'), q.map((it) => {
    const t = it.track, url = safeUrl(t.thumbnail_url), link = safeUrl(t.url);
    const thumb = url ? h('img', { class: 'thumb', src: url, alt: '', loading: 'lazy', width: 48, height: 48, referrerpolicy: 'no-referrer' })
      : h('span', { class: 'thumb thumb--empty', 'aria-hidden': 'true', text: t.source === 'sc' ? 'SC' : 'YT' });
    return h('li', {},
      thumb,
      h('div', { class: 'queue__text' },
        h('p', { class: 'queue__title' }, link ? h('a', { href: link, target: '_blank', rel: 'noopener noreferrer', text: t.title }) : t.title),
        h('p', { class: 'queue__by' }, newIds.has(it.item_id) ? h('span', { class: 'tag', text: 'nouveau' }) : null, t.uploader)),
      h('span', { class: 'queue__dur', text: fmt(t.duration_s) }),
      h('button', {
        type: 'button', class: 'btn btn--small queue__rm', 'data-focus': 'rm-' + it.item_id, 'aria-label': `Retirer ${t.title}`, title: 'Retirer',
        onclick: () => send({ type: 'queue.remove', request_id: 'r' + ++reqSeq, item_id: it.item_id }),
      }, XICON()));
  }));
}

// --- progress, ticking locally ---
function expectedPos() {
  const n = state?.now;
  if (!n) return 0;
  const p = n.position_s + (Date.now() + clockOffset - n.position_at) / 1000;
  return Math.min(Math.max(p, 0), n.track.duration_s || p);
}
let lastAria = -1;
function tick() {
  const n = state?.now;
  if (!n) return;
  const pos = expectedPos(), dur = n.track.duration_s || 1;
  $('progress-fill').style.width = Math.min(100, (pos / dur) * 100).toFixed(2) + '%';
  $('t-elapsed').textContent = fmt(pos);
  const sec = Math.floor(pos);
  if (sec !== lastAria && sec % 5 === 0) { // announce rarely: aria values change every 5 s
    lastAria = sec;
    const bar = $('progress');
    bar.setAttribute('aria-valuenow', String(Math.round((pos / dur) * 100)));
    bar.setAttribute('aria-valuetext', `${fmt(pos)} sur ${fmt(dur)}`);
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
  b.textContent = `Miroir muet : ${mirrorOn ? 'activé' : 'désactivé'}`;
  const frame = $('mirror-frame');
  const n = state?.now;
  $('mirror').hidden = !(mirrorOn && n);
  if (!mirrorOn || !n) { if (mirrorPlay) { frame.replaceChildren(); mirrorPlay = mirrorWin = null; } return; }
  if (n.track.source !== 'yt') {
    if (mirrorPlay !== 'note') { frame.replaceChildren(h('p', { class: 'mirror__note', text: 'Le miroir ne gère que YouTube.' })); mirrorPlay = 'note'; }
    return;
  }
  if (mirrorPlay === n.play_id) return;
  mirrorPlay = n.play_id; mirrorTime = null;
  const id = encodeURIComponent(n.track.source_id);
  const src = `${YT_ORIGIN}/embed/${id}?autoplay=1&mute=1&controls=0&disablekb=1&playsinline=1&rel=0&enablejsapi=1&start=${Math.floor(expectedPos())}&origin=${encodeURIComponent(location.origin)}`;
  const f = h('iframe', { src, title: 'Miroir muet du morceau en cours', allow: 'autoplay; encrypted-media', referrerpolicy: 'strict-origin-when-cross-origin' });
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
