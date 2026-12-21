import { prelogin, post, setError } from './local_auth.js';
import { loadSession, features } from './ui.js';
import { _ } from './i18n.js';

const form = document.getElementById('login-form');
const err = document.getElementById('login-error');
const btn = form.querySelector('button[type="submit"]');
const local = features(await loadSession({ anonymous: true })).local_accounts; // off: OIDC button only
for (const e of [form, document.getElementById('login-or'), document.getElementById('login-note')]) e.hidden = !local;
{ // the server redirects here after an OIDC login refused by group policy
  const url = new URL(location.href);
  if (url.searchParams.get('error') === 'access_denied') document.getElementById('login-denied').hidden = false;
  if (url.searchParams.has('error')) { url.searchParams.delete('error'); history.replaceState(null, '', url); }
}
let csrf = local ? await prelogin() : null;

const MESSAGES = {
  401: _('Identifiant ou mot de passe incorrect.'),
  429: _('Trop de tentatives. Réessaie dans quelques minutes.'),
  503: _('Le serveur est occupé. Réessaie dans un instant.'),
};

form.addEventListener('submit', async (ev) => {
  ev.preventDefault();
  const username = form.elements.username.value.trim(), password = form.elements.password.value;
  if (!username || !password) { setError(err, _('Renseigne ton identifiant et ton mot de passe.')); (username ? form.elements.password : form.elements.username).focus(); return; }
  setError(err, '');
  btn.disabled = true; form.setAttribute('aria-busy', 'true');
  csrf ||= await prelogin();
  const { status } = await post('/auth/local/login', { username, password }, csrf);
  if (status === 204) { location.replace('/'); return; }
  setError(err, MESSAGES[status] || _('Connexion impossible. Réessaie.'));
  form.elements.password.value = '';
  form.elements.password.focus();
  csrf = await prelogin(); // the token may be single-use
  btn.disabled = false; form.removeAttribute('aria-busy');
});
