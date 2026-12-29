// Kiosk: plays what the server orders. WS: play/stop/reload in, hello/started/progress/ended/failed out.
// The bar takes owner and next name from `state` (anonymous view), title/position from the iframe APIs.
import { connect } from './ws.js';
import { srcTag } from './src.js';
import { _ } from './i18n.js';
import { lyricsFor, lineAt } from './lyrics.js';

const $ = (id) => document.getElementById(id);
const YT_ERRORS = [2, 5, 100, 101, 150, 153];
const stage = $('stage');
const ytHolder = Object.assign(document.createElement('div'), { hidden: true });
const scHolder = Object.assign(document.createElement('div'), { hidden: true });
const ndHolder = Object.assign(document.createElement('div'), { hidden: true, className: 'kiosk__cover' });
stage.append(ytHolder, scHolder, ndHolder);

let cur = null;   // {play_id, source, source_id, start_s, status: 'loading'|'playing'|'ended', pos, dur, title, author}
let room = null;  // last `state` received
let yt = null, ytLoading = null, sc = null, au = null; // au: the <audio> of a Navidrome track
const scripts = {};

function loadScript(src) {
  return (scripts[src] ??= new Promise((res, rej) => {
    const s = document.createElement('script');
    s.src = src; s.onload = res;
    s.onerror = () => { delete scripts[src]; rej(new Error('script ' + src)); };
    document.head.append(s);
  }));
}

// --- session: without a player session, go log the kiosk in ---
{
  const res = await fetch('/api/session', { credentials: 'same-origin', cache: 'no-store' }).catch(() => null);
  if (res?.status === 401) {
    location.replace('/player/login');
    await new Promise(() => {}); // never connect the WebSocket while the browser navigates away
  }
}

// --- front version: reload on a new deploy, never while a track plays ---
const fetchVersion = () => fetch('/version.txt', { cache: 'no-store' }).then((r) => (r.ok ? r.text() : null)).then((t) => t?.trim() || null).catch(() => null);
let baseline = fetchVersion(); // read once at load, without delaying the WebSocket
async function checkVersion() {
  const v = await fetchVersion(); // errors are ignored: null
  if (!v) return;
  const b = await baseline;
  if (!b) { baseline = Promise.resolve(v); return; } // the load-time read failed: adopt the first good one
  // Checked after the fetch: a play may have started meanwhile. The hello after the reload resyncs the server.
  if (v !== b && (!cur || cur.status === 'ended')) location.reload();
}
setInterval(checkVersion, 5 * 60 * 1000);

// --- websocket ---
const ws = connect({
  path: '/ws/player',
  fatal: [4001, 4003],
  onOpen: hello,
  onFatal: (code) => {
    halt();
    $('idle-msg').textContent = code === 4001 ? _('Lecteur remplacé : un autre lecteur est connecté.') : _('Session du lecteur expirée.');
    $('idle-link').hidden = code !== 4003;
  },
  onMessage: (m) => {
    if (m.type === 'state') { room = m; drawBar(); }
    else if (m.type === 'play') play(m);
    else if (m.type === 'stop') { if (!cur || !m.play_id || m.play_id === cur.play_id) { halt(); checkVersion(); } }
    else if (m.type === 'reload') location.reload();
    else if (m.type === 'error' && m.code === 'incompatible_version') location.reload();
  },
});
const send = (m) => ws.send(m);

function hello() {
  if (!cur) return send({ type: 'hello', status: 'idle' });
  if (cur.status === 'ended') return send({ type: 'hello', play_id: cur.play_id, status: 'ended' });
  send({ type: 'hello', play_id: cur.play_id, status: 'playing', position_s: position(cur) });
}

// --- state machine: idle -> loading -> playing -> ended | idle ---
function play(m) {
  halt(true);
  const c = cur = { play_id: m.play_id, source: m.source, source_id: m.source_id, gain_db: m.gain_db, start_s: m.start_s || 0, status: 'loading', pos: m.start_s || 0, dur: 0, title: '', author: '' };
  $('idle-msg').textContent = _('Chargement…');
  const run = { yt: ytPlay, sc: scPlay, nd: ndPlay }[m.source];
  if (!run) return fail(c, 'unsupported_source');
  run(c).catch(() => { /* API script blocked or offline: the server's start timeout recovers */ });
  // Autoplay with sound blocked (no user gesture yet): offer a click; one click unlocks the whole page session.
  setTimeout(() => { if (cur === c && c.status === 'loading') $('idle-start').hidden = false; }, 4000);
}

// Stop everything. keepCur: called from play() just before the new play is installed.
function halt(keepCur) {
  if (!keepCur) cur = null;
  try { yt?.stopVideo(); } catch { /* player not ready */ }
  ytHolder.hidden = true;
  scHolder.replaceChildren(); scHolder.hidden = true; sc = null;
  if (au) { const a = au; au = null; a.pause(); a.removeAttribute('src'); a.load(); } // au = null first: late events are ignored
  ndHolder.replaceChildren(); ndHolder.hidden = true;
  $('bar').hidden = true;
  $('idle').hidden = false;
  $('idle-start').hidden = true;
  if (!keepCur) { $('idle-msg').textContent = _("En attente d'un morceau"); $('idle-link').hidden = true; }
}

function started(c) {
  if (cur !== c || c.status !== 'loading') return;
  c.status = 'playing';
  $('idle').hidden = true;
  $('idle-start').hidden = true;
  $('bar').hidden = false;
  send({ type: 'started', play_id: c.play_id });
  drawBar();
}
function ended(c) {
  if (cur !== c || c.status !== 'playing') return;
  c.status = 'ended';
  send({ type: 'ended', play_id: c.play_id });
  halt(true); // idle screen until the next play; cur stays for hello(ended)
  $('idle-msg').textContent = _("En attente d'un morceau");
  checkVersion();
}
function fail(c, code) {
  if (cur !== c || c.status === 'ended') return;
  send({ type: 'failed', play_id: c.play_id, code });
  c.status = 'ended';
  halt(true);
  $('idle-msg').textContent = _("En attente d'un morceau");
  checkVersion();
}
function position(c) {
  if (c.source === 'nd') { if (au) c.pos = au.currentTime; }
  else if (c.source === 'yt') { try { const t = yt.getCurrentTime(); if (Number.isFinite(t)) c.pos = t; } catch { /* not ready */ } }
  return c.pos;
}

// --- YouTube IFrame API ---
function ytApi() {
  return (ytLoading ??= new Promise((res, rej) => {
    window.onYouTubeIframeAPIReady = res;
    loadScript('https://www.youtube.com/iframe_api').catch((e) => { ytLoading = null; rej(e); });
  }));
}
async function ytPlay(c) {
  await ytApi();
  if (!yt) {
    const target = document.createElement('div');
    ytHolder.replaceChildren(target);
    yt = await new Promise((res) => new YT.Player(target, {
      width: '100%', height: '100%', host: 'https://www.youtube.com',
      playerVars: { autoplay: 1, controls: 0, disablekb: 1, fs: 0, rel: 0, modestbranding: 1, iv_load_policy: 3, playsinline: 1, origin: location.origin },
      events: { onReady: (e) => res(e.target), onStateChange: ytState, onError: (e) => cur?.source === 'yt' && fail(cur, YT_ERRORS.includes(e.data) ? e.data : 5) },
    }));
  }
  if (cur !== c) return;
  ytHolder.hidden = false;
  yt.loadVideoById({ videoId: c.source_id, startSeconds: c.start_s });
}
function ytState(e) {
  const c = cur;
  if (!c || c.source !== 'yt') return;
  if (e.data === YT.PlayerState.PLAYING) {
    const d = yt.getVideoData?.() || {};
    c.title = d.title || c.title; c.author = d.author || c.author; c.dur = yt.getDuration() || c.dur;
    started(c); drawBar();
  } else if (e.data === YT.PlayerState.ENDED) ended(c);
}

// --- SoundCloud Widget API ---
async function scPlay(c) {
  await loadScript('https://w.soundcloud.com/player/api.js');
  if (cur !== c) return;
  const q = new URLSearchParams({ url: 'https://api.soundcloud.com/tracks/' + c.source_id, auto_play: 'true', visual: 'true', hide_related: 'true',
    show_comments: 'false', show_reposts: 'false', buying: 'false', sharing: 'false', download: 'false', show_teaser: 'false' });
  const f = document.createElement('iframe');
  f.allow = 'autoplay; encrypted-media'; f.title = 'SoundCloud';
  f.src = 'https://w.soundcloud.com/player/?' + q;
  scHolder.replaceChildren(f); scHolder.hidden = false;
  const w = sc = SC.Widget(f), E = SC.Widget.Events;
  const live = () => cur === c && sc === w;
  w.bind(E.READY, () => {
    if (!live()) return;
    w.getCurrentSound((s) => { if (live() && s) { c.title = s.title || ''; c.author = s.user?.username || ''; c.dur = (s.duration || 0) / 1000; drawBar(); } });
    w.play();
  });
  w.bind(E.PLAY, () => {
    if (!live()) return;
    if (c.start_s > 0 && !c.seeked) { c.seeked = true; w.seekTo(c.start_s * 1000); }
    started(c);
  });
  w.bind(E.PLAY_PROGRESS, (e) => { if (live()) c.pos = e.currentPosition / 1000; });
  w.bind(E.FINISH, () => live() && ended(c));
  w.bind(E.ERROR, () => live() && fail(c, 'sc_error'));
}

// --- Navidrome: a plain <audio> on the same-origin stream, no controls ---
const ND = { img: null, title: null, by: null };
function ndPlay(c) {
  const a = au = new Audio(), live = () => cur === c && au === a;
  const cover = Object.assign(document.createElement('img'), { alt: '', hidden: true });
  ND.img = cover; ND.title = Object.assign(document.createElement('p'), { className: 'kiosk__cover-title' });
  ND.by = Object.assign(document.createElement('p'), { className: 'kiosk__cover-by' });
  ndHolder.replaceChildren(cover, ND.title, ND.by); ndHolder.hidden = false;
  // Loudness: only Navidrome carries gain_db (<= 0). A new Audio starts at volume 1, so nothing to reset.
  a.volume = Number.isFinite(c.gain_db) ? Math.min(1, Math.pow(10, c.gain_db / 20)) : 1;
  a.controls = false; a.preload = 'auto';
  a.addEventListener('loadedmetadata', () => {
    if (!live()) return;
    if (Number.isFinite(a.duration)) c.dur = a.duration;
    if (c.start_s > 0) a.currentTime = c.start_s;
  }, { once: true });
  a.addEventListener('playing', () => live() && started(c));
  a.addEventListener('ended', () => live() && ended(c));
  a.addEventListener('error', () => live() && fail(c, 'nd_error'));
  a.src = '/api/nd/stream/' + encodeURIComponent(c.source_id);
  return a.play(); // a rejection (autoplay blocked) lands in play()'s catch; the "Activer le son" button retries
}
// The audio element has no tags: cover, title and uploader come from the room state.
function drawNd(c, n) {
  const t = n?.track;
  if (!t) return;
  c.title = t.title; c.author = t.uploader;
  if (!(c.dur > 0)) c.dur = t.duration_s || 0;
  const src = /^\/api\/nd\/cover\//.test(t.thumbnail_url || '') ? t.thumbnail_url : '';
  if (src && ND.img.getAttribute('src') !== src) ND.img.src = src;
  ND.img.hidden = !src;
  if (ND.title.textContent !== t.title) ND.title.textContent = t.title;
  if (ND.by.textContent !== t.uploader) ND.by.textContent = t.uploader;
}

// --- bar and progress ---
function drawBar() {
  const c = cur;
  if (!c || c.status !== 'playing') return;
  const n = room?.now?.play_id === c.play_id ? room.now : null;
  if (c.source === 'nd') drawNd(c, n);
  const t = $('bar-title');
  t.replaceChildren(
    ...(n ? [Object.assign(document.createElement('strong'), { textContent: n.owner.name + ' · ' })] : []),
    srcTag(c.source), c.title || _('Lecture en cours'),
    ...(c.author ? [Object.assign(document.createElement('span'), { textContent: c.author })] : []));
  const next = room?.rotation?.[0]?.name;
  $('bar-next').hidden = !next;
  $('bar-next').replaceChildren(...(next ? [_('Ensuite : '), Object.assign(document.createElement('strong'), { textContent: next })] : []));
  const p = position(c);
  $('bar-fill').style.width = (c.dur > 0 ? Math.min(100, (p / c.dur) * 100) : 0).toFixed(2) + '%';
}
setInterval(drawBar, 500);
setInterval(() => { if (cur?.status === 'playing') send({ type: 'progress', play_id: cur.play_id, position_s: position(cur) }); }, 5000);
$('idle-start').addEventListener('click', () => {
  $('idle-start').hidden = true;
  if (!cur || cur.status !== 'loading') return;
  try { if (cur.source === 'yt') yt?.playVideo(); else if (cur.source === 'nd') au?.play().catch(() => {}); else sc?.play(); } catch { /* player not ready: the next play autoplays now that the page has a gesture */ }
});

// --- karaoke: the room turned it on (state.room.karaoke) and the track has synced lyrics ---
let kar = { play: null, lines: null, cur: -2 };
function drawKaraoke() {
  const c = cur, n = room?.now;
  const on = !!room?.room?.karaoke && c?.status === 'playing' && n?.play_id === c.play_id;
  if (on && kar.play !== c.play_id) {
    const k = kar = { play: c.play_id, lines: null, cur: -2 };
    lyricsFor(n.track).then((l) => { if (kar === k) k.lines = l?.synced || null; });
  }
  const lines = on ? kar.lines : null;
  $('karaoke').hidden = !lines;
  if (!lines) return;
  const i = lineAt(lines, position(c) + 0.3);
  if (i === kar.cur) return;
  kar.cur = i;
  const text = (j) => (j >= 0 && lines[j] ? lines[j].text || '♪' : '');
  $('karaoke-prev').textContent = text(i - 1);
  $('karaoke-cur').textContent = i < 0 ? '♪' : text(i);
  $('karaoke-next').textContent = text(i + 1);
}
setInterval(drawKaraoke, 200);
