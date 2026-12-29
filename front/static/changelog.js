// The public changelog: what users notice, newest first. Add an entry here when you bump VERSION.
import { h } from './ui.js';
import { lang, locale } from './i18n.js';

const ENTRIES = [
  { version: '0.16.0', date: '2026-12-29',
    fr: ['Les paroles du morceau en cours, synchronisées quand c’est possible : bouton « Paroles ».', 'Mode karaoké : les paroles défilent en grand sur l’écran de la salle.'],
    en: ['Lyrics of the current track, synced when available: the “Lyrics” button.', 'Karaoke mode: the lyrics scroll in large type on the room screen.'] },
  { version: '0.15.0', date: '2026-12-24',
    fr: ['Des niveaux : 10 XP par morceau joué en entier, 50 par succès. Les morceaux déjà joués comptent.', '20 nouveaux succès, dont un à débloquer avant le 26 décembre.', 'Teubby se met aux couleurs de Noël tout le mois de décembre.'],
    en: ['Levels: 10 XP per track played to the end, 50 per achievement. Tracks you already played count.', '20 new achievements, including one to unlock before 26 December.', 'Teubby dresses up for Christmas throughout December.'] },
  { version: '0.14.0', date: '2026-12-24',
    fr: ['Des succès à débloquer, annoncés à toute la salle.', 'Le classement du mois de chaque salle : morceaux joués en entier, moins ceux virés par le vote.', 'Cette page.'],
    en: ['Achievements to unlock, announced to the whole room.', 'A monthly leaderboard for each room: tracks played to the end, minus those voted out.', 'This page.'] },
  { version: '0.13.0', date: '2026-12-21',
    fr: ['La recherche Navidrome propose aussi des albums, à importer d’un clic dans un dossier.', 'Les liens d’albums et de playlists Navidrome s’importent comme les autres.'],
    en: ['Navidrome search also lists albums, imported into a folder in one click.', 'Navidrome album and playlist links import like the others.'] },
  { version: '0.12.0', date: '2026-12-21', by: 'bobthehuge',
    fr: ['Une playlist active : quand ta file est vide, ton tour joue la suite d’un de tes dossiers.', 'Ta file se mélange, se vide et accepte 500 morceaux.', 'L’interface existe en anglais.', 'Un double clic sur « Voter pour passer » ne saute plus ton propre morceau.'],
    en: ['Active playlist: when your queue is empty, your turn plays the next track of one of your folders.', 'Shuffle or clear your queue, now up to 500 tracks.', 'The interface is available in English.', 'Double-clicking the vote button no longer skips your own track.'] },
  { version: '0.11.0', date: '2026-12-15',
    fr: ['Ta file se réordonne par glisser-déposer.', 'Les gestionnaires peuvent changer l’ordre de passage.', 'Import des mix YouTube.'],
    en: ['Reorder your queue by drag and drop.', 'Managers can change the order of turns.', 'YouTube mixes can be imported.'] },
  { version: '0.8.0', date: '2026-12-10',
    fr: ['Plusieurs salles, chacune avec sa file, son lecteur, ses membres et ses liens d’invitation.'],
    en: ['Several rooms, each with its own queue, player, members and invitation links.'] },
  { version: '0.7.0', date: '2026-12-10',
    fr: ['Des comptes locaux, créés depuis un lien d’invitation.'],
    en: ['Local accounts, created from an invitation link.'] },
  { version: '0.6.0', date: '2026-12-10',
    fr: ['Connecte ton compte Spotify pour importer tes playlists privées.', 'Le volume des morceaux Navidrome est égalisé.'],
    en: ['Connect your Spotify account to import your private playlists.', 'Navidrome tracks play at an even volume.'] },
  { version: '0.5.0', date: '2026-12-10',
    fr: ['Import de playlists YouTube, Deezer et Spotify.'],
    en: ['Import playlists from YouTube, Deezer and Spotify.'] },
  { version: '0.4.0', date: '2026-12-09',
    fr: ['Recherche intégrée sur YouTube, SoundCloud et Navidrome.'],
    en: ['Built-in search on YouTube, SoundCloud and Navidrome.'] },
  { version: '0.3.0', date: '2026-12-09',
    fr: ['Des dossiers pour garder des morceaux, et la liste des prochains passages.'],
    en: ['Folders to keep tracks for later, and a list of what plays next.'] },
  { version: '0.1.0', date: '2026-12-09',
    fr: ['Première version : chacun sa file, chacun son tour, et un vote pour passer.'],
    en: ['First version: a queue each, turns for everyone, and a vote to skip.'] },
];

const day = (d) => new Date(d + 'T12:00:00').toLocaleDateString(locale, { day: 'numeric', month: 'long', year: 'numeric' });

document.getElementById('changelog').append(...ENTRIES.map((e) => h('section', { class: 'changelog__entry' },
  h('h2', { text: e.version }),
  h('p', { class: 'changelog__meta' }, h('time', { datetime: e.date, text: day(e.date) }), e.by ? ` · ${e.by}` : null),
  h('ul', {}, ...e[lang].map((text) => h('li', { text }))))));
