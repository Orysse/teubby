// Player login: fetch the pre-login CSRF token (the back also sets it as a cookie) and enable the form.
import './i18n.js'; // translates the page

const form = document.querySelector('.login__form');
const res = await fetch('/api/prelogin', { credentials: 'same-origin', cache: 'no-store' }).catch(() => null);
const body = res?.ok ? await res.json().catch(() => null) : null;
if (body?.csrf) {
  form.elements.csrf.value = body.csrf;
  form.querySelector('button[type="submit"]').disabled = false;
}
