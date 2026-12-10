// Shared by /login and /join: pre-login CSRF token and JSON POSTs under /auth/local/.
const PRELOGIN = '/api/prelogin?for=local'; // the one place to change if the back renames it

export async function prelogin() {
  const res = await fetch(PRELOGIN, { credentials: 'same-origin', cache: 'no-store' }).catch(() => null);
  const body = res?.ok ? await res.json().catch(() => null) : null;
  return body?.csrf || null;
}

// Resolves {status, body}; status 0 means the network failed.
export async function post(path, payload, csrf) {
  const res = await fetch(path, {
    method: 'POST', credentials: 'same-origin', cache: 'no-store',
    headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf || '' },
    body: JSON.stringify(payload),
  }).catch(() => null);
  if (!res) return { status: 0, body: null };
  return { status: res.status, body: await res.json().catch(() => null) };
}

export const setError = (el, text) => { el.textContent = text || ''; el.hidden = !text; };
