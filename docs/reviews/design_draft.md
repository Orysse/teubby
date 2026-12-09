# Teubby : file équitable pour un watch together de bureau

*   **Author:** Abel Chartier
*   **Status:** Draft
*   **Date:** 2026-12-09

--------------------------------------------------------------------------------

## Overview

Teubby fait jouer, sur l'écran et les enceintes d'une salle de bureau, des morceaux et vidéos YouTube et SoundCloud que les gens présents ajoutent depuis leur téléphone ou leur ordinateur. Chaque personne a sa propre file. Le serveur prend un morceau dans la file de chaque personne, à tour de rôle, pour que personne ne monopolise la salle.

Le système a trois parties :

*   **Serveur (Go)**, derrière l'OIDC de l'entreprise. C'est la seule source de vérité pour les files, l'ordre de passage, les droits et les votes.
*   **Lecteur** : une page web ouverte en plein écran (navigateur en mode kiosque) sur le PC de la salle. Elle lit le morceau avec l'iframe officielle YouTube ou SoundCloud. C'est la seule sortie son de la salle.
*   **Client** : la même application web sur l'appareil de chaque personne. Elle sert à gérer sa file, voter et voir ce qui joue. Elle peut aussi afficher la vidéo en miroir, sans le son.

Public : une vingtaine de collègues de confiance, une salle. Le projet est maintenu par quelques personnes sur leur temps libre.

## The Problem

L'équipe utilise aujourd'hui pubby.club, un service de watch party. Trois problèmes :

1.  **La file n'est pas équitable.** pubby a une file commune. Celui qui ajoute dix morceaux d'un coup occupe la salle pendant 40 minutes. L'équipe veut que chacun passe à son tour.
2.  **Le front devient incohérent.** pubby fait jouer la vidéo dans chaque navigateur et essaie de les synchroniser. Les états divergent : un client affiche un morceau, un autre en affiche un autre, une commande semble ignorée.
3.  **Le lecteur de la salle plante.** Le PC branché aux enceintes fait tourner pubby dans un navigateur pendant des heures et finit par se bloquer ou décrocher.

Solution proposée : un serveur qui décide seul de l'ordre de passage, et **un seul lecteur qui sort le son**. Les autres appareils envoient des commandes et affichent l'état. Ils ne lisent jamais le son, donc il n'y a pas de synchro audio à maintenir. Le lecteur reste un navigateur, mais il n'a plus qu'un rôle : lire le morceau que le serveur lui donne et rendre compte. Il se recharge régulièrement pour éviter la dégradation sur la durée.

## Goals

*   **Tour de rôle vérifiable.** Le prochain morceau vient toujours de la personne suivante dans la rotation qui a une file non vide. Exemple de référence : A a 2 morceaux, B en a 1, C aucun. L'ordre joué est A1, B1, A2.
*   **Un état unique.** Tous les clients affichent le même morceau en cours et la même rotation, au plus quelques secondes après chaque changement.
*   **Le lecteur tient une journée sans intervention.** Le PC joue de 9 h à 19 h sans que personne ne le redémarre. Un plantage de l'onglet ou une coupure réseau se rattrape seul en moins d'une minute.
*   **Les échecs sont visibles.** Un morceau qui ne peut pas être lu (intégration interdite, vidéo supprimée) est marqué en échec. Son auteur voit la raison et la rotation avance. Personne ne fixe un écran figé.
*   **Contrôle par la salle.** Tout le monde peut voter pour passer le morceau en cours. Le propriétaire du morceau et les admins passent sans vote.
*   **Accès réservé.** Seules les personnes authentifiées par l'OIDC de l'entreprise accèdent au service. Le lecteur a sa propre identité, limitée à « recevoir un morceau et rendre compte ».
*   **Maintenance faible.** Un serveur Go en un seul binaire, une seule application web pour le lecteur et les clients, un seul fichier SQLite. Objectif : moins de 2 h de maintenance par mois une fois stabilisé.

## Non-Goals

*   **Plusieurs salles.** La v1 gère une salle. Le modèle de données ne l'interdit pas pour plus tard, mais rien n'est écrit pour.
*   **Collègues à distance avec le son synchronisé.** Le protocole transmet l'heure de départ de chaque morceau, ce qui permettra de l'ajouter plus tard. La v1 ne le fait pas.
*   **Son sur les appareils personnels.** Le miroir vidéo est toujours muet. Plusieurs sources de son dans la même pièce produisent de l'écho.
*   **Pondération par durée.** Le tour de rôle compte en morceaux, pas en minutes. La limite des 10 minutes reste une règle entre collègues, que le système ne bloque pas.
*   **Conserver la file après un départ.** Après 2-3 min de déconnexion, ou sur clic « je pars », la file est supprimée. Le morceau en cours va jusqu'au bout.
*   **Lecture hors iframe officielle.** Pas de lecture d'un flux extrait par `yt-dlp` ni de proxy vidéo. Une vidéo dont l'intégration est interdite est refusée ou marquée en échec.
*   **Contourner les pubs YouTube dans le code.** Le service n'intègre aucun mécanisme anti-pub. Ce que fait le navigateur du kiosque relève de l'exploitation (voir Open Questions).
*   **Réordonner sa file, historique, contrôle du volume, pause globale.** Reportés.
*   **Applications natives (mobile ou desktop).** Le client est une page web.

## Open Questions

*   **Transport client : WebSocket ou SSE ?** La règle de présence (« retiré après 2-3 min sans connexion ») a besoin d'une connexion persistante. Le WebSocket donne un canal dans les deux sens. Le SSE plus des requêtes HTTP est plus simple côté proxy, mais la présence se mesure alors sur le flux SSE. À trancher dans le Technical Plan.
*   **Base du seuil de vote.** Défaut du brief : les personnes présentes (connectées), avec un minimum de 2. Le ratio reste à fixer.
*   **Place d'un nouvel arrivant dans la rotation.** Défaut du brief : en fin du tour actuel.
*   **Admins.** Liste en config (`sub` ou e-mail) ou groupes OIDC ? On ne sait pas encore si le fournisseur de l'entreprise envoie les groupes.
*   **Pubs dans le kiosque.** Accepter les pubs YouTube, ou installer un bloqueur dans le navigateur du lecteur ? Ce n'est pas une décision de code, mais elle change l'expérience et la détection de fin de morceau.
*   **Recherche.** `yt-dlp ytsearch` côté serveur (sans quota, plus fragile) ou API YouTube Data (environ 100 recherches par jour). SoundCloud n'a plus d'API publique ouverte aux nouvelles applications.
*   **Existant non vérifié.** Raveberry, CyTube et SyncTube n'ont pas été évalués. CyTube et SyncTube sont des watch parties auto-hébergeables qui jouent déjà via iframes. Il faut vérifier si un mode tour de rôle y est envisageable avant de tout écrire.
*   **Intervalle de rechargement du lecteur.** Combien d'heures avant que l'onglet se dégrade sur ce PC ? À mesurer.

## Critical User Journeys (CUJs)

### CUJ 1 : ajouter un morceau et attendre son tour

*   **Given** : Alice est connectée via l'OIDC. Bob et Chloé ont chacun 2 morceaux en file. Le morceau en cours est à Bob.
*   **When** : Alice colle un lien YouTube.
*   **Then** : le serveur valide le lien et affiche titre et durée. Alice entre dans la rotation en fin de tour : elle passe après Chloé. Son écran affiche « dans 2 tours ». Son morceau joue sur l'écran de la salle quand son tour vient.

### CUJ 2 : passer un morceau par vote

*   **Given** : 8 personnes présentes. Le morceau en cours appartient à David.
*   **When** : 4 personnes autres que David votent pour passer.
*   **Then** : seuil `max(2, ceil(0,5 × 7)) = 4` atteint. Le lecteur reçoit `stop`, le morceau suivant de la rotation démarre, et les votes repartent à zéro.

### CUJ 3 : quelqu'un s'en va

*   **Given** : Emma a 3 morceaux en file, et le morceau en cours est à elle.
*   **When** : elle ferme son portable et ne revient pas.
*   **Then** : après 150 s sans connexion, elle sort de la rotation et ses 3 morceaux sont supprimés. Le morceau en cours va jusqu'au bout. Si elle revient, elle voit « ta file a été vidée ».

### CUJ 4 : le lecteur décroche

*   **Given** : un morceau joue. Le Wi-Fi ou le câble du PC de la salle coupe 60 s.
*   **When** : le réseau revient.
*   **Then** : la lecture n'a pas été interrompue. Le lecteur se reconnecte et envoie `hello` avec son `play_id`. Le serveur constate qu'il s'agit du même morceau et ne fait rien. Les clients voient « lecteur hors ligne » pendant la coupure, puis l'état normal.

### CUJ 5 : une vidéo ne peut pas être lue

*   **Given** : le morceau suivant de Farid est une vidéo dont l'intégration a été interdite après l'ajout.
*   **When** : le lecteur reçoit `play`, et l'iframe renvoie l'erreur 150.
*   **Then** : le lecteur envoie `failed{code:150}`. Le morceau est marqué en échec et Farid voit « non intégrable, passé ». Le tour de Farid est consommé et la rotation avance. Au troisième échec consécutif, la salle se met en pause et les admins sont alertés.

## Technical Plan (Architecture)

### Vue d'ensemble des composants

```text
                    ┌──────────────────────────── OIDC entreprise
                    │  (authorization code + PKCE)
                    ▼
┌───────────────────────────────────────────────────────────┐
│ Serveur Go (un binaire)                                   │
│                                                           │
│  auth ── sessions (cookie) ──┐                            │
│                              ▼                            │
│  hub WebSocket ◄──────► Room (1 goroutine, possède l'état)│
│                              │       ▲                    │
│                              ▼       │                    │
│                        store SQLite  resolver (yt-dlp :   │
│                                      métadonnées, recherche)
└──────────▲──────────────────────▲─────────────────────────┘
           │ WS (JSON)            │ WS (JSON)
           │                      │
┌──────────┴─────────┐   ┌────────┴──────────────────────────┐
│ Client (téléphone, │   │ Lecteur (PC de la salle, Chromium │
│ portable) : file,  │   │ en kiosque) : iframe YouTube /    │
│ votes, miroir muet │   │ SoundCloud, seule sortie son      │
└────────────────────┘   └───────────────────────────────────┘
```

*   **Serveur** : un seul processus Go. Il porte l'authentification, le WebSocket, la logique de la salle, la validation des morceaux et le stockage.
*   **Lecteur** : une page web servie par le serveur, ouverte en kiosque sur le PC de la salle. Elle exécute les ordres `play` et `stop` avec l'iframe officielle et rend compte de ce qui se passe. Elle ne décide jamais du morceau suivant.
*   **Client** : une page web servie par le serveur. Elle affiche l'état reçu et envoie des commandes. Le miroir vidéo est une iframe muette, en option.
*   **Front** : produit à part (skill de l'auteur). Ce document fixe seulement le contrat : messages WebSocket, routes HTTP et comportement attendu de chaque page.

### Principes

1.  **Le serveur est la seule source de vérité.** Chaque changement d'état passe par la Room, qui l'enregistre puis diffuse un nouvel état complet. Les clients n'ont pas d'état propre, seulement le dernier état reçu.
2.  **Une goroutine possède l'état de la salle.** Les commandes (HTTP, WebSocket, minuteurs) arrivent sur un canal et sont traitées une par une. Pas de verrou sur l'état, pas de course entre deux votes ou deux fins de morceau.
3.  **Chaque lecture porte un `play_id`.** Le serveur génère un identifiant (aléatoire, 128 bits) à chaque ordre `play`. Tout message du lecteur ou tout vote qui porte un autre `play_id` que la lecture en cours est ignoré. Ça neutralise les doublons, les retards et les messages d'un onglet rechargé.
4.  **État complet, pas d'événements à rejouer.** À chaque connexion et à chaque changement, le serveur envoie l'état complet avec un compteur `seq` croissant. Un client qui reçoit un `seq` plus petit que le dernier vu l'ignore.

### Modèle de données (SQLite)

Pilote `modernc.org/sqlite`, en Go pur, sans cgo, donc compilation croisée et build Nix plus simples. Mode WAL. Migrations versionnées par `PRAGMA user_version`, avec une copie du fichier avant chaque migration.

| Table | Colonnes principales | Rôle |
|---|---|---|
| `users` | `sub` (PK), `display_name`, `email`, `is_admin`, `created_at` | Créé ou mis à jour à chaque login OIDC. |
| `sessions` | `id_hash` (PK), `user_sub`, `expires_at`, `csrf_token` | Sessions navigateur. Seul le hash de l'identifiant est stocké. |
| `players` | `id` (PK), `name`, `token_hash`, `created_at`, `revoked_at`, `last_seen_at` | Identité des lecteurs. Le jeton n'est montré qu'une fois à sa création. |
| `tracks` | `key` (PK, ex. `yt:dQw4w9WgXcQ`), `source`, `source_id`, `title`, `uploader`, `duration_s`, `thumbnail_url`, `fetched_at` | Cache des métadonnées. Jamais d'URL saisie par l'utilisateur. |
| `queue_items` | `id` (PK), `user_sub`, `track_key`, `position`, `added_at` | Files personnelles. Supprimées au départ de la personne. |
| `rotation` | `user_sub` (PK), `joined_seq` | Membres de la rotation, dans l'ordre d'arrivée. |
| `room` | une ligne : `last_served_sub`, `current_play_id`, `current_item_id`, `paused`, `consecutive_failures` | Pointeur de rotation et lecture en cours. |
| `plays` | `play_id` (PK), `track_key`, `user_sub`, `started_at`, `ended_at`, `end_reason` | Historique minimal. Sert au diagnostic (« pourquoi mon morceau a disparu »). |

Ne sont **pas** persistés : la présence, les connexions WebSocket et les votes en cours. Ils se reconstruisent en quelques secondes après un redémarrage.

### Rotation

*   La rotation est la liste des membres, triée par ordre d'arrivée, plus un pointeur `last_served_sub`.
*   **Morceau suivant** : en partant du membre après `last_served_sub` et en bouclant, on prend le premier membre dont la file n'est pas vide. On retire son premier morceau, et `last_served_sub` devient ce membre.
*   **Entrée dans la rotation** : quand une personne ajoute son premier morceau. Elle est placée juste avant `last_served_sub` dans l'ordre de parcours, donc en fin de tour actuel. (Défaut du brief, voir Open Questions.)
*   **Sortie de la rotation** : file vide, clic sur « je pars », ou fin du délai de présence. Au départ, la file est supprimée. Si le morceau en cours lui appartient, il va jusqu'au bout.
*   **Morceau passé, en échec ou supprimé** : il consomme le tour de son propriétaire.
*   **Toutes les files vides** : la salle est au repos. Le premier ajout déclenche une lecture.

Test de référence : A (2 morceaux), B (1), C (0) donnent A1, B1, A2.

### Présence

*   Une personne est **présente** si elle a au moins une connexion WebSocket ouverte.
*   Quand sa dernière connexion se ferme, un minuteur de **150 s** démarre (configurable, 120 à 180 s). Si elle se reconnecte avant la fin, le minuteur est annulé. Sinon, elle sort de la rotation et sa file est supprimée.
*   Le serveur envoie un ping WebSocket toutes les 20 s et ferme une connexion sans réponse au bout de 40 s. Ça détecte les portables en veille et les réseaux coupés.
*   **Après un redémarrage du serveur**, toutes les personnes de la rotation reçoivent un nouveau délai complet, pour éviter de vider toutes les files d'un coup.
*   Le client affiche le délai et son statut (« dans la rotation », « déconnecté : retiré dans 1 min 40 »).

### Vote pour passer

*   Seules les personnes présentes votent, une voix par `play_id`, et elles peuvent retirer leur vote.
*   Seuil : `max(2, ceil(0.5 × présents hors propriétaire))`. Le ratio (0,5) et le minimum (2) viennent de la config. Le seuil est recalculé à chaque changement de présence.
*   Si présents hors propriétaire < 2, le vote ne peut pas aboutir. Seuls le propriétaire et les admins peuvent passer.
*   Le propriétaire du morceau et les admins passent immédiatement (`skip`), sans vote.
*   Quand le seuil est atteint, la Room envoie `stop` au lecteur, enregistre `end_reason=voted` et lance le morceau suivant.

### Validation des morceaux (entrée non fiable, à relire en profondeur)

Chemin d'un lien collé par un utilisateur :

1.  **Analyse syntaxique en Go** (`net/url`). Seuls les schémas `https` et les hôtes de la liste blanche sont acceptés : `youtube.com`, `www.youtube.com`, `m.youtube.com`, `music.youtube.com`, `youtu.be`, `soundcloud.com`, `m.soundcloud.com`. Toute autre URL est refusée **avant** d'appeler un outil externe.
2.  **Extraction de l'identifiant** :
    *   YouTube : le paramètre `v`, ou le chemin de `youtu.be`/`/shorts/`. L'identifiant doit faire 11 caractères `[A-Za-z0-9_-]`. Les paramètres `list=` sont ignorés : on garde la vidéo seule.
    *   SoundCloud : le chemin `/<artiste>/<titre>` (sets refusés). L'identifiant numérique vient de l'étape 3.
3.  **Métadonnées** : le serveur appelle `yt-dlp` sur l'**URL canonique reconstruite**, jamais sur la chaîne de l'utilisateur. Arguments passés en tableau à `exec.Command`, donc sans shell :
    `yt-dlp --ignore-config --no-playlist --skip-download -J -- <url canonique>`
    Timeout 20 s. Au plus 2 appels simultanés. Résultat mis en cache dans `tracks`.
4.  **Refus** si :
    *   `is_live` est vrai ;
    *   `playable_in_embed` est faux (YouTube) ;
    *   la durée est absente ;
    *   pour SoundCloud, le morceau n'est pas lisible en entier (extrait de 30 s).

    Avertissement non bloquant au-delà de 10 min.
5.  **Stockage** de la clé canonique (`yt:<id>` ou `sc:<id numérique>`) et des métadonnées. Le lecteur ne reçoit que la clé.

`yt-dlp` ne sert plus qu'à l'**ajout et à la recherche**. S'il casse, on ne peut plus ajouter de morceaux, mais la lecture de ceux déjà en file continue, puisqu'elle passe par les iframes officielles.

### Recherche

*   `yt-dlp --ignore-config --flat-playlist -J -- "ytsearch5:<requête>"`, et `scsearch5:` pour SoundCloud.
*   La requête est limitée à 100 caractères, sans caractères de contrôle.
*   Résultats en cache 5 minutes par requête. Lancée à la validation, pas à chaque frappe.
*   Le résultat choisi repasse par l'étape 3 de la validation, avant d'entrer en file.

### Lecteur

*   **Authentification** : un admin crée un lecteur dans l'interface admin. Le serveur génère un jeton aléatoire (256 bits), le montre une seule fois et ne stocke que son hash. Sur le PC, on ouvre `/player/login` et on colle le jeton. Le serveur pose alors un cookie de session lecteur (HttpOnly, Secure, SameSite=Strict, longue durée). Un navigateur ne peut pas ajouter d'en-tête `Authorization` sur un WebSocket, d'où le cookie. Révoquer le lecteur coupe sa connexion et invalide ses sessions.
*   **Droits** : une session lecteur peut uniquement ouvrir `/ws/player` et envoyer des comptes rendus. Elle n'a accès à aucune route utilisateur ou admin, et inversement.
*   **Un seul lecteur actif** : si un deuxième lecteur se connecte, le serveur ferme la connexion du précédent avec la raison `replaced`.
*   **Machine à états** (côté page) : `idle → loading → playing → idle`. `stop` est accepté à tout moment.
*   **Comptes rendus** : `started` dès que l'iframe passe en lecture, `progress` toutes les 5 s (position), `ended` à la fin (`eof`), `failed` avec le code d'erreur de l'iframe. Pour YouTube : 2 = paramètre invalide, 5 = erreur HTML5, 100 = vidéo introuvable, 101/150 = intégration interdite.
*   **Délais côté serveur** : sans `started` dans les **45 s** après `play`, le morceau est marqué en échec (`timeout`). Le délai est large pour laisser passer une pub. Sans `progress` pendant 30 s alors que le lecteur est connecté, le lecteur est signalé « bloqué » aux admins, sans action automatique.
*   **Disjoncteur** : après 3 échecs consécutifs, la salle passe en pause et les admins sont alertés. Un admin relance.
*   **Rechargement** : la page se recharge seule toutes les N heures (config, 4 h par défaut), seulement entre deux morceaux. Ça limite la dégradation d'un onglet ouvert des heures.
*   **Reconnexion** : délai croissant de 1 à 30 s avec un peu d'aléa. Une coupure réseau n'arrête pas la lecture en cours. À la reconnexion, le lecteur envoie `hello` avec son état et le serveur réconcilie (voir Protocole).
*   **Kiosque** : Chromium en `--kiosk --autoplay-policy=no-user-gesture-required`, profil dédié, lancé par un service au démarrage du PC. La question des pubs est ouverte (voir Open Questions).

### Client et miroir

*   Le client affiche l'état reçu : morceau en cours (titre, propriétaire, temps restant), sa file, sa position (« dans N tours »), l'ordre de la rotation, la progression du vote, son statut de présence, les échecs qui le concernent.
*   **Miroir muet** (option, désactivé par défaut) : iframe `youtube-nocookie.com`, `mute=1`. Position cible = `now − started_at + offset`, avec `started_at` et la position fournis par le dernier `progress` du lecteur. Le client se recale si l'écart dépasse 2 s. Les morceaux SoundCloud affichent la pochette.

### Protocole WebSocket

Deux routes : `/ws/client` (session utilisateur) et `/ws/player` (session lecteur). À l'ouverture, le serveur vérifie la session **et** que l'en-tête `Origin` correspond à l'origine configurée. Sinon, refus avec 403. Les messages sont des objets JSON `{"v":1,"type":"...", ...}`. Le serveur accepte `v` courant et `v-1`. Les autres versions reçoivent une erreur `incompatible_version`, puis la connexion est fermée. Taille maximale d'un message : 16 Ko.

**Serveur → client**

| `type` | Contenu |
|---|---|
| `state` | `seq`, `me{sub, name, is_admin, in_rotation, grace_remaining_s?}`, `now{play_id, track, owner, started_at, position_s, position_at}` ou `null`, `rotation[{sub, name, queue_len}]` dans l'ordre de passage, `my_queue[{item_id, track}]`, `vote{count, threshold, voters[], i_voted}`, `room{paused, player_online}` |
| `notice` | `level` (info, warn, error), `code`, `message` (ex. `track_failed`, `queue_cleared`) |
| `search_results` | `request_id`, `results[{key, title, uploader, duration_s, thumbnail_url}]` |
| `error` | `request_id`, `code`, `message` |

**Client → serveur**

| `type` | Champs | Droits |
|---|---|---|
| `queue.add` | `request_id`, `url` ou `key` | tout utilisateur |
| `queue.remove` | `request_id`, `item_id` | propriétaire de l'item, ou admin |
| `search` | `request_id`, `source` (yt, sc), `query` | tout utilisateur |
| `vote.skip` / `vote.unskip` | `play_id` | utilisateur présent, non propriétaire |
| `skip` | `play_id` | propriétaire du morceau, ou admin |
| `leave` | — | soi-même |
| `admin.pause` / `admin.resume` | — | admin |
| `admin.clear_queue` | `user_sub` | admin |

**Serveur → lecteur** : `play{play_id, source, source_id}`, `stop{play_id}`, `reload{}`.

**Lecteur → serveur** : `hello{player_state{play_id?, status, position_s?}}`, `started{play_id}`, `progress{play_id, position_s}`, `ended{play_id, reason: eof}`, `failed{play_id, code}`.

**Réconciliation au `hello`** :

| Lecteur annonce | Serveur | Action |
|---|---|---|
| même `play_id`, en lecture | même `play_id` en cours | rien |
| idle, ancien `play_id` | ce `play_id` est toujours le courant | considère le morceau terminé (`eof`), lance le suivant |
| `play_id` inconnu ou périmé | autre chose en cours ou rien | `stop`, puis `play` du morceau courant ou suivant |
| idle | rien en cours, files non vides | `play` du suivant |

### Authentification des utilisateurs (à relire en profondeur)

*   Flux authorization code + PKCE (S256) avec `coreos/go-oidc/v3` et `golang.org/x/oauth2`. `state` et `nonce` aléatoires, stockés dans un cookie court (5 min, HttpOnly, SameSite=Lax), vérifiés au callback.
*   L'`id_token` est vérifié (signature, `iss`, `aud`, `exp`, `nonce`). On garde `sub`, `name` et `email`.
*   Session : identifiant aléatoire de 256 bits dans un cookie HttpOnly, Secure, SameSite=Lax. Seul son hash va dans `sessions`. Durée 7 jours glissants.
*   Les `POST` HTTP (login lecteur, déconnexion) vérifient un jeton CSRF. Sur le WebSocket, `Origin` sert de protection.
*   **Admins** : liste de `sub` (ou d'e-mails) dans la config, relue au démarrage. Le flag `is_admin` en base est recalculé à chaque login.
*   Déconnexion : suppression de la session côté serveur et fermeture de ses connexions WebSocket.

### Configuration

Un fichier (TOML ou variables d'environnement) avec :
*   `public_origin`, `listen_addr` ;
*   l'émetteur, l'identifiant et le secret OIDC (le secret vient d'un fichier, pas de la ligne de commande) ;
*   la liste des admins ;
*   le chemin SQLite ;
*   le chemin du binaire `yt-dlp` ;
*   les seuils : présence 150 s, ratio et minimum du vote, timeout `started` 45 s, disjoncteur 3, rechargement du lecteur 4 h, avertissement de durée 600 s.

### Exploitation

*   Le serveur tourne derrière un reverse proxy TLS (cookies Secure), sur le PC de la salle ou sur une machine interne. Un module NixOS déclare le service systemd, un utilisateur dédié, le dossier d'état SQLite et `yt-dlp` (venu de `nixpkgs-unstable`, mis à jour par le cycle de mise à jour du flake).
*   Logs structurés (`log/slog`) pour chaque changement de file, vote, lecture et échec, avec `play_id` et `sub`.
*   `/healthz` renvoie l'état de la base, le lecteur en ligne ou non, la version de `yt-dlp` et le nombre d'échecs consécutifs.
*   Sauvegarde : copie quotidienne du fichier SQLite (`VACUUM INTO`).

### Dépendances nouvelles

| Dépendance | Raison |
|---|---|
| `github.com/coder/websocket` | La bibliothèque standard Go ne gère pas WebSocket. |
| `github.com/coreos/go-oidc/v3` | Vérification de l'`id_token` et découverte OIDC. |
| `golang.org/x/oauth2` | Flux authorization code + PKCE. |
| `modernc.org/sqlite` | SQLite sans cgo. |
| `yt-dlp` (binaire externe) | Métadonnées et recherche. |

Versions à épingler dans `go.mod` au moment de l'implémentation.

## Alternatives Considered

### Alternative A : continuer avec pubby.club

*   **Pros** : déjà en place, rien à maintenir, lecture multi-sources, rôles et permissions.
*   **Cons** : file commune, sans équité entre personnes. Chaque navigateur lit la vidéo et pubby les synchronise, d'où un front incohérent. Le PC de la salle plante après des heures. Service fermé, limité à 15 personnes en gratuit.
*   **Reason for Rejection** : Rejected by author: la file n'est pas équitable, et les deux autres problèmes viennent de l'architecture de pubby (lecture synchronisée sur chaque client), qu'on ne peut pas modifier.

### Alternative B : Spotify Jam ou Festify

*   **Pros** : rien à héberger, file collaborative, votes (Festify).
*   **Cons** : catalogue Spotify uniquement, comptes Spotify nécessaires, pas de vidéo, pas de tour de rôle par personne.
*   **Reason for Rejection** : Rejected by author: l'équipe veut YouTube et SoundCloud.

### Alternative C : MPD ou Mopidy (+ Mopidy-Party, Iris, Mopidy-YouTube)

*   **Pros** : lecteurs éprouvés, clients multiples, extensions YouTube et SoundCloud.
*   **Cons** : une seule file globale. On peut ajouter un service d'équité qui garde la file Mopidy à un seul morceau, mais on dépend alors de Mopidy-YouTube, qui suit `yt-dlp` avec retard. GStreamer est lourd. Pas de vidéo.
*   **Reason for Rejection** : Rejected by author: audio seulement, et le code de liaison est aussi gros qu'un serveur dédié, avec une dépendance fragile en plus.

### Alternative D : Navidrome ou Jellyfin en mode jukebox

*   **Pros** : la lecture côté serveur est gérée, une API existe.
*   **Cons** : bibliothèque locale uniquement.
*   **Reason for Rejection** : Rejected by author: pas de YouTube ni de SoundCloud.

### Alternative E : étendre CyTube, SyncTube ou Raveberry

*   **Pros** : CyTube et SyncTube sont des watch parties auto-hébergeables qui lisent déjà via les iframes, avec une playlist et des permissions. Raveberry gère YouTube, SoundCloud et les votes. On partirait d'un produit qui fonctionne.
*   **Cons** : pas de tour de rôle par personne a priori (non vérifié). Stack Node.js (CyTube, SyncTube) ou Django + Mopidy (Raveberry), différente du Go choisi. CyTube et SyncTube synchronisent la lecture sur chaque client, c'est-à-dire le modèle qui a posé problème avec pubby. Il faudrait aussi y ajouter l'OIDC.
*   **Reason for Rejection** : Rejected by author, sans évaluation détaillée. Le tour de rôle, l'OIDC et le modèle « un seul lecteur » toucheraient le cœur de ces projets. **Risque** : ce rejet n'a pas été vérifié. Une heure d'évaluation pourrait le remettre en cause.

### Alternative F : lecteur natif (agent Go + mpv + yt-dlp sur le PC)

*   **Pros** : pas de pubs, toutes les vidéos se lisent (y compris celles dont l'intégration est interdite), faible consommation, rien qui se dégrade sur la durée.
*   **Cons** : la lecture dépend de `yt-dlp`, qui casse quand YouTube change, et le faire suivre sous NixOS demande du travail. Un deuxième binaire et un module NixOS à maintenir. Risque de blocage anti-bot sur l'IP du bureau, qui arrêterait la lecture.
*   **Reason for Rejection** : Rejected by author: un lecteur web est plus simple à écrire et à déployer. Les API d'intégration officielles cassent moins souvent que `yt-dlp`. Retenu par le brief, puis remplacé pendant la rédaction (2026-12-09).

### Alternative G : lecteur web avec un flux relayé par le serveur

*   **Pros** : pas de pubs, et le lecteur reste une page web.
*   **Cons** : tout le trafic vidéo passe par le serveur. On cumule la fragilité de `yt-dlp` et celle du navigateur. C'est une redistribution de flux, plus exposée vis-à-vis des CGU.
*   **Reason for Rejection** : Rejected by author: on additionne les inconvénients des deux autres options.

### Alternative H : SSE + HTTP au lieu de WebSocket

*   **Pros** : bibliothèque standard Go seule. Les commandes passent par HTTP, avec CSRF et cookies habituels. Le navigateur se reconnecte seul.
*   **Cons** : deux chemins, un pour l'état et un pour les commandes. Le lecteur fait un `POST` par événement. Les proxys qui bufferisent cassent le flux.
*   **Reason for Rejection** : Rejected by author: un canal bidirectionnel unique est plus simple pour le lecteur et pour mesurer la présence. Le prix est une dépendance (`coder/websocket`) et un contrôle d'`Origin` obligatoire.

### Alternative I : reverse proxy OIDC (oauth2-proxy ou SSO existant)

*   **Pros** : aucun code OIDC dans l'application. On réutilise un composant éprouvé.
*   **Cons** : un composant de plus à déployer. L'application doit être injoignable hors du proxy, sinon l'en-tête d'identité se forge. Le lecteur a besoin d'une route exemptée.
*   **Reason for Rejection** : Rejected by author: un seul composant à déployer. Le prix est du code d'authentification à relire en profondeur.

### Alternative J : présence par bouton et file conservée au départ

*   **Pros** : un téléphone en veille ne fait pas perdre la file. Pas de minuteur de présence.
*   **Cons** : des files de gens partis restent dans la rotation, sauf si quelqu'un pense à cliquer sur « je pars ».
*   **Reason for Rejection** : Rejected by author: la file doit refléter les gens présents. Après 2-3 min de déconnexion, la file est supprimée, et le morceau en cours va jusqu'au bout.

### Alternative K : équité pondérée par la durée jouée

*   **Pros** : celui qui enchaîne des morceaux de 9 min ne prend pas 4 fois plus de temps d'écoute qu'un autre. La règle des 10 min devient inutile.
*   **Cons** : plus difficile à expliquer (« pourquoi ce n'est pas mon tour ? »).
*   **Reason for Rejection** : Rejected by author: le tour de rôle simple suffit entre collègues, et la règle des 10 min reste une convention.

--------------------------------------------------------------------------------

## Non-Functional Requirements

### Sécurité et vie privée

Ce projet contient du code d'authentification (OIDC, sessions, jetons lecteur) et du parsing d'entrées non fiables (URL, recherches, messages WebSocket). **Ces parties demandent une relecture approfondie avant le merge** : `internal/auth/`, `internal/track/urlparse.go`, `internal/track/resolver.go`, `internal/ws/`.

| Acteur | Menace | Mesure |
|---|---|---|
| Collègue authentifié | Envoie une URL ou une recherche piégée pour injecter des options dans `yt-dlp` (`--exec`) ou lire des fichiers locaux | Liste blanche d'hôtes en Go avant tout appel. URL canonique reconstruite. `--` avant l'argument. `exec.Command` sans shell. `--ignore-config`. |
| Collègue authentifié | Inonde le serveur d'ajouts ou de recherches | Au plus 2 appels `yt-dlp` simultanés, timeout 20 s. Limite de 30 morceaux en file par personne. Limite de 10 messages par seconde par connexion WebSocket. |
| Collègue authentifié | Passe ou supprime le morceau d'un autre | Droits vérifiés côté serveur pour chaque commande (voir le tableau du protocole). |
| Site tiers visité par un collègue | Ouvre un WebSocket avec le cookie de session (détournement cross-site) | Vérification stricte de `Origin`. Cookie SameSite=Lax. |
| Personne sur le réseau du bureau, sans compte | Accède au service ou se fait passer pour le lecteur | OIDC obligatoire. Jeton lecteur de 256 bits, stocké haché, révocable. TLS obligatoire (cookies Secure). |
| Vol du PC de la salle | Réutilise la session lecteur | La session lecteur ne permet que de lire et de rendre compte. Révocation par `teubby player revoke`. |
| Contenu YouTube | Vidéo choquante passée en salle | Hors technique : votes, skip admin, convention entre collègues. |

Données personnelles stockées : `sub`, nom et e-mail OIDC, et l'historique des lectures (`plays`). Rétention de `plays` : 90 jours, purge quotidienne. Le miroir passe par `youtube-nocookie.com`.

### Performance

20 utilisateurs, un message par seconde au pire : charge négligeable pour un seul processus Go. Le seul coût notable est `yt-dlp` (1 à 5 s par appel, jusqu'à 20 s), d'où la limite de concurrence et le cache.

### Déploiement et retour arrière

*   Une seule instance : SQLite et la goroutine Room ne supportent pas plusieurs instances.
*   Retour arrière : `nixos-rebuild switch --rollback`. Avant toute migration de schéma, une copie du fichier SQLite est faite (`teubby.db.bak-<version>`). Revenir à une version précédente du schéma demande de restaurer cette copie à la main.
*   Le protocole WebSocket est versionné (`v`). Un client ou lecteur resté sur une ancienne page reçoit `incompatible_version` et recharge la page.

--------------------------------------------------------------------------------

### Additional Resources

*   `concepts_brief.md` : brainstorm et revue Goldfish (6 angles) qui ont mené à ce design.
*   YouTube IFrame Player API (codes d'erreur, `onStateChange`), SoundCloud Widget API.
*   Documentation `yt-dlp` (options `--ignore-config`, `--flat-playlist`, `ytsearchN:`, `scsearchN:`, champs `is_live` et `playable_in_embed`).

### Future Improvements

*   **Spectateurs distants avec le son** : le protocole transmet déjà `started_at` et la position. Il suffira d'un mode miroir non muet pour les clients hors de la salle.
*   **Plusieurs salles** : une Room par salle, une clé `room_id` sur `queue_items`, `rotation` et `players`.
*   **Préchargement** : charger le morceau suivant dans une deuxième iframe cachée pour supprimer le blanc entre deux morceaux.
*   **Groupes OIDC** pour les admins, si le fournisseur les envoie.
*   **Réordonner sa file**, historique visible, recherche SoundCloud améliorée.

--------------------------------------------------------------------------------

## Detailed Implementation Plan

Module Go : `teubby` (go 1.23+). Les décisions mécaniques prises ici :
*   configuration par variables d'environnement, ce qui évite une dépendance TOML ;
*   gestion des lecteurs en ligne de commande (`teubby player create|revoke|list`), sans interface admin web ;
*   les actions admin courantes (pause, vider une file, skip) passent par la page client quand `is_admin` est vrai.

### Target Files to Create/Modify

#### 1. `go.mod`, `go.sum` (Create)

*   **Type / Scope** : configuration du module Go.
*   **Proposed Changes** : déclare le module `teubby` et les dépendances `github.com/coder/websocket`, `github.com/coreos/go-oidc/v3`, `golang.org/x/oauth2`, `modernc.org/sqlite`, aux dernières versions stables à la date de l'implémentation, figées dans `go.sum`. Aucune autre dépendance sans la signaler.

#### 2. `cmd/teubby/main.go` (Create)

*   **Type / Scope** : point d'entrée.
*   **Proposed Changes** :
    *   Sous-commandes : `serve` (par défaut), `player create <nom>` (affiche le jeton une fois), `player revoke <id>`, `player list`, `migrate`.
    *   `serve` charge la config, ouvre le store (avec ses migrations), crée le resolver, la Room et le hub WebSocket, monte les routes HTTP, démarre le serveur HTTP.
    *   Arrêt propre sur SIGTERM : fin de la goroutine Room, fermeture des WebSocket avec le code 1001, fermeture de la base.

#### 3. `internal/config/config.go` (Create)

*   **Type / Scope** : chargement de la config.
*   **Proposed Changes** : `type Config struct` avec les variables d'environnement `TEUBBY_PUBLIC_ORIGIN`, `TEUBBY_LISTEN_ADDR` (défaut `127.0.0.1:8080`), `TEUBBY_OIDC_ISSUER`, `TEUBBY_OIDC_CLIENT_ID`, `TEUBBY_OIDC_CLIENT_SECRET_FILE`, `TEUBBY_ADMINS` (liste de `sub` ou d'e-mails séparés par des virgules), `TEUBBY_DB_PATH`, `TEUBBY_YTDLP_PATH`, `TEUBBY_PRESENCE_GRACE` (150s), `TEUBBY_VOTE_RATIO` (0.5), `TEUBBY_VOTE_MIN` (2), `TEUBBY_START_TIMEOUT` (45s), `TEUBBY_FAILURE_BREAKER` (3), `TEUBBY_PLAYER_RELOAD` (4h), `TEUBBY_LONG_TRACK_WARN` (600s), `TEUBBY_MAX_QUEUE` (30), `TEUBBY_PLAYS_RETENTION` (2160h). `Load() (Config, error)` valide les valeurs : origine en `https://` (sauf `http://localhost` en dev), ratio dans ]0, 1], durées positives, fichier secret lisible. Une erreur fait échouer le démarrage.

#### 4. `internal/config/config_test.go` (Create)

*   **Type / Scope** : test unitaire.
*   **Proposed Changes** : valeurs par défaut, rejet d'une origine en `http` hors localhost, rejet d'un ratio hors bornes, lecture du secret depuis un fichier.

#### 5. `internal/store/store.go` (Create)

*   **Type / Scope** : accès SQLite.
*   **Proposed Changes** :
    *   `Open(path) (*Store, error)` : WAL, `foreign_keys=ON`, `busy_timeout=5000`.
    *   Méthodes typées, sans ORM :
        *   utilisateurs et sessions : `UpsertUser`, `CreateSession`, `SessionByHash`, `DeleteSession`, `PurgeExpiredSessions` ;
        *   lecteurs : `CreatePlayer`, `PlayerByTokenHash`, `RevokePlayer`, `ListPlayers`, `TouchPlayer` ;
        *   morceaux : `UpsertTrack`, `Track` ;
        *   file et rotation : `AddQueueItem`, `RemoveQueueItem`, `PopQueueItem`, `DeleteQueue(sub)`, `QueueOf(sub)`, `RotationMembers`, `AddRotationMember`, `RemoveRotationMember` ;
        *   salle et historique : `LoadRoom`, `SaveRoom`, `InsertPlay`, `EndPlay`, `PurgePlays(before)`.
    *   Les opérations composées (retirer un item + déplacer le pointeur + insérer un `plays`) passent par une transaction `WithTx`.
    *   `Backup(dst)` fait un `VACUUM INTO`.

#### 6. `internal/store/migrations.go` et `internal/store/migrations/001_init.sql` (Create)

*   **Type / Scope** : schéma et migrations.
*   **Proposed Changes** :
    *   `001_init.sql` crée les tables `users`, `sessions`, `players`, `tracks`, `queue_items`, `rotation`, `room` (une ligne, `CHECK (id = 1)`) et `plays`, comme décrit dans le Technical Plan. Il ajoute les index `queue_items(user_sub, position)` et `plays(started_at)`.
    *   `migrations.go` embarque les fichiers SQL et compare `PRAGMA user_version` au nombre de migrations. Si une migration est en attente, il copie le fichier de base en `<db>.bak-<version>`, applique chaque migration dans une transaction, puis met à jour `user_version`.
    *   Un schéma plus récent que le binaire fait échouer le démarrage.

#### 7. `internal/store/store_test.go` (Create)

*   **Type / Scope** : test unitaire (base en fichier temporaire).
*   **Proposed Changes** : migration depuis une base vide, idempotence, création de la sauvegarde avant migration, refus d'un `user_version` futur, ordre FIFO de `PopQueueItem`, transaction annulée sur erreur.

#### 8. `internal/auth/oidc.go` (Create, relecture approfondie)

*   **Type / Scope** : login OIDC.
*   **Proposed Changes** :
    *   `NewOIDC(cfg)` fait la découverte de l'émetteur au démarrage et échoue si elle n'aboutit pas.
    *   `GET /auth/login` génère `state`, `nonce` et `code_verifier` (32 octets aléatoires chacun) et les stocke dans un cookie `teubby_oidc` (HttpOnly, Secure, SameSite=Lax, Path=/auth, 5 min). Il redirige ensuite avec PKCE S256.
    *   `GET /auth/callback` compare `state` en temps constant, échange le code avec le `code_verifier`, vérifie l'`id_token` (signature, `iss`, `aud`, `exp`) puis le `nonce`. Il crée l'utilisateur avec `UpsertUser` et calcule `is_admin` à partir de `TEUBBY_ADMINS`, crée la session, supprime le cookie `teubby_oidc` et redirige vers `/`.
    *   Toute erreur renvoie 400 avec un message générique, et la cause est seulement journalisée.

#### 9. `internal/auth/session.go` (Create, relecture approfondie)

*   **Type / Scope** : sessions utilisateur et lecteur.
*   **Proposed Changes** :
    *   Identifiant de 32 octets aléatoires (`crypto/rand`) en base64url, dans le cookie `teubby_session` (HttpOnly, Secure, SameSite=Lax, Path=/). La base n'en stocke que le SHA-256.
    *   Durée de 7 jours glissants, renouvelée au plus une fois par heure.
    *   Middleware `RequireUser` (401 en JSON, ou redirection vers `/auth/login` pour une page HTML) et `RequireAdmin`.
    *   Session lecteur : cookie `teubby_player` (SameSite=Strict) et table `sessions` avec `kind='player'`. Les deux types de session ne sont jamais interchangeables.
    *   `POST /auth/logout` vérifie le jeton CSRF, supprime la session et ferme ses WebSocket via le hub.

#### 10. `internal/auth/csrf.go` (Create)

*   **Type / Scope** : protection CSRF des formulaires.
*   **Proposed Changes** : jeton par session, comparé en temps constant, exigé sur `POST /auth/logout` et `POST /player/login`. Pour `/player/login` (pas encore de session), on utilise un double cookie de soumission.

#### 11. `internal/auth/player.go` (Create, relecture approfondie)

*   **Type / Scope** : jetons lecteur.
*   **Proposed Changes** :
    *   `CreatePlayer(name)` génère 32 octets aléatoires, stocke leur SHA-256 et renvoie le jeton en clair une seule fois.
    *   `POST /player/login` compare le hash du jeton reçu avec la base (index sur le hash), refuse les lecteurs révoqués, crée une session lecteur et redirige vers `/player`.
    *   Limite à 5 tentatives par minute et par IP.
    *   `RevokePlayer` pose `revoked_at`, supprime les sessions du lecteur et demande au hub de fermer sa connexion.

#### 12. `internal/auth/auth_test.go` (Create)

*   **Type / Scope** : test unitaire et d'intégration, avec un fournisseur OIDC factice (`httptest`, clés générées dans le test).
*   **Proposed Changes** : login complet, `state` faux refusé, `nonce` faux refusé, `id_token` expiré refusé, mauvaise audience refusée, utilisateur admin reconnu par `sub` et par e-mail, session expirée refusée, session lecteur refusée sur une route utilisateur et inversement, jeton lecteur révoqué refusé, limite de tentatives.

#### 13. `internal/track/urlparse.go` (Create, relecture approfondie)

*   **Type / Scope** : analyse des URL non fiables.
*   **Proposed Changes** :
    *   `Parse(raw string) (Ref, error)`, avec `Ref{Source: "yt"|"sc", ID string, CanonicalURL string}`.
    *   Refusés : longueur supérieure à 2048, schéma autre que `https`, userinfo, port explicite, hôte hors liste blanche (comparaison en minuscules, sans point final), caractères de contrôle.
    *   YouTube : `v` sur `/watch`, chemin de `youtu.be/<id>`, `/shorts/<id>`, `/embed/<id>`. L'ID est validé par `^[A-Za-z0-9_-]{11}$`. Le canonique est `https://www.youtube.com/watch?v=<id>`.
    *   SoundCloud : exactement 2 segments de chemin `[a-z0-9_-]+`, segment `sets` refusé. Le canonique est `https://soundcloud.com/<a>/<b>`, et l'ID numérique vient du resolver.

#### 14. `internal/track/urlparse_test.go` (Create)

*   **Type / Scope** : test unitaire (table de cas) et fuzz (`FuzzParse`).
*   **Proposed Changes** :
    *   Acceptés : `youtu.be/<id>?t=30`, `m.youtube.com/watch?v=<id>&list=RD...` (la vidéo seule est gardée), `music.youtube.com`, `/shorts/`, `soundcloud.com/a/b`.
    *   Refusés : `http://`, `https://evil.com/youtube.com`, `https://youtube.com.evil.com`, `https://user@youtube.com`, `-exec`, `file:///etc/passwd`, ID de 10 ou 12 caractères, `soundcloud.com/a/sets/b`, `on.soundcloud.com/...`.
    *   Le fuzz vérifie qu'aucune entrée ne produit un `CanonicalURL` qui commence par autre chose que les deux préfixes autorisés.

#### 15. `internal/track/resolver.go` (Create, relecture approfondie)

*   **Type / Scope** : appel à `yt-dlp`.
*   **Proposed Changes** :
    *   `Resolver{path, sem (2), timeout (20s)}`.
    *   `Metadata(ctx, Ref) (Track, error)` exécute `exec.CommandContext(path, "--ignore-config", "--no-playlist", "--skip-download", "-J", "--", ref.CanonicalURL)`. Environnement minimal (`PATH`, `HOME` vers le dossier d'état), sortie standard limitée à 5 Mo, stderr limité à 64 Ko.
    *   Il décode `id`, `title`, `uploader`, `duration`, `thumbnail`, `is_live`, `playable_in_embed`. Erreurs typées : `ErrLive`, `ErrNotEmbeddable`, `ErrNoDuration`, `ErrUnavailable`, `ErrTimeout`, `ErrResolverBroken` (sortie non JSON ou code de sortie inattendu).
    *   Pour SoundCloud, l'ID numérique vient du champ `id`. Un extrait (`duration` ≤ 30 s alors que le titre en annonce plus, ou présence d'un format `preview`) est refusé par `ErrPreviewOnly`.
    *   `Version(ctx)` appelle `yt-dlp --version`, pour `/healthz`.

#### 16. `internal/track/search.go` (Create)

*   **Type / Scope** : recherche.
*   **Proposed Changes** :
    *   `Search(ctx, source, query) ([]Result, error)` : requête nettoyée (`strings.TrimSpace`, 1 à 100 runes, sans caractère de contrôle), puis `-J --flat-playlist -- "ytsearch5:"+query` (ou `scsearch5:`).
    *   Les résultats sont convertis en `Ref` via `Parse` sur leur URL. Ceux qui échouent sont écartés.
    *   Cache en mémoire avec une clé `source+query` et un TTL de 5 min, au plus 200 entrées (éviction des plus anciennes).

#### 17. `internal/track/resolver_test.go` et `internal/track/testdata/fake-yt-dlp` (Create)

*   **Type / Scope** : test unitaire avec un faux binaire (script shell qui renvoie des JSON figés selon l'argument).
*   **Proposed Changes** : métadonnées valides, live refusé, non intégrable refusé, timeout (le faux binaire dort), sortie non JSON (`ErrResolverBroken`), `--` toujours présent avant l'URL (le faux binaire écrit ses arguments dans un fichier vérifié par le test), concurrence limitée à 2, cache de recherche.

#### 18. `internal/room/room.go` (Create)

*   **Type / Scope** : cœur de la logique, une goroutine propriétaire de l'état.
*   **Proposed Changes** :
    *   `Room` reçoit des commandes typées sur un canal `cmds` : `AddItem`, `RemoveItem`, `VoteSkip`, `UnvoteSkip`, `Skip`, `Leave`, `AdminPause`, `AdminResume`, `AdminClearQueue`, `ClientConnected`, `ClientDisconnected`, `PlayerHello`, `PlayerStarted`, `PlayerProgress`, `PlayerEnded`, `PlayerFailed`, `PlayerDisconnected`, `Tick`.
    *   Chaque commande renvoie son résultat ou son erreur sur un canal fourni.
    *   Après chaque mutation : écriture en base (transaction), `seq++`, puis publication d'un `Snapshot` au hub. Le hub calcule la vue de chaque utilisateur.
    *   Le temps vient d'une interface `Clock`, injectable pour les tests.
    *   `AddItem` ne bloque pas la goroutine : l'appel au resolver se fait avant d'envoyer la commande, dans la goroutine de la connexion.
    *   **Mode dégradé** : si l'écriture en base échoue, la commande est refusée, l'état en mémoire n'est pas modifié, et une erreur est journalisée et remontée.

#### 19. `internal/room/rotation.go` (Create)

*   **Type / Scope** : algorithme de tour de rôle, fonctions pures.
*   **Proposed Changes** :
    *   `Next(members []string, lastServed string, queueLen func(string) int) (sub string, ok bool)`.
    *   `InsertNewcomer(members, lastServed, sub) []string` : place le nouveau juste avant `lastServed` dans l'ordre de parcours, donc en fin de tour actuel. Si la rotation est vide, il est le seul membre.
    *   `Remove(members, sub) (members, lastServed)` : si la personne retirée était `lastServed`, le pointeur passe au membre précédent, pour que l'ordre ne saute personne.

#### 20. `internal/room/vote.go` (Create)

*   **Type / Scope** : votes.
*   **Proposed Changes** : `Votes{playID, voters map[sub]struct{}}`. `Threshold(presentExcludingOwner int, ratio float64, min int) (int, bool)` renvoie `max(min, ceil(ratio × n))`, avec `false` si `n < min`. Remise à zéro à chaque nouveau `play_id`. Un vote dont le `play_id` est différent est ignoré, sans erreur.

#### 21. `internal/room/presence.go` (Create)

*   **Type / Scope** : présence et délai de grâce.
*   **Proposed Changes** :
    *   Compteur de connexions par `sub`. À 0, on enregistre `disconnected_at`.
    *   `Tick` (toutes les 5 s) retire de la rotation et vide la file des personnes dont `now - disconnected_at ≥ grace`. Le morceau en cours n'est pas touché, puisqu'il a déjà quitté la file. Une `notice` `queue_cleared` part pour leur prochaine connexion.
    *   Au démarrage, chaque membre de la rotation reçoit `disconnected_at = now`.

#### 22. `internal/room/player.go` (Create)

*   **Type / Scope** : relation avec le lecteur, côté Room.
*   **Proposed Changes** :
    *   État `current{playID, itemID, owner, track, sentAt, startedAt, lastProgressAt, positionS}`.
    *   `startNext()` : si la salle n'est pas en pause et qu'un lecteur est en ligne, il retire l'item, génère `play_id` (16 octets aléatoires, en hexadécimal), insère dans `plays` et envoie `play`.
    *   À la fin (`eof`, `voted`, `skipped`, `failed`, `timeout`) : `EndPlay`, compteur d'échecs consécutifs (remis à zéro par un `started`), disjoncteur, puis `startNext()`.
    *   `Tick` gère les deux délais : 45 s sans `started` donne un échec `timeout`, 30 s sans `progress` pendant une lecture signale le lecteur comme bloqué.
    *   Réconciliation de `PlayerHello` selon le tableau du Technical Plan.
    *   Si aucun lecteur n'est en ligne, la Room n'envoie rien et garde les files. Le premier `hello` relance.

#### 23. `internal/room/room_test.go`, `rotation_test.go`, `vote_test.go`, `presence_test.go` (Create)

*   **Type / Scope** : tests unitaires avec horloge factice et store en fichier temporaire.
*   **Proposed Changes** :
    *   `rotation_test.go` : A2/B1/C0 donne A1, B1, A2. Nouvel arrivant en fin de tour. Retrait du `lastServed` sans saut. Une seule personne. Rotation vide.
    *   `vote_test.go` : seuil pour 1, 2, 3, 10 présents. Vote périmé ignoré. Retrait de vote. Le propriétaire ne compte pas.
    *   `presence_test.go` : reconnexion à 140 s, la personne garde sa place. Déconnexion de 150 s, la file est vidée et le morceau en cours continue. Plusieurs onglets ouverts, la personne reste présente tant qu'un onglet est ouvert. Après un redémarrage, toute la rotation reçoit un nouveau délai complet.
    *   `room_test.go` : `ended` en double ignoré, `ended` avec un mauvais `play_id` ignoré. Timeout `started`. 3 échecs mettent la salle en pause. `skip` par un non-propriétaire refusé. Suppression d'un item par un autre utilisateur refusée, autorisée pour un admin. Les quatre cas de réconciliation `hello`. Échec d'écriture en base : état inchangé.

#### 24. `internal/ws/protocol.go` (Create)

*   **Type / Scope** : types des messages.
*   **Proposed Changes** :
    *   Structs Go pour chaque message des tableaux du Technical Plan, avec tags JSON en `snake_case`.
    *   `const ProtocolVersion = 1`.
    *   `Decode(data []byte) (Message, error)` : décodage strict (`DisallowUnknownFields`), version acceptée si `v ∈ {1}` (puis `{v, v-1}` aux versions suivantes), taille déjà limitée par la connexion.

#### 25. `internal/ws/hub.go` (Create, relecture approfondie)

*   **Type / Scope** : connexions WebSocket.
*   **Proposed Changes** :
    *   `GET /ws/client` et `GET /ws/player` vérifient la session du bon type, puis que `Origin` est exactement `TEUBBY_PUBLIC_ORIGIN`. Ensuite, `websocket.Accept` sans `InsecureSkipVerify` ni `OriginPatterns` larges.
    *   Limite de lecture de 16 Ko par message. Ping toutes les 20 s, fermeture sans réponse au bout de 40 s.
    *   Limite de 10 messages par seconde par connexion : au-delà, `error rate_limited`, et au-delà de 50 par seconde, fermeture.
    *   Chaque connexion a une file d'envoi bornée à 16 messages. Si elle est pleine, le client est trop lent : on ferme la connexion, il se reconnectera et recevra l'état complet.
    *   À chaque `Snapshot`, le hub construit pour chaque client son `state` (`me`, `my_queue`, `i_voted`) et l'envoie. Si un nouveau lecteur se connecte, l'ancien est fermé avec le code 4001 et la raison `replaced`.

#### 26. `internal/ws/hub_test.go` (Create)

*   **Type / Scope** : test d'intégration (`httptest` + client `coder/websocket`).
*   **Proposed Changes** : connexion sans session refusée (401). `Origin` étrangère refusée (403). Session lecteur sur `/ws/client` refusée. Message inconnu ou version inconnue renvoie une erreur. Message de plus de 16 Ko provoque la fermeture. Limite de débit. Deuxième lecteur : le premier reçoit 4001. Un client reçoit l'état complet dès sa connexion.

#### 27. `internal/httpapi/routes.go` (Create)

*   **Type / Scope** : routes HTTP (`net/http.ServeMux` avec les motifs Go 1.22).
*   **Proposed Changes** :
    *   Routes : `GET /` (page client, `RequireUser`), `GET /player` (page lecteur, session lecteur, sinon redirection vers `/player/login`), `GET|POST /player/login`, `GET /auth/login`, `GET /auth/callback`, `POST /auth/logout`, `GET /ws/client`, `GET /ws/player`, `GET /healthz`, `GET /static/*`.
    *   En-têtes sur toutes les réponses :
        *   `Content-Security-Policy` : `default-src 'self'; frame-src https://www.youtube-nocookie.com https://www.youtube.com https://w.soundcloud.com; script-src 'self' https://www.youtube.com https://w.soundcloud.com; img-src 'self' https://i.ytimg.com https://*.sndcdn.com; connect-src 'self'` ;
        *   `X-Content-Type-Options: nosniff` ;
        *   `Referrer-Policy: strict-origin-when-cross-origin` ;
        *   `Strict-Transport-Security` si l'origine est en HTTPS.
    *   `/healthz` renvoie du JSON non authentifié avec seulement `ok`, `player_online`, `db_ok`, `ytdlp_version`, `consecutive_failures`. Aucune donnée utilisateur.

#### 28. `internal/httpapi/routes_test.go` (Create)

*   **Type / Scope** : test d'intégration.
*   **Proposed Changes** : `/` sans session redirige vers le login. `/player` sans session lecteur redirige vers `/player/login`. Les en-têtes de sécurité sont présents. `/healthz` ne contient aucune donnée utilisateur.

#### 29. `web/embed.go` (Create)

*   **Type / Scope** : embarquement des fichiers front.
*   **Proposed Changes** : `//go:embed client player static` et un `fs.FS` exposé à `httpapi`.

#### 30. `web/client/`, `web/player/`, `web/static/` (Create, produits par le skill front de l'auteur)

*   **Type / Scope** : front, hors de ce design. Ce document fixe seulement le contrat.
*   **Proposed Changes** :
    *   La **page client** ouvre `/ws/client`, affiche le dernier `state` (en ignorant un `seq` plus ancien) et envoie les commandes du tableau Client → serveur avec un `request_id`. Elle affiche les `notice` et les `error`, ainsi que le statut de présence et le délai restant. Les contrôles admin n'apparaissent que si `me.is_admin`. Le miroir muet est optionnel, désactivé par défaut, en `youtube-nocookie.com` avec `mute=1`, recalé quand l'écart dépasse 2 s. Reconnexion de 1 à 30 s avec aléa.
    *   La **page lecteur** ouvre `/ws/player` et envoie `hello` à chaque connexion. Elle exécute `play` et `stop` avec la YouTube IFrame API ou la SoundCloud Widget API. Elle envoie `started`, `progress` (toutes les 5 s), `ended` et `failed{code}`. Elle se recharge sur `reload` et toutes les `TEUBBY_PLAYER_RELOAD` heures entre deux morceaux. Elle n'enchaîne jamais seule et n'arrête pas la lecture quand le WebSocket tombe.
    *   **Aucun script ni style en ligne** (la CSP l'interdit). Aucune dépendance chargée depuis un CDN, sauf les API YouTube et SoundCloud.

#### 31. `docs/protocol.md` (Create)

*   **Type / Scope** : documentation du contrat.
*   **Proposed Changes** : les tableaux de messages, la réconciliation, les codes d'erreur (`not_found`, `forbidden`, `rate_limited`, `invalid_url`, `not_embeddable`, `live_not_allowed`, `queue_full`, `resolver_unavailable`, `incompatible_version`), les codes de fermeture (4001 `replaced`, 4003 `revoked`), et un exemple JSON par message. C'est l'entrée principale du skill front.

#### 32. `flake.nix` et `nix/package.nix` (Create)

*   **Type / Scope** : build Nix.
*   **Proposed Changes** : `buildGoModule` avec `vendorHash`. `nix/package.nix` produit `teubby`. `flake.nix` expose `packages.default`, `nixosModules.default` et un `devShell` avec go, gopls et yt-dlp. Les entrées `nixpkgs` sont figées dans `flake.lock`, et `yt-dlp` vient de `nixpkgs-unstable`.

#### 33. `nix/module.nix` (Create)

*   **Type / Scope** : module NixOS.
*   **Proposed Changes** :
    *   Options `services.teubby.{enable, publicOrigin, listenAddr, oidc.{issuer, clientId, clientSecretFile}, admins, settings}`.
    *   Service systemd avec `DynamicUser=true`, `StateDirectory=teubby`, `ProtectSystem=strict`, `ProtectHome=true`, `PrivateTmp=true`, `NoNewPrivileges=true`, `RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX`, `LoadCredential` pour le secret OIDC, et `Restart=always`.
    *   `TEUBBY_YTDLP_PATH` pointe vers `yt-dlp` de `nixpkgs-unstable`.
    *   Un timer quotidien lance `teubby backup`, avec 7 copies conservées.
    *   Option séparée `services.teubby.kiosk.{enable, url}` : utilisateur dédié, autologin, Chromium avec `--kiosk --autoplay-policy=no-user-gesture-required --user-data-dir=/var/lib/teubby-kiosk` sur l'URL du lecteur.

#### 34. `cmd/teubby/main.go` : sous-commande `backup` (Create, même fichier que le n°2)

*   **Type / Scope** : sauvegarde.
*   **Proposed Changes** : `teubby backup <dst>` appelle `Store.Backup`, puis purge les `plays` plus anciens que la rétention.

#### 35. `README.md` (Create)

*   **Type / Scope** : documentation d'exploitation.
*   **Proposed Changes** :
    *   Rôle du projet, architecture en 10 lignes.
    *   Déploiement NixOS (exemple de config), création d'un lecteur (`teubby player create`) et login du kiosque.
    *   Variables d'environnement.
    *   Procédure « la musique s'est arrêtée » : `/healthz`, salle en pause ? lecteur en ligne ? version de `yt-dlp`, journaux `journalctl -u teubby`.
    *   Mise à jour de `yt-dlp` par `nix flake update`.

#### 36. `.gitignore` (Create)

*   **Type / Scope** : configuration git.
*   **Proposed Changes** : ignore `result`, `*.db`, `*.db-*`, `*.bak-*`, `.env`.

### Verification Plan

*   **Compilation/Build** : `go build ./...` et `nix build`.
*   **Unit Tests** : `go test -race ./...`.
*   **Fuzzing** : `go test -fuzz=FuzzParse -fuzztime=60s ./internal/track`, en CI et avant chaque merge qui touche `urlparse.go`.
*   **Static Analysis & Linting** : `go vet ./...`, `staticcheck ./...`, `govulncheck ./...`.
*   **Test Coverage Requirement** : 85 % de lignes ou plus sur `internal/room`, `internal/track` et `internal/auth`. Pas d'objectif sur les autres paquets.
*   **E2E/Integration** (manuel, sur le PC de la salle, avant la mise en service) :
    1.  Login OIDC réel, puis ajout d'une vidéo YouTube et d'un morceau SoundCloud : les deux jouent sur le kiosque.
    2.  Trois comptes de test : l'ordre suit le tour de rôle (A1, B1, A2).
    3.  Vidéo dont l'intégration est interdite : refusée à l'ajout ou marquée en échec, et la rotation avance.
    4.  Câble réseau du PC débranché 60 s : la lecture continue, l'état est juste à la reconnexion, pas de double lecture.
    5.  `systemctl restart teubby` en plein morceau : le morceau finit, puis le suivant joue. Aucune file n'est vidée.
    6.  Coupure de courant du PC : le kiosque redémarre et rejoue sans intervention.
    7.  Téléphone verrouillé 3 min : la file est vidée et la notice s'affiche au retour.
    8.  Journée complète (9 h – 19 h) : aucune intervention, mémoire du navigateur stable grâce aux rechargements.
    9.  Lecteur révoqué : sa connexion est coupée en moins de 5 s.
*   **Revue de sécurité** : `/security-review` puis relecture humaine de `internal/auth/`, `internal/track/urlparse.go`, `internal/track/resolver.go` et `internal/ws/hub.go` avant le premier déploiement.

--------------------------------------------------------------------------------

*Drafted with EGM*
