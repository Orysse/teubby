// Change password for local users (the only account feature of the client page).
import { _ } from './i18n.js';

const $ = (id) => document.getElementById(id);
const MIN_PW = 10;

const PW_ERRORS = {
  401: _('Mot de passe actuel incorrect.'),
  400: _('Nouveau mot de passe trop faible : {n} caractères minimum.', { n: MIN_PW }),
  429: _('Trop de tentatives. Réessaie dans quelques minutes.'),
  503: _('Le serveur est occupé. Réessaie dans un instant.'),
};

export function initAccount({ toast, csrf, local }) {
  // --- change password ---
  const dlg = $('pw-dialog'), form = $('pw-form'), perr = $('pw-error');
  $('btn-password').hidden = !local;
  const pwErr = (text, el) => {
    perr.textContent = text || ''; perr.hidden = !text;
    for (const i of form.querySelectorAll('input')) i.removeAttribute('aria-invalid');
    if (el) { el.setAttribute('aria-invalid', 'true'); el.focus(); }
  };
  $('btn-password').addEventListener('click', () => { form.reset(); pwErr(''); dlg.showModal(); });
  $('pw-cancel').addEventListener('click', () => dlg.close());
  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const cur = $('pw-current'), nw = $('pw-new'), conf = $('pw-confirm');
    if (!cur.value) return pwErr(_('Renseigne ton mot de passe actuel.'), cur);
    if ([...nw.value].length < MIN_PW) return pwErr(PW_ERRORS[400], nw);
    if (nw.value !== conf.value) return pwErr(_('Les deux nouveaux mots de passe ne sont pas identiques.'), conf);
    pwErr(''); $('pw-ok').disabled = true;
    const res = await fetch('/auth/local/password', {
      method: 'POST', credentials: 'same-origin', cache: 'no-store',
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf || '' },
      body: JSON.stringify({ current_password: cur.value, new_password: nw.value }),
    }).catch(() => null);
    $('pw-ok').disabled = false;
    if (res?.status === 204) { form.reset(); dlg.close(); toast(_('Mot de passe modifié.')); return; }
    pwErr(PW_ERRORS[res?.status] || _('Changement impossible. Réessaie.'), res?.status === 401 ? cur : res?.status === 400 ? nw : null);
  });
  $('pw-new').addEventListener('input', (ev) => {
    const n = [...ev.target.value].length;
    $('pw-hint').textContent = n >= MIN_PW ? _("{n} caractères, c'est bon.", { n }) : _('{n} sur {min} caractères minimum.', { n, min: MIN_PW });
  });
}
