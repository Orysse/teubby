// DOM helpers shared by the client and admin pages: text only, never innerHTML.
// Expects #toasts and the #confirm dialog (#confirm-title, #confirm-text, #confirm-ok) in the page.
import { _, lang } from './i18n.js';

const $ = (id) => document.getElementById(id);

export function h(tag, props = {}, ...kids) {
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

// Replace a container's children and keep keyboard focus on the same logical control (data-focus);
// if that control is gone, a focusable container (tabindex="-1") takes the focus.
export function fill(container, nodes) {
  const had = container.contains(document.activeElement);
  const key = had ? document.activeElement.dataset?.focus : null;
  container.replaceChildren(...nodes);
  if (key) container.querySelector(`[data-focus="${CSS.escape(key)}"]`)?.focus();
  if (had && !container.contains(document.activeElement)) container.focus();
}

// one and many are French words, translated; 0 is singular in French, plural in English.
export const plural = (n, one, many) => `${n} ${_((lang === 'en' ? n !== 1 : n > 1) ? many : one)}`;

export function toast(message, level = 'info') {
  if (!message) return;
  const t = h('p', { class: `toast toast--${['warn', 'error'].includes(level) ? level : 'info'}`, text: message });
  $('toasts').append(t);
  setTimeout(() => { t.classList.add('is-leaving'); setTimeout(() => t.remove(), 220); }, level === 'info' ? 6000 : 9000);
  while ($('toasts').children.length > 4) $('toasts').firstElementChild.remove();
}

export function confirmDialog(title, text, ok) {
  const d = $('confirm');
  d.returnValue = ''; // Escape keeps the previous value otherwise
  $('confirm-title').textContent = title;
  $('confirm-text').textContent = text;
  $('confirm-ok').textContent = ok;
  return new Promise((resolve) => {
    d.addEventListener('close', () => resolve(d.returnValue === 'ok'), { once: true });
    d.showModal();
  });
}

// nowGuard drops clicks on the skip and vote buttons right after the on-air track
// changed: they were aimed at the previous track. A double click on "Voter pour passer"
// that reaches the threshold would otherwise land its second click on the new
// owner's "Passer", which takes the same spot, and skip their track too.
export function nowGuard(ms = 800) {
  let playId, since = -Infinity;
  return {
    seen(now) {
      const id = now?.play_id ?? null;
      if (playId !== undefined && id !== playId) since = performance.now();
      playId = id;
    },
    settled: () => performance.now() - since >= ms,
  };
}

export const FEATURE_DISABLED = _('Fonction désactivée sur cette instance.');

// The server writes notices in French: translate them, keeping their dynamic part.
export function noticeText(m) {
  const text = String(m.message ?? '');
  if (m.code === 'track_failed') { // "<title> : <reason>"
    const i = text.lastIndexOf(' : ');
    if (i < 0) return _(text);
    const reason = text.slice(i + 3), code = /^lecture impossible \(code (.+)\), passé$/.exec(reason)?.[1];
    return _('{title} : {reason}', { title: text.slice(0, i), reason: code ? _('lecture impossible (code {code}), passé', { code }) : _(reason) });
  }
  if (m.code === 'folder_queued') { // "<n> morceau(x) ajouté(s) à ta file[ (file pleine)]"
    const r = /^(\d+) morceau\(x\) ajouté\(s\) à ta file( \(file pleine\))?$/.exec(text);
    if (r) return _('{n} morceau(x) ajouté(s) à ta file', { n: r[1] }) + (r[2] ? _(' (file pleine)') : '');
  }
  if (m.code === 'achievement') { // "<name> débloque « <title> »"
    const r = /^(.*) débloque « (.+) »$/.exec(text);
    if (r) return _('{name} débloque « {title} »', { name: r[1], title: _(r[2]) });
  }
  if (m.code === 'achievements') { // "<name> débloque <n> succès d'un coup"
    const r = /^(.*) débloque (\d+) succès d'un coup$/.exec(text);
    if (r) return _("{name} débloque {n} succès d'un coup", { name: r[1], n: r[2] });
  }
  if (m.code === 'level_up') { // "<name> passe niveau <n> : <title>"
    const r = /^(.*) passe niveau (\d+) : (.+)$/.exec(text);
    if (r) return _('{name} passe niveau {n} : {title}', { name: r[1], n: r[2], title: _(r[3]) });
  }
  return _(text);
}
export const toastNotice = (m) => toast(noticeText(m), m.level);

// Server feature flags from the session. A missing key (older back end, null session) means "enabled", rooms_mode "ui".
export const features = (session) => ({ local_accounts: true, account_invites: true, room_invites: true, achievements: true, rooms_mode: 'ui', spotify: true, navidrome: true, ...session?.features });

// GET /api/session. On 401 (or a player session) goes to /login and never resolves, so no WebSocket opens
// while the browser navigates away. 503 or network error: resolves null, the WebSocket reports the problem.
// `anonymous` (/login, /join, /join-room): never redirects; a 401 resolves its body ({error, features}, or {}),
// a player session resolves as is. Neither has kind "user".
export async function loadSession({ anonymous = false } = {}) {
  const res = await fetch('/api/session', { credentials: 'same-origin', cache: 'no-store' }).catch(() => null);
  const body = res && (res.ok || res.status === 401) ? await res.json().catch(() => null) : null;
  const me = res?.ok ? body : null;
  if (res?.status === 401 || (me && me.kind !== 'user')) {
    if (anonymous) return body ?? {};
    location.replace('/login');
    await new Promise(() => {});
  }
  return me;
}
