import { prelogin, post, setError } from './local_auth.js';

const $ = (id) => document.getElementById(id);
const form = $('join-form'), err = $('join-error'), btn = form.querySelector('button[type="submit"]');
const MIN_PW = 10;

// Keep the code in memory only: it must not stay in the address bar or the history.
let code = new URLSearchParams(location.search).get('code') || '';
history.replaceState(null, '', location.pathname);

const FIELD = { username_taken: 'username', invalid_username: 'username', invalid_display_name: 'display_name', weak_password: 'password' };
const MESSAGES = {
  username_taken: 'Cet identifiant est déjà pris.',
  invalid_username: "L'identifiant doit faire 3 à 32 caractères : lettres minuscules, chiffres, . _ -",
  invalid_display_name: 'Le nom affiché est vide ou trop long.',
  weak_password: `Mot de passe trop faible : ${MIN_PW} caractères minimum.`,
  rate_limited: 'Trop de tentatives. Réessaie dans quelques minutes.',
};

function showInvalid() {
  $('join-status').hidden = true; form.hidden = true; $('join-invalid').hidden = false;
}

// --- 1. validate the link (retryable: a reload would lose the code) ---
let csrf = null;
async function check() {
  $('join-retry').hidden = true;
  $('join-status').textContent = 'Vérification du lien…'; $('join-status').hidden = false;
  const res = code ? await fetch('/auth/local/invite?code=' + encodeURIComponent(code), { credentials: 'same-origin', cache: 'no-store' }).catch(() => null) : null;
  const body = res ? await res.json().catch(() => null) : null;
  if (res?.ok && body?.valid) {
    $('join-status').hidden = true; form.hidden = false; $('j-username').focus();
    csrf = await prelogin();
  } else if (code && (!res || ![400, 404].includes(res.status))) {
    $('join-status').textContent = 'Impossible de vérifier le lien pour le moment.';
    $('join-retry').hidden = false;
  } else showInvalid();
}
$('join-retry').addEventListener('click', check);
await check();

// --- 2. live hints ---
const pw = $('j-password');
pw.addEventListener('input', () => {
  const n = [...pw.value].length;
  $('j-password-hint').textContent = n >= MIN_PW ? `${n} caractères, c'est bon.` : `${n} sur ${MIN_PW} caractères minimum.`;
});
$('j-username').addEventListener('input', (ev) => { // be forgiving with capitals typed on a phone
  ev.target.value = ev.target.value.toLowerCase();
});

// --- 3. submit ---
function fail(text, field) {
  for (const el of form.elements) el.removeAttribute?.('aria-invalid');
  const el = { username: $('j-username'), display_name: $('j-display'), password: pw, confirm: $('j-confirm') }[field];
  if (el) { el.setAttribute('aria-invalid', 'true'); el.focus(); }
  setError(err, text);
}
form.addEventListener('submit', async (ev) => {
  ev.preventDefault();
  const username = $('j-username').value.trim(), display_name = $('j-display').value.trim(), password = pw.value;
  if (!/^[a-z0-9._-]{3,32}$/.test(username)) return fail(MESSAGES.invalid_username, 'username');
  if (!display_name) return fail(MESSAGES.invalid_display_name, 'display_name');
  if ([...password].length < MIN_PW) return fail(MESSAGES.weak_password, 'password');
  if (password !== $('j-confirm').value) return fail('Les deux mots de passe ne sont pas identiques.', 'confirm');
  fail('', null);
  btn.disabled = true; form.setAttribute('aria-busy', 'true');
  csrf ||= await prelogin();
  const { status, body } = await post('/auth/local/register', { code, username, display_name, password }, csrf);
  if (status === 201) { location.replace('/'); return; }
  const c = body?.error;
  if (c === 'invalid_invite') showInvalid();
  else fail(MESSAGES[c] || (status === 503 ? 'Le serveur est occupé. Réessaie dans un instant.' : 'Création impossible. Réessaie.'), FIELD[c]);
  csrf = await prelogin();
  btn.disabled = false; form.removeAttribute('aria-busy');
});
