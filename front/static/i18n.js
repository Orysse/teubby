// Interface language: French (the source language) or English.
// Strings are written in French in the code and _() looks up their English
// translation by that text, gettext style: the French page needs no table and
// a missing entry falls back to French. {name} placeholders are filled from vars.
// Static HTML text is translated once, when this module loads.
const KEY = 'teubby.lang';
export const LANGS = { fr: 'Français', en: 'English' };

export const lang = (() => {
  try { const l = localStorage.getItem(KEY); if (Object.hasOwn(LANGS, l)) return l; } catch { /* private mode */ }
  return /^fr\b/i.test(navigator.language || '') ? 'fr' : 'en';
})();
export const locale = lang === 'en' ? 'en-GB' : 'fr-FR';

// The English table is only downloaded by English pages.
const EN = new Map(lang === 'en' ? Object.entries((await import('./i18n_en.js')).EN) : []);

export function _(fr, vars) {
  const s = EN.get(fr) ?? fr;
  return vars ? s.replace(/\{(\w+)\}/g, (m, k) => (k in vars ? String(vars[k]) : m)) : s;
}

export function setLang(l) {
  try { localStorage.setItem(KEY, l); } catch { /* private mode: this page only */ }
  location.reload();
}

const ATTRS = ['placeholder', 'aria-label', 'title', 'alt'];
// Translates the text nodes and labelling attributes under root, keeping the surrounding whitespace.
export function translatePage(root = document.body) {
  document.documentElement.lang = lang;
  if (lang === 'fr') return;
  document.title = _(document.title);
  const walk = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  for (let n = walk.nextNode(); n; n = walk.nextNode()) {
    const text = n.data.trim();
    if (text && EN.has(text)) n.data = n.data.replace(text, EN.get(text));
  }
  for (const el of root.querySelectorAll(ATTRS.map((a) => `[${a}]`).join(','))) {
    for (const a of ATTRS) {
      const v = el.getAttribute(a);
      if (v && EN.has(v)) el.setAttribute(a, EN.get(v));
    }
  }
}

// [data-lang-switch] buttons offer the other language, named in that language.
function initSwitches() {
  const other = lang === 'en' ? 'fr' : 'en';
  for (const b of document.querySelectorAll('[data-lang-switch]')) {
    b.textContent = LANGS[other];
    b.lang = other;
    b.addEventListener('click', () => setLang(other));
  }
}

translatePage();
initSwitches();
