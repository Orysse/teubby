import { prelogin, post, setError } from './local_auth.js';

const form = document.getElementById('login-form');
const err = document.getElementById('login-error');
const btn = form.querySelector('button[type="submit"]');
let csrf = await prelogin();

const MESSAGES = {
  401: 'Identifiant ou mot de passe incorrect.',
  429: 'Trop de tentatives. Réessaie dans quelques minutes.',
  503: 'Le serveur est occupé. Réessaie dans un instant.',
};

form.addEventListener('submit', async (ev) => {
  ev.preventDefault();
  const username = form.elements.username.value.trim(), password = form.elements.password.value;
  if (!username || !password) { setError(err, 'Renseigne ton identifiant et ton mot de passe.'); (username ? form.elements.password : form.elements.username).focus(); return; }
  setError(err, '');
  btn.disabled = true; form.setAttribute('aria-busy', 'true');
  csrf ||= await prelogin();
  const { status } = await post('/auth/local/login', { username, password }, csrf);
  if (status === 204) { location.replace('/'); return; }
  setError(err, MESSAGES[status] || 'Connexion impossible. Réessaie.');
  form.elements.password.value = '';
  form.elements.password.focus();
  csrf = await prelogin(); // the token may be single-use
  btn.disabled = false; form.removeAttribute('aria-busy');
});
