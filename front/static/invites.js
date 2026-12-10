// "Invitations" and "Comptes locaux" sections over the client WebSocket. Used by /admin (invite.*, account.*)
// and by /r/<slug>/manage (room_invite.*, no accounts): `kind` is the command prefix.
import { fill, FEATURE_DISABLED } from './ui.js';

const $ = (id) => document.getElementById(id);
const ERRORS = { feature_disabled: FEATURE_DISABLED, bad_request: 'Valeurs refusées par le serveur : vérifie la durée et le nombre d’utilisations.', forbidden: 'Action non autorisée.', room_not_found: 'Salle introuvable.' };

// expires_at / created_at may be RFC 3339 or Unix seconds.
export const when = (v, time) => {
  const d = new Date(typeof v === 'number' ? v * 1000 : Date.parse(v));
  return Number.isNaN(d.getTime()) ? '?' : d.toLocaleString('fr-FR', time ? { dateStyle: 'medium', timeStyle: 'short' } : { dateStyle: 'medium' });
};
const isPast = (v) => (typeof v === 'number' ? v * 1000 : Date.parse(v)) < Date.now();

export function initInvites({ h, send, toast, confirmDialog, kind = 'invite', accounts = true, list = true }) {
  let listReq = null, accReq = null, createReq = null, seq = 0;
  const rid = () => 'i' + ++seq;

  function refresh() {
    if (list) { listReq = rid(); send({ type: `${kind}.list`, request_id: listReq }); }
    if (accounts) { accReq = rid(); send({ type: 'account.list', request_id: accReq }); }
  }

  const setCreateError = (t) => { $('inv-error').textContent = t || ''; $('inv-error').hidden = !t; };
  $('invite-form').addEventListener('submit', (ev) => {
    ev.preventDefault();
    const days = Number($('inv-days').value), maxRaw = $('inv-max').value.trim(), max = maxRaw === '' ? null : Number(maxRaw);
    if (!Number.isInteger(days) || days < 1) { setCreateError('La durée doit être d’au moins 1 jour.'); $('inv-days').focus(); return; }
    if (max !== null && (!Number.isInteger(max) || max < 1)) { setCreateError('Le nombre d’utilisations doit être un entier positif, ou vide pour illimité.'); $('inv-max').focus(); return; }
    setCreateError('');
    createReq = rid();
    const msg = { type: `${kind}.create`, request_id: createReq, days, max_uses: max, note: $('inv-note').value.trim() };
    const room = $('inv-room')?.value; // admin page: optional room the invite also joins
    if (room) msg.room = room;
    if (!send(msg)) { createReq = null; return; }
    $('inv-create').disabled = true;
  });

  $('inv-copy').addEventListener('click', async () => {
    const b = $('inv-copy');
    try { await navigator.clipboard.writeText($('inv-url').value); b.textContent = 'Copié'; setTimeout(() => { b.textContent = 'Copier'; }, 2000); }
    catch { $('inv-url').select(); toast('Copie impossible : le lien est sélectionné, copie-le à la main.', 'warn'); }
  });

  function renderInvites(list) {
    $('inv-empty').hidden = list.length > 0;
    fill($('inv-list'), list.map((i) => {
      const status = i.revoked ? 'Révoqué' : isPast(i.expires_at) ? 'Expiré' : (i.max_uses != null && i.uses >= i.max_uses) ? 'Épuisé' : null;
      const uses = i.max_uses == null ? `${i.uses} utilisation${i.uses > 1 ? 's' : ''}` : `${i.uses}/${i.max_uses} utilisations`;
      return h('li', { class: 'inv__row' },
        h('div', { class: 'inv__main' },
          h('p', { class: 'inv__title' }, i.note || 'Sans note', status ? h('span', { class: 'inv__status', text: status }) : null),
          h('p', { class: 'inv__meta', text: `${uses} · expire le ${when(i.expires_at, true)} · créé par ${i.created_by_name} le ${when(i.created_at)}${i.room_name || i.room ? ` · salle : ${i.room_name || i.room}` : ''}` })),
        i.revoked ? null : h('button', {
          type: 'button', class: 'btn btn--small btn--quiet btn--danger', text: 'Révoquer', 'aria-label': `Révoquer le lien ${i.note || 'sans note'}`,
          onclick: () => { send({ type: `${kind}.revoke`, id: i.id }); toast('Lien révoqué.'); refresh(); },
        }));
    }));
  }

  function renderAccounts(list) {
    $('acc-empty').hidden = list.length > 0;
    fill($('acc-list'), list.map((a) => h('li', { class: 'inv__row' },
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
    refresh,
    // Returns true when the message was ours.
    handle(m) {
      if (m.type === `${kind}_created` && m.request_id === createReq) {
        createReq = null; $('inv-create').disabled = false;
        $('inv-url').value = new URL(m.url, location.origin).href; $('inv-new').hidden = false; $('inv-copy').textContent = 'Copier'; $('inv-copy').focus();
        $('invite-form').reset(); $('inv-days').value = '7';
        refresh();
      } else if (m.type === `${kind}s` && m.request_id === listReq) renderInvites(m.invites || []);
      else if (accounts && m.type === 'accounts' && m.request_id === accReq) renderAccounts(m.accounts || []);
      else if (m.type === 'error' && m.request_id && m.request_id === createReq) {
        createReq = null; $('inv-create').disabled = false; setCreateError(ERRORS[m.code] || m.message || 'Création impossible.');
      } else return false;
      return true;
    },
  };
}
