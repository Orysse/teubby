// The room's leaderboard of the month and my achievements (GET /api/achievements).
import { h, fill } from './ui.js';
import { _, locale } from './i18n.js';

const $ = (id) => document.getElementById(id);

// Returns a function to call with the current play id: scores only change when a track ends.
export function initBoard(slug, enabled) {
  let shown = null;
  return async (playId) => {
    if (!enabled || playId === shown) return;
    shown = playId;
    const res = await fetch(`/api/achievements?room=${encodeURIComponent(slug)}`, { credentials: 'same-origin', cache: 'no-store' }).catch(() => null);
    const data = res?.ok ? await res.json().catch(() => null) : null;
    if (!data || playId !== shown) return; // failed (keep what is shown) or outdated
    $('board').hidden = false;
    $('board-empty').hidden = data.leaderboard.length > 0;
    fill($('board-list'), data.leaderboard.map((s, i) => h('li', { class: s.me ? 'is-me' : null },
      h('span', { class: 'rotation__rank', text: String(i + 1) }),
      h('span', { class: 'rotation__name', text: s.name }, h('span', { class: 'panel__meta', text: ' ' + _('niv. {level}', s) })),
      h('span', { class: 'rotation__len', text: _('joués : {played}, virés : {voted}', s) }))));
    const l = data.level;
    $('level-title').textContent = _('Niveau {level} : {title}', { level: l.level, title: _(l.title) });
    $('level-xp').textContent = `${l.xp} / ${l.next} XP`;
    $('level-bar').max = l.next - l.from;
    $('level-bar').value = l.xp - l.from;
    $('achievements-meta').textContent = `${data.achievements.filter((a) => a.unlocked_at).length} / ${data.achievements.length}`;
    fill($('achievements'), data.achievements.toSorted((a, b) => b.unlocked_at - a.unlocked_at).map((a) => h('li', { class: a.unlocked_at ? null : 'is-locked' },
      h('p', { class: 'achievements__title', text: _(a.title) }),
      h('p', { text: _(a.description) }),
      a.unlocked_at ? h('p', { class: 'changelog__meta', text: _('Débloqué le {date}', { date: new Date(a.unlocked_at * 1000).toLocaleDateString(locale) }) }) : null)));
  };
}
