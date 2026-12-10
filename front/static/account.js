// Local-account features of the client page: change password (local users) and the admin
// "Invitations" section (invite links and local accounts over the admin WS commands).
const $ = (id) => document.getElementById(id);
const MIN_PW = 10;

const PW_ERRORS = {
  401: 'Mot de passe actuel incorrect.',
  400: `Nouveau mot de passe trop faible : ${MIN_PW} caractères minimum.`,
  429: 'Trop de tentatives. Réessaie dans quelques minutes.',
  503: 'Le serveur est occupé. Réessaie dans un instant.',
};
const ERRORS = { bad_request: 'Valeurs refusées par le serveur : vérifie la durée et le nombre d’utilisations.', forbidden: 'Réservé aux admins.' };

// expires_at / created_at may be RFC 3339 or Unix seconds.
const when = (v, time) => {
  const d = new Date(typeof v === 'number' ? v * 1000 : Date.parse(v));
  return Number.isNaN(d.getTime()) ? '?' : d.toLocaleString('fr-FR', time ? { dateStyle: 'medium', timeStyle: 'short' } : { dateStyle: 'medium' });
};
const isPast = (v) => (typeof v === 'number' ? v * 1000 : Date.parse(v)) < Date.now();

export function initAccount({ h, send, toast, confirmDialog, csrf, local }) {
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
    if (!cur.value) return pwErr('Renseigne ton mot de passe actuel.', cur);
    if ([...nw.value].length < MIN_PW) return pwErr(PW_ERRORS[400], nw);
    if (nw.value !== conf.value) return pwErr('Les deux nouveaux mots de passe ne sont pas identiques.', conf);
    pwErr(''); $('pw-ok').disabled = true;
    const res = await fetch('/auth/local/password', {
      method: 'POST', credentials: 'same-origin', cache: 'no-store',
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf || '' },
      body: JSON.stringify({ current_password: cur.value, new_password: nw.value }),
    }).catch(() => null);
    $('pw-ok').disabled = false;
    if (res?.status === 204) { form.reset(); dlg.close(); toast('Mot de passe modifié.'); return; }
    pwErr(PW_ERRORS[res?.status] || 'Changement impossible. Réessaie.', res?.status === 401 ? cur : res?.status === 400 ? nw : null);
  });
  $('pw-new').addEventListener('input', (ev) => {
    const n = [...ev.target.value].length;
    $('pw-hint').textContent = n >= MIN_PW ? `${n} caractères, c'est bon.` : `${n} sur ${MIN_PW} caractères minimum.`;
  });

  // --- admin: invitations and local accounts ---
  const details = $('invites-details');
  let listReq = null, accReq = null, createReq = null, seq = 0;
  const rid = () => 'i' + ++seq;

  // Replace a list's rows; if the focused control disappeared, park focus on the list.
  function fillList(ul, nodes) {
    const had = ul.contains(document.activeElement);
    ul.replaceChildren(...nodes);
    if (had && !ul.contains(document.activeElement)) ul.focus();
  }

  function refresh() {
    listReq = rid(); accReq = rid();
    send({ type: 'invite.list', request_id: listReq });
    send({ type: 'account.list', request_id: accReq });
  }
  details.addEventListener('toggle', () => { if (details.open) refresh(); else $('inv-new').hidden = true; });

  const setCreateError = (t) => { $('inv-error').textContent = t || ''; $('inv-error').hidden = !t; };
  $('invite-form').addEventListener('submit', (ev) => {
    ev.preventDefault();
    const days = Number($('inv-days').value), maxRaw = $('inv-max').value.trim(), max = maxRaw === '' ? null : Number(maxRaw);
    if (!Number.isInteger(days) || days < 1) { setCreateError('La durée doit être d’au moins 1 jour.'); $('inv-days').focus(); return; }
    if (max !== null && (!Number.isInteger(max) || max < 1)) { setCreateError('Le nombre d’utilisations doit être un entier positif, ou vide pour illimité.'); $('inv-max').focus(); return; }
    setCreateError('');
    createReq = rid();
    if (!send({ type: 'invite.create', request_id: createReq, days, max_uses: max, note: $('inv-note').value.trim() })) { createReq = null; return; }
    $('inv-create').disabled = true;
  });

  $('inv-copy').addEventListener('click', async () => {
    const b = $('inv-copy');
    try { await navigator.clipboard.writeText($('inv-url').value); b.textContent = 'Copié'; setTimeout(() => { b.textContent = 'Copier'; }, 2000); }
    catch { $('inv-url').select(); toast('Copie impossible : le lien est sélectionné, copie-le à la main.', 'warn'); }
  });

  function renderInvites(list) {
    $('inv-empty').hidden = list.length > 0;
    fillList($('inv-list'), list.map((i) => {
      const status = i.revoked ? 'Révoqué' : isPast(i.expires_at) ? 'Expiré' : (i.max_uses != null && i.uses >= i.max_uses) ? 'Épuisé' : null;
      const uses = i.max_uses == null ? `${i.uses} utilisation${i.uses > 1 ? 's' : ''}` : `${i.uses}/${i.max_uses} utilisations`;
      const dead = i.revoked;
      return h('li', { class: 'inv__row' },
        h('div', { class: 'inv__main' },
          h('p', { class: 'inv__title' }, i.note || 'Sans note', status ? h('span', { class: 'inv__status', text: status }) : null),
          h('p', { class: 'inv__meta', text: `${uses} · expire le ${when(i.expires_at, true)} · créé par ${i.created_by_name} le ${when(i.created_at)}` })),
        dead ? null : h('button', {
          type: 'button', class: 'btn btn--small btn--quiet btn--danger', text: 'Révoquer', 'aria-label': `Révoquer le lien ${i.note || 'sans note'}`,
          onclick: () => { send({ type: 'invite.revoke', id: i.id }); toast('Lien révoqué.'); refresh(); },
        }));
    }));
  }

  function renderAccounts(list) {
    $('acc-empty').hidden = list.length > 0;
    fillList($('acc-list'), list.map((a) => h('li', { class: 'inv__row' },
      h('div', { class: 'inv__main' },
        h('p', { class: 'inv__title' }, a.display_name, h('span', { class: 'inv__user', text: a.username })),
        h('p', { class: 'inv__meta', text: `Créé le ${when(a.created_at)}${a.invite_note ? ` · invitation : ${a.invite_note}` : ''}` })),
      h('button', {
        type: 'button', class: 'btn btn--small btn--quiet btn--danger', text: 'Supprimer', 'aria-label': `Supprimer le compte de ${a.display_name}`,
        onclick: async () => {
          if (!await confirmDialog(`Supprimer le compte de ${a.display_name} ?`, 'Sa file d’attente et ses dossiers seront supprimés avec lui. Cette action est définitive.', 'Supprimer le compte')) return;
          send({ type: 'account.delete', sub: a.sub }); toast('Compte supprimé.'); refresh();
        },
      }))));
  }

  return {
    setAdmin(on) { $('admin-invites').hidden = !on; if (on && details.open) refresh(); },
    // Returns true when the message was ours.
    handle(m) {
      if (m.type === 'invite_created' && m.request_id === createReq) {
        createReq = null; $('inv-create').disabled = false;
        $('inv-url').value = m.url; $('inv-new').hidden = false; $('inv-copy').textContent = 'Copier'; $('inv-copy').focus();
        $('invite-form').reset(); $('inv-days').value = '7';
        refresh();
      } else if (m.type === 'invites' && m.request_id === listReq) renderInvites(m.invites || []);
      else if (m.type === 'accounts' && m.request_id === accReq) renderAccounts(m.accounts || []);
      else if (m.type === 'error' && m.request_id && m.request_id === createReq) {
        createReq = null; $('inv-create').disabled = false; setCreateError(ERRORS[m.code] || m.message || 'Création impossible.');
      } else return false;
      return true;
    },
  };
}
