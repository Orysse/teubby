// DOM helpers shared by the client and admin pages: text only, never innerHTML.
// Expects #toasts and the #confirm dialog (#confirm-title, #confirm-text, #confirm-ok) in the page.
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

export const plural = (n, one, many) => `${n} ${n > 1 ? many : one}`;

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

// GET /api/session. On 401 (or a player session) goes to /login and never resolves, so no WebSocket opens
// while the browser navigates away. 503 or network error: resolves null, the WebSocket reports the problem.
export async function loadSession() {
  const res = await fetch('/api/session', { credentials: 'same-origin', cache: 'no-store' }).catch(() => null);
  const me = res?.ok ? await res.json().catch(() => null) : null;
  if (res?.status === 401 || (me && me.kind !== 'user')) {
    location.replace('/login');
    await new Promise(() => {});
  }
  return me;
}
