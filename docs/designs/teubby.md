# Teubby : file équitable pour un watch together de bureau

*   **Author:** Abel Chartier
*   **Status:** Proposed (revu le 2026-12-09, correctifs Goldfish appliqués)
*   **Date:** 2026-12-09

## Overview

Teubby fait jouer sur l'écran et les enceintes d'une salle de bureau des morceaux et des vidéos YouTube et SoundCloud. Les personnes présentes les ajoutent depuis leur téléphone ou leur ordinateur en collant un lien. Chaque personne a sa propre file. Le serveur prend un morceau dans chaque file, à tour de rôle, pour que personne ne monopolise la salle.

Le système a trois parties :

*   **Serveur (Go)** : il tourne sur un serveur interne, derrière l'OIDC de l'entreprise. C'est la seule source de vérité pour les files, l'ordre de passage, les droits et les votes.
*   **Lecteur** : une page web ouverte en plein écran (navigateur en mode kiosque) sur le PC de la salle. Elle lit le morceau dans l'iframe officielle YouTube ou SoundCloud. C'est la seule sortie son de la salle.
*   **Client** : la même application web, sur l'appareil de chaque personne. On s'en sert pour gérer sa file, voter et voir ce qui joue. Elle peut aussi afficher la vidéo en miroir, sans le son.

Public : une vingtaine de collègues de confiance, dans une seule salle. Quelques personnes maintiennent le projet sur leur temps libre.

Le front (pages client et lecteur) est produit à part par l'auteur, avec un outil de génération. Ce document fixe le contrat que ce front doit respecter : messages WebSocket, routes HTTP et comportement attendu de chaque page.

## The Problem

L'équipe utilise aujourd'hui pubby.club, un service de watch party. Il pose trois problèmes :

1.  **La file n'est pas équitable.** pubby n'a qu'une file commune. Celui qui ajoute dix morceaux d'un coup occupe la salle pendant 40 minutes. L'équipe veut que chacun passe à son tour.
2.  **Le front devient incohérent.** pubby fait jouer la vidéo dans chaque navigateur et essaie de les synchroniser. Les états divergent : un client affiche un morceau, un autre en affiche un autre, une commande semble ignorée.
3.  **Le lecteur de la salle plante.** Le PC branché aux enceintes fait tourner pubby dans un navigateur pendant des heures, puis finit par se bloquer ou décrocher.

Solution proposée : un serveur qui décide seul de l'ordre de passage, et **un seul lecteur qui sort le son**. Les autres appareils envoient des commandes et affichent l'état. Ils ne jouent jamais le son, donc il n'y a pas de synchronisation audio à maintenir. Le lecteur reste un navigateur, mais il n'a qu'un rôle : lire le morceau que le serveur lui donne et rendre compte. Il se recharge régulièrement pour limiter la dégradation sur la durée.

## Goals

*   **Un tour de rôle vérifiable.** Le prochain morceau vient toujours de la personne suivante dans la rotation qui a une file non vide. Exemple de référence : A a 2 morceaux, B en a 1, C aucun. L'ordre joué est A1, B1, A2.
*   **Un état unique.** Chaque client connecté affiche le même morceau en cours et la même rotation, au plus 2 s après chaque changement.
*   **Le lecteur tient une journée sans intervention.** Le PC joue de 9 h à 19 h sans qu'on le redémarre. Une coupure réseau ou un plantage du navigateur se rattrape seul en moins d'une minute. Un onglet figé est signalé aux admins en moins de 30 s.
*   **Les échecs sont visibles.** Un morceau qui ne peut pas être lu (intégration interdite, vidéo supprimée) est marqué en échec. Son auteur voit la raison et la rotation avance.
*   **La salle a le contrôle.** Tout le monde peut voter pour passer le morceau en cours. Le propriétaire du morceau et les admins le passent sans vote.
*   **L'accès est réservé.** Seules les personnes authentifiées par l'OIDC de l'entreprise accèdent au service. Le lecteur a sa propre identité, limitée à « recevoir un morceau et rendre compte ».
*   **La maintenance est faible.** Un serveur Go en un seul binaire, une seule application web pour le lecteur et les clients, un seul fichier SQLite. Objectif : moins de 2 h de maintenance par mois une fois le système stabilisé.

## Non-Goals

*   **Plusieurs salles.** La v1 gère une seule salle.
*   **Collègues à distance avec le son.** La v1 ne le permet pas (voir Future Improvements).
*   **Son sur les appareils personnels.** Le miroir vidéo est toujours muet. Plusieurs sources de son dans la même pièce produisent de l'écho.
*   **Pondération par durée.** Le tour de rôle compte en morceaux, pas en minutes. La limite de 10 minutes reste une règle entre collègues, que le système n'applique pas.
*   **Conserver la file après un départ.** Voir la section Présence.
*   **Recherche dans l'interface.** On ajoute un morceau en collant un lien.
*   **Lecture hors iframe officielle.** Pas de lecture d'un flux extrait par `yt-dlp`, pas de proxy vidéo. Une vidéo dont l'intégration est interdite est refusée ou marquée en échec.
*   **Contourner les pubs YouTube dans le code.** Ce que fait le navigateur du kiosque relève de l'exploitation (voir Open Questions).
*   **Réordonner sa file, historique visible, contrôle du volume.** Reportés.
*   **Applications natives.** Le client est une page web.

## Critical User Journeys (CUJs)

### CUJ 1 : ajouter un morceau et attendre son tour

*   **Given** : Alice est connectée par l'OIDC. La rotation, dans l'ordre de passage, est [Chloé, Bob]. Bob vient d'être servi : son morceau joue et il est passé en fin de liste. Chloé et Bob ont chacun 2 morceaux en file.
*   **When** : Alice colle un lien YouTube.
*   **Then** : le serveur valide le lien et affiche le titre et la durée. Alice est insérée juste avant le dernier membre de la liste, donc avant Bob, qui vient de jouer : la rotation devient [Chloé, Alice, Bob]. Son écran affiche « dans 2 morceaux ». Son morceau joue après celui de Chloé.

### CUJ 2 : passer un morceau par vote

*   **Given** : 8 personnes présentes. Le morceau en cours appartient à David.
*   **When** : 4 personnes autres que David votent pour le passer.
*   **Then** : le seuil `max(2, ceil(0.5 × 7)) = 4` est atteint. Le lecteur reçoit `stop`, le morceau suivant de la rotation démarre et les votes repartent à zéro.

### CUJ 3 : quelqu'un s'en va

*   **Given** : Emma a 3 morceaux en file, et le morceau en cours est le sien.
*   **When** : elle ferme son portable et ne revient pas.
*   **Then** : après 150 s sans connexion, elle sort de la rotation et ses 3 morceaux sont supprimés. Le morceau en cours va jusqu'au bout. Si elle revient avant un redémarrage du serveur, elle voit « ta file a été vidée ».

### CUJ 4 : le lecteur décroche

*   **Given** : un morceau joue. Le réseau du PC de la salle coupe pendant 60 s.
*   **When** : le réseau revient.
*   **Then** : la lecture n'a pas été interrompue. Le lecteur se reconnecte et envoie `hello{play_id, status: playing}`. Le serveur voit que c'est le même morceau et ne fait rien. Pendant la coupure, les clients affichent « lecteur hors ligne », puis l'état normal.

### CUJ 5 : une vidéo ne peut pas être lue

*   **Given** : le prochain morceau de Farid est une vidéo dont l'intégration a été interdite après l'ajout.
*   **When** : le lecteur reçoit `play` et l'iframe renvoie l'erreur 150.
*   **Then** : le lecteur envoie `failed{code: 150}`. Le morceau est marqué en échec et Farid voit « non intégrable, passé ». Le tour de Farid est consommé et la rotation avance. Au troisième échec de contenu consécutif, la salle se met en pause et les admins connectés reçoivent une `notice`.

## Technical Plan (Architecture)

### Vue d'ensemble des composants

```text
                    ┌───────────── OIDC entreprise
                    │  (authorization code + PKCE)
                    ▼
┌──────────────────────────────────────────────────────────────┐
│ Serveur Go (un binaire, serveur interne, derrière proxy TLS) │
│                                                              │
│  auth ── sessions (cookie) ──┐                               │
│                              ▼                               │
│  hub WebSocket ◄──────► Room (1 goroutine, possède l'état)   │
│                              │        ▲                      │
│                              ▼        │                      │
│                        store SQLite   resolver (yt-dlp :     │
│                                       métadonnées)           │
└──────────▲───────────────────────▲───────────────────────────┘
           │ WS (JSON)             │ WS (JSON)
┌──────────┴─────────┐   ┌─────────┴─────────────────────────┐
│ Client (téléphone, │   │ Lecteur (PC de la salle, Chromium │
│ portable) : file,  │   │ en kiosque) : iframe YouTube /    │
│ votes, miroir muet │   │ SoundCloud, seule sortie son      │
└────────────────────┘   └───────────────────────────────────┘
```

Paquets Go : `internal/config`, `internal/store`, `internal/auth`, `internal/track`, `internal/room`, `internal/ws`, `internal/httpapi`, `web`, `cmd/teubby`.

### Principes

1.  **Le serveur est la seule source de vérité.** Chaque changement passe par la Room, qui l'enregistre puis diffuse un nouvel état complet. Les clients n'ont pas d'état propre.
2.  **Une goroutine possède l'état de la salle.** Les commandes (WebSocket, minuteurs) arrivent sur un canal et sont traitées une par une. Il n'y a ni verrou sur l'état ni course entre deux votes ou deux fins de morceau. Les opérations lentes (appel à `yt-dlp`) se font **hors** de cette goroutine, dans celle de la connexion. Le résultat arrive ensuite sous forme de commande, et la Room revérifie ses conditions (rotation, limite de 30 morceaux).
3.  **Chaque lecture porte un `play_id`.** Le serveur génère un identifiant aléatoire de 128 bits à chaque ordre `play`. Tout message du lecteur et tout vote qui portent un autre `play_id` que la lecture en cours sont ignorés. Les doublons, les messages en retard et ceux d'un onglet rechargé n'ont donc aucun effet.
4.  **État complet, pas d'événements à rejouer.** À chaque connexion et à chaque changement, le serveur envoie l'état complet. Le client affiche le dernier `state` reçu sur sa connexion en cours. Un WebSocket livre les messages dans l'ordre, donc aucun numéro de séquence n'est nécessaire.
5.  **Chaque connexion traite ses messages un par un.** Une connexion a au plus un appel `yt-dlp` en cours.

### Modèle de données (SQLite)

Pilote `modernc.org/sqlite` (nom de driver `"sqlite"`), en Go pur, sans cgo. Les PRAGMA passent par le DSN pour s'appliquer à toutes les connexions du pool :
`file:<path>?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_txlock=immediate`.

| Table | Rôle |
|---|---|
| `users` | Un enregistrement par personne, créé ou mis à jour à chaque login. `is_admin` sert à l'affichage. Les droits sont recalculés depuis la config. |
| `sessions` | Sessions navigateur, de type `user` ou `player`. Seul le hash de l'identifiant est stocké. |
| `players` | Lecteurs créés par la CLI. Seul le hash du jeton est stocké. |
| `tracks` | Cache des métadonnées, indexé par clé canonique (`yt:<id>`, `sc:<id>`). Jamais l'URL saisie par l'utilisateur. |
| `queue_items` | Files personnelles. Supprimées quand la personne part. |
| `rotation` | Membres de la rotation, dans l'ordre de passage (`position`). |
| `room` | Une seule ligne : lecture en cours, pause, compteur d'échecs. |
| `plays` | Historique minimal, conservé 90 jours : diagnostic, succès et classement du mois (visible par la salle). |

Le schéma complet est dans le plan d'implémentation (fichier n°6).

Rien de ce qui suit n'est persisté : présence, connexions WebSocket, votes en cours, notices en attente. Après un redémarrage, les votes en cours sont perdus et repartent à zéro. La présence se reconstruit à mesure que les clients se reconnectent (voir Présence).

### Rotation

*   La rotation est une **liste ordonnée** de membres. Le premier de la liste est le prochain servi.
*   **Morceau suivant** : on parcourt la liste depuis le début et on prend le premier membre dont la file n'est pas vide. On retire son premier morceau et ce membre passe **en fin de liste**. Si sa file est maintenant vide, il sort de la rotation.
*   **Entrée dans la rotation** : quand une personne ajoute un morceau alors qu'elle n'est pas dans la liste. Elle est insérée **juste avant le dernier membre**. Le dernier membre est celui qui vient d'être servi, donc l'arrivant passe en fin du tour en cours. Si la liste est vide, l'arrivant en est le seul membre.
*   **Sortie de la rotation** : file vide, clic sur « je pars », fin du délai de présence, ou un admin qui vide la file. Le membre est retiré de la liste. Si le morceau en cours lui appartient, il va jusqu'au bout.
*   **Un tour** : chaque membre présent au début du tour est servi une fois.
*   **Ce qui consomme un tour** : un morceau joué, passé ou en échec de contenu. Un morceau retiré par son auteur **avant** d'avoir été joué ne consomme rien. Un `timeout` ne consomme rien non plus : le morceau revient en tête de la file de son propriétaire.
*   **Toutes les files vides** : la salle est au repos. Le premier ajout déclenche une lecture.

Cas de test de référence :
*   A (2 morceaux), B (1), C (0) : on obtient A1, B1, A2.
*   Le propriétaire du morceau en cours sort de la rotation : l'ordre suivant ne saute personne.
*   La dernière personne servie part pendant son morceau : le morceau finit, et le suivant vient du premier membre de la liste.

### Présence

*   Une personne est **présente** si elle a au moins une connexion WebSocket ouverte.
*   Quand sa dernière connexion se ferme, un minuteur démarre, réglé par `TEUBBY_PRESENCE_GRACE` (150 s par défaut). Si elle se reconnecte avant la fin, le minuteur est annulé. Sinon, elle sort de la rotation et sa file est supprimée. Le morceau en cours, s'il est à elle, va jusqu'au bout.
*   Le serveur envoie un ping WebSocket toutes les 20 s et ferme une connexion qui ne répond pas sous 40 s.
*   **Après un redémarrage du serveur**, chaque membre de la rotation repart avec un délai complet. On évite ainsi de vider toutes les files d'un coup.
*   Le client affiche le délai et son statut (« dans la rotation », « déconnecté : retiré dans 1 min 40 »).
*   Risque accepté par l'auteur : sur téléphone, un écran verrouillé ferme le WebSocket. Au bout de 150 s, la file est vidée (voir Risks & Mitigations).

### Vote pour passer

*   Seules les personnes présentes votent, une voix par `play_id`. On peut retirer son vote. Les votes d'une personne qui sort de la rotation ou qui n'est plus présente ne comptent plus : le compte est le nombre de votants encore présents.
*   Seuil : `max(TEUBBY_VOTE_MIN, ceil(TEUBBY_VOTE_RATIO × présents hors propriétaire))`. Par défaut, le minimum vaut 2 et le ratio 0.5. Le seuil et le compte sont réévalués à chaque changement de présence. Si le compte atteint le nouveau seuil, le morceau est passé.
*   Si moins de `TEUBBY_VOTE_MIN` personnes sont présentes hors propriétaire, aucun vote ne peut aboutir. Seuls le propriétaire et les admins peuvent alors passer le morceau.
*   Le propriétaire du morceau et les admins le passent immédiatement (`skip`).
*   Quand le seuil est atteint, la Room envoie `stop` au lecteur, enregistre `end_reason=voted` et lance le morceau suivant.

### Pause de la salle

*   Quand la salle est en pause, aucun nouveau morceau ne démarre. Le morceau en cours va jusqu'au bout. Les files et la rotation restent modifiables.
*   La pause est déclenchée par un admin (`admin.pause`) ou par le disjoncteur. Seul un admin la lève (`admin.resume`).

### Validation des morceaux (entrée non fiable, revue de sécurité obligatoire)

Chemin d'un lien collé par un utilisateur :

1.  **Analyse syntaxique en Go**, selon une liste blanche d'hôtes et une table de règles par hôte (fichier n°13). Toute URL hors règles est refusée **avant** d'appeler un outil externe.
2.  **Extraction d'une référence** `(source, identifiant, URL canonique)`. L'URL canonique est reconstruite à partir de l'identifiant validé.
3.  **Métadonnées** : `yt-dlp` est appelé sur l'URL canonique uniquement, sans shell, avec `--` avant l'argument. Résultat mis en cache dans `tracks`.
4.  **Refus** dans ces cas : direct ou première, intégration interdite, durée absente, extrait SoundCloud de 30 s. Au-delà de 10 min, un avertissement s'affiche sans bloquer.
5.  **Stockage** de la clé canonique et des métadonnées. Le lecteur ne reçoit que la source et l'identifiant.

`yt-dlp` ne sert qu'à l'ajout. S'il casse, on ne peut plus ajouter de morceaux. La lecture de ceux déjà en file continue, puisqu'elle passe par les iframes officielles.

### Lecteur

*   **Identité** : un admin crée un lecteur avec la CLI (`teubby-ctl player create <nom>`). Elle génère un jeton aléatoire de 256 bits, l'affiche une seule fois et ne stocke que son hash. Sur le PC, on ouvre `/player/login` et on colle le jeton. Le serveur pose alors un cookie de session lecteur valable 365 jours, sans prolongation. Un navigateur ne peut pas ajouter d'en-tête `Authorization` à un WebSocket, d'où le cookie.
*   **Révocation** : `teubby-ctl player revoke <id>` pose `revoked_at` et supprime les sessions du lecteur en base. La CLI tourne dans un autre processus, donc le serveur vérifie lui-même : toutes les 5 s, il relit en base la session et `revoked_at` du lecteur connecté. S'il est révoqué, il ferme la connexion (code 4003 `revoked`). La même vérification s'applique aux sessions utilisateur supprimées.
*   **Droits** : une session lecteur peut seulement ouvrir `/ws/player` et rendre compte. Elle n'a accès à aucune route utilisateur ou admin, et l'inverse vaut aussi.
*   **Un seul lecteur actif** : si un deuxième lecteur se connecte, le serveur ferme le précédent (code 4001 `replaced`). Un lecteur fermé avec 4001 ne se reconnecte pas et affiche « remplacé ». Sans cette règle, deux onglets se remplaceraient en boucle.
*   **Machine à états** côté page : `idle → loading → playing → ended | idle`. `stop` est accepté à tout moment.
*   **Comptes rendus** :
    *   `started` dès que l'iframe passe en lecture ;
    *   `progress` toutes les 5 s, avec la position ;
    *   `ended` à la fin ;
    *   `failed` avec le code d'erreur de l'iframe. Pour YouTube : 2 (paramètre invalide), 5 (erreur HTML5), 100 (vidéo introuvable), 101 et 150 (intégration interdite), 153 (configuration du lecteur ou Referer, à vérifier). Pour SoundCloud, le widget ne renvoie pas de code : le lecteur envoie `failed{code: "sc_error"}`.
*   **Délais côté serveur** :
    *   sans `started` dans le délai `TEUBBY_START_TIMEOUT` (45 s) après `play`, c'est un `timeout`. Le morceau revient en tête de la file de son propriétaire, ne consomme pas son tour et ne compte pas pour le disjoncteur. Le délai est large pour laisser passer une pub. Si les pubs durent plus longtemps, on augmente la valeur ;
    *   sans `progress` pendant `TEUBBY_STALL_TIMEOUT` (30 s) alors que le lecteur est connecté et en lecture, la Room marque le lecteur `stalled` dans `state.room` et dans `/healthz`, et envoie une `notice` `player_stalled` aux admins connectés. Rien n'est relancé automatiquement : un onglet figé ne lirait pas l'ordre.
*   **Disjoncteur** : après `TEUBBY_FAILURE_BREAKER` (3) échecs de contenu consécutifs (`failed{code}`), la salle passe en pause et les admins connectés reçoivent une `notice` `breaker_tripped`. Un `started` remet le compteur à zéro.
*   **Rechargement** : à chaque `ended`, si plus de `TEUBBY_PLAYER_RELOAD` (4 h) se sont écoulées depuis le dernier `hello`, le serveur envoie `reload` au lieu du morceau suivant. Le lecteur recharge sa page, envoie `hello{status: idle}` et reçoit le morceau suivant.
*   **Reconnexion** : délai croissant de 1 à 30 s, avec un peu d'aléa. Une coupure réseau n'arrête pas la lecture en cours.
*   **Kiosque** : Chromium avec `--kiosk --autoplay-policy=no-user-gesture-required` et un profil dédié, lancé dans `cage` par un service systemd avec `Restart=always`. Ça couvre le plantage du navigateur. La question des pubs reste ouverte (voir Open Questions).

### Client et miroir

*   Le client affiche l'état reçu : le morceau en cours (titre, propriétaire, temps restant), sa propre file, sa position (« dans N morceaux »), l'ordre de la rotation, la progression du vote, son statut de présence et les échecs qui le concernent.
*   **Miroir muet** (en option, désactivé par défaut) : iframe `youtube-nocookie.com` avec `mute=1`. Position cible = `now.position_s + (server_time − now.position_at)`, toutes les valeurs venant de l'horloge du serveur (`state.server_time`). Le client corrige l'écart entre son horloge et `server_time` au moment de la réception, et se recale si l'écart dépasse 2 s. Pour les morceaux SoundCloud, il affiche la pochette.

### Protocole WebSocket

Deux routes : `/ws/client` (session utilisateur) et `/ws/player` (session lecteur). À l'ouverture, le serveur vérifie d'abord la session (sinon 401), puis que l'en-tête `Origin` est exactement l'origine publique configurée (sinon 403). Les messages sont des objets JSON `{"v":1,"type":"...", ...}`. Seule la version courante est acceptée. Une autre version reçoit `incompatible_version`, la connexion est fermée et la page se recharge. Un message fait au plus 16 Ko. Au-delà de 10 messages par seconde, la connexion est fermée.

**Serveur → client**

| `type` | Contenu |
|---|---|
| `state` | `server_time`, `me{sub, name, is_admin, in_rotation, grace_remaining_s?}`, `now{play_id, track, owner, position_s, position_at}` ou `null`, `rotation[{sub, name, queue_len}]` dans l'ordre de passage, `my_queue[{item_id, track}]`, `vote{count, threshold, voters[], i_voted}`, `room{paused, player_online, player_stalled}` |
| `notice` | `level` (info, warn ou error), `code`, `message`. Codes : `track_failed`, `queue_cleared`, `player_stalled`, `breaker_tripped`, `long_track` |
| `error` | `request_id`, `code`, `message` (codes : voir fichier n°31) |

**Client → serveur**

| `type` | Champs | Droits |
|---|---|---|
| `queue.add` | `request_id`, `url` | tout utilisateur |
| `queue.remove` | `request_id`, `item_id` | propriétaire de l'item, ou admin |
| `vote.skip` / `vote.unskip` | `play_id` | utilisateur présent, non propriétaire |
| `skip` | `play_id` | propriétaire du morceau, ou admin |
| `leave` | — | soi-même |
| `admin.pause` / `admin.resume` | — | admin |
| `admin.clear_queue` | `user_sub` | admin |

**Serveur → lecteur** : `play{play_id, source, source_id, start_s}`, `stop{play_id}`, `reload{}`.

**Lecteur → serveur** : `hello{play_id?, status: playing|ended|idle, position_s?}`, `started{play_id}`, `progress{play_id, position_s}`, `ended{play_id}`, `failed{play_id, code}`.

**Réconciliation au `hello`** (le lecteur envoie `hello` à chaque connexion) :

| Lecteur annonce | Action du serveur |
|---|---|
| même `play_id` que la lecture en cours, `playing` | rien |
| même `play_id`, `ended` | clôt le morceau (`eof`), lance le suivant |
| tout autre cas, alors qu'un morceau est en cours (onglet rechargé ou planté, `play_id` absent ou périmé) | `play` du morceau en cours avec `start_s` = dernière position reçue dans `progress` |
| tout autre cas, sans morceau en cours | `play` du suivant si une file n'est pas vide, sinon rien |

### Authentification des utilisateurs (revue de sécurité obligatoire)

*   Flux authorization code + PKCE S256 avec `coreos/go-oidc/v3` et `golang.org/x/oauth2` (`GenerateVerifier`, `S256ChallengeOption`, `VerifierOption`). Scopes `openid profile email`. `state` et `nonce` sont aléatoires, stockés dans un cookie court, et vérifiés au retour.
*   L'`id_token` est vérifié : signature, `iss`, `aud`, `exp`, puis `nonce`. On conserve `sub`, `name`, `email` et `email_verified`.
*   Session : identifiant aléatoire de 256 bits dans un cookie HttpOnly, Secure, SameSite=Lax. Seul son hash est stocké. Elle dure 7 jours et se prolonge à l'usage, sans dépasser **30 jours** au total. Il faut ensuite repasser par l'OIDC.
*   **Admins** : la config liste des `sub`, et des e-mails acceptés seulement si `email_verified` est vrai. Les droits admin sont **recalculés depuis la config à chaque commande**. Retirer quelqu'un de la config lui retire ses droits immédiatement.
*   **CSRF** : les `POST` HTTP (déconnexion, login lecteur) exigent un jeton. Les pages sont rendues par `html/template`, avec le jeton dans `<meta name="csrf-token">`, et le JS externe le lit. Sur le WebSocket, c'est le contrôle d'`Origin` qui protège.
*   Déconnexion : la session est supprimée côté serveur et ses connexions WebSocket sont fermées.

### Configuration et exploitation

*   Configuration par variables d'environnement (liste complète au fichier n°3). Les secrets se lisent dans des fichiers.
*   **Déploiement** : le serveur tourne sur une machine interne, derrière un reverse proxy TLS. Il écoute sur `127.0.0.1` et lit `X-Forwarded-For` uniquement si la requête vient d'un proxy listé dans `TEUBBY_TRUSTED_PROXIES`. Le PC de la salle ne fait tourner que le kiosque. Deux modules NixOS : `services.teubby` pour le serveur, `services.teubby-kiosk` pour le PC.
*   Le service tourne sous un utilisateur système fixe `teubby`. La CLI `teubby-ctl` exécute le binaire sous cet utilisateur, pour que la base reste lisible et modifiable par le service.
*   `yt-dlp` et `deno` (runtime JavaScript requis par les versions récentes de `yt-dlp` pour YouTube, à vérifier) viennent de `nixpkgs-unstable`, mis à jour par le cycle du flake.
*   Logs structurés (`log/slog`) pour chaque changement de file, vote, lecture et échec, avec `play_id` et `sub`.
*   `/healthz` : état de la base, lecteur en ligne ou non, lecteur figé ou non, nombre d'échecs consécutifs. Sans authentification, et sans donnée utilisateur ni numéro de version.
*   **Sauvegardes** :
    *   `teubby backup` fait chaque jour un `VACUUM INTO backups/teubby-YYYYMMDD.db` et garde 7 copies ;
    *   avant chaque migration de schéma, un `VACUUM INTO <db>.bak-<version>` est fait, et la migration échoue si ce fichier existe déjà.

### Dépendances nouvelles

| Dépendance | Raison |
|---|---|
| `github.com/coder/websocket` | La bibliothèque standard Go ne gère pas WebSocket. |
| `github.com/coreos/go-oidc/v3` | Vérification de l'`id_token` et découverte OIDC. |
| `golang.org/x/oauth2` | Flux authorization code + PKCE. |
| `modernc.org/sqlite` | SQLite sans cgo. |
| `yt-dlp`, `deno` (binaires externes) | Métadonnées des morceaux. |

## Alternatives Considered

### Alternative A : continuer avec pubby.club

*   **Pros** : déjà en place, rien à maintenir, plusieurs sources, rôles et permissions.
*   **Cons** : une file commune sans équité. La lecture synchronisée sur chaque client donne un front incohérent. Le PC de la salle plante après des heures. Le service est fermé, limité à 15 personnes en gratuit.
*   **Reason for Rejection** : Rejeté par l'auteur. La file n'est pas équitable, et les deux autres problèmes viennent de l'architecture de pubby, qu'on ne peut pas modifier.

### Alternative B : Spotify Jam ou Festify

*   **Pros** : rien à héberger, file collaborative, votes (Festify).
*   **Cons** : catalogue Spotify uniquement, comptes Spotify obligatoires, pas de vidéo, pas de tour de rôle par personne.
*   **Reason for Rejection** : Rejeté par l'auteur. L'équipe veut YouTube et SoundCloud.

### Alternative C : MPD ou Mopidy (avec Mopidy-Party, Iris, Mopidy-YouTube)

*   **Pros** : lecteurs éprouvés, plusieurs clients, extensions YouTube et SoundCloud.
*   **Cons** : une seule file globale. Mopidy-YouTube suit `yt-dlp` avec retard. GStreamer est lourd. Pas de vidéo.
*   **Reason for Rejection** : Rejeté par l'auteur. Audio seulement, et le code pour relier l'outil à nos besoins serait aussi gros qu'un serveur dédié.

### Alternative D : Navidrome ou Jellyfin en mode jukebox

*   **Pros** : lecture côté serveur et API existantes.
*   **Cons** : uniquement une bibliothèque locale.
*   **Reason for Rejection** : Rejeté par l'auteur. Pas de YouTube ni de SoundCloud.

### Alternative E : étendre CyTube, SyncTube ou Raveberry

*   **Pros** : CyTube et SyncTube sont des watch parties qu'on peut héberger soi-même, qui lisent déjà via des iframes, avec playlist et permissions. Raveberry gère YouTube, SoundCloud et les votes.
*   **Cons** : a priori pas de tour de rôle par personne. Stack Node.js ou Django + Mopidy, alors que le serveur est en Go. CyTube et SyncTube synchronisent la lecture sur chaque client, le modèle qui posait problème avec pubby. Il faudrait aussi ajouter l'OIDC.
*   **Reason for Rejection** : Rejeté par l'auteur **sans évaluation**. C'est un risque accepté (voir Risks & Mitigations).

### Alternative F : lecteur natif (agent Go + mpv + yt-dlp sur le PC)

*   **Pros** : pas de pubs, toutes les vidéos se lisent, pas de navigateur ouvert pendant des heures.
*   **Cons** : la lecture dépend de `yt-dlp`, qui casse quand YouTube change. Un deuxième binaire et un module NixOS de plus. Un blocage anti-bot sur l'IP du bureau arrêterait la lecture.
*   **Reason for Rejection** : Rejeté par l'auteur. Un lecteur web est plus simple à écrire et à déployer. Hypothèse non mesurée : l'API IFrame officielle change moins souvent que les extracteurs de `yt-dlp`.

### Alternative G : lecteur web avec un flux relayé par le serveur

*   **Pros** : pas de pubs, le lecteur reste une page web.
*   **Cons** : tout le trafic vidéo passe par le serveur. On cumule la fragilité de `yt-dlp` et celle du navigateur. Exposition plus forte vis-à-vis des conditions d'utilisation.
*   **Reason for Rejection** : Rejeté par l'auteur. Cette option additionne les inconvénients des deux autres.

### Alternative H : SSE + HTTP au lieu de WebSocket

*   **Pros** : uniquement la bibliothèque standard, commandes en HTTP classique, reconnexion automatique.
*   **Cons** : deux chemins (état et commandes), un `POST` par événement du lecteur, et des proxys qui mettent le flux en tampon.
*   **Reason for Rejection** : Rejeté par l'auteur. Un seul canal dans les deux sens est plus simple pour le lecteur et pour mesurer la présence.

### Alternative I : reverse proxy OIDC (oauth2-proxy)

*   **Pros** : pas de code OIDC, de CSRF ni de sessions utilisateur dans l'application. `services.oauth2-proxy` existe sous NixOS.
*   **Cons** : un composant de plus à configurer. L'application doit être injoignable hors du proxy. Il faut une route exemptée pour le lecteur.
*   **Reason for Rejection** : Rejeté par l'auteur, qui préfère l'OIDC intégré à l'application. Le prix est du code d'authentification soumis à une revue de sécurité.

### Alternative J : un seul secret lecteur dans la config, sans CLI

*   **Pros** : pas de table `players`, pas de CLI, pas de limite de tentatives par IP.
*   **Cons** : un seul lecteur, révoqué en changeant le secret puis en redémarrant le service.
*   **Reason for Rejection** : Rejeté par l'auteur, qui préfère une CLI pour gérer les lecteurs.

### Alternative K : file conservée au départ (retrait doux)

*   **Pros** : un téléphone en veille ne fait pas perdre la file.
*   **Cons** : un deuxième état (« sauté mais file gardée ») et un deuxième minuteur.
*   **Reason for Rejection** : Rejeté par l'auteur. La file doit refléter les gens présents. Le risque est accepté.

### Alternative L : équité pondérée par la durée jouée

*   **Pros** : un morceau de 9 min ne coûte pas autant qu'un morceau de 2 min. La règle des 10 min devient inutile.
*   **Cons** : plus difficile à expliquer (« pourquoi ce n'est pas mon tour ? »).
*   **Reason for Rejection** : Rejeté par l'auteur. Le tour de rôle simple suffit entre collègues.

### Alternative M : instantané JSON au lieu de tables

*   **Pros** : environ 5 méthodes de store au lieu de 25.
*   **Cons** : requêtes de diagnostic moins pratiques, et le schéma reste implicite.
*   **Reason for Rejection** : Rejeté par l'auteur, qui préfère des tables.

## Risks & Mitigations

| Risque | Impact | Probabilité | Mitigation |
|---|---|---|---|
| `yt-dlp` cassé par un changement de YouTube | Plus d'ajout possible. La lecture continue. | Élevée, plusieurs fois par an | Mise à jour via `nixpkgs-unstable`. Erreur `resolver_unavailable` visible dans l'interface. |
| Blocage anti-bot sur l'IP du serveur | Plus d'ajout YouTube | Moyenne | Serveur sur le réseau du bureau, appels limités. Pas de cookies de compte par défaut. |
| Pubs YouTube plus longues que `TEUBBY_START_TIMEOUT` | Timeout. Le morceau revient en tête de file, sans perte. | Moyenne | Augmenter la valeur. Décider d'un bloqueur dans le kiosque (Open Questions). |
| Onglet du kiosque figé ou dégradé | Silence jusqu'à une intervention | Faible à moyenne | Rechargement toutes les 4 h, `Restart=always`, état `stalled` et `notice` aux admins. |
| File vidée sur téléphone (écran verrouillé plus de 150 s) | La personne doit tout remettre | Élevée | **Risque accepté par l'auteur.** Délai affiché dans le client. |
| Perte du fichier SQLite | Files et historique perdus | Faible | `VACUUM INTO` quotidien avec 7 copies, copie avant chaque migration. |
| Instance unique | Service indisponible pendant un redémarrage | Faible | Systemd `Restart=always`. Le morceau en cours finit sans serveur. |
| Rejet de l'Alt. E non vérifié | Du code écrit pour rien si un outil existant convenait | Inconnue | **Risque accepté par l'auteur.** Une évaluation d'1 h reste possible à tout moment. |

## Non-Functional Requirements

### Sécurité et vie privée

Une revue de sécurité est obligatoire avant le premier déploiement pour : `internal/auth/`, `internal/track/urlparse.go`, `internal/track/resolver.go`, `internal/ws/hub.go`.

| Acteur | Menace | Mesure |
|---|---|---|
| Collègue authentifié | URL piégée pour injecter des options dans `yt-dlp` (`--exec`) ou lire des fichiers locaux | Liste blanche et règles par hôte en Go. URL canonique reconstruite. `--` avant l'argument, pas de shell, `--ignore-config`. |
| Collègue authentifié | Inonder le serveur d'ajouts | Un appel `yt-dlp` en cours par connexion, 2 au total, timeout de 20 s. 30 morceaux maximum par file. 10 messages/s par connexion. |
| Collègue authentifié | Passer ou supprimer le morceau d'un autre | Droits vérifiés dans la Room pour chaque commande. |
| Site tiers visité par un collègue | Ouvrir un WebSocket avec son cookie | Contrôle exact de l'en-tête `Origin`. Cookie SameSite=Lax. |
| Personne sans compte | Accéder au service ou se faire passer pour le lecteur | OIDC obligatoire. Jeton lecteur de 256 bits stocké haché. 5 tentatives par minute et par IP réelle (proxy de confiance). TLS obligatoire. |
| Collègue parti de l'entreprise | Garder l'accès | Session de 30 jours maximum, droits admin recalculés depuis la config. |
| Fournisseur OIDC qui laisse choisir son e-mail | Se faire passer pour un admin | Admin par e-mail seulement si `email_verified` est vrai. Préférer `sub`. |
| Vol du PC de la salle | Réutiliser la session lecteur | Elle ne permet que lire et rendre compte. Révocation par la CLI, appliquée en moins de 5 s. |

Données personnelles stockées : `sub`, nom et e-mail OIDC, historique `plays` (90 jours), succès débloqués et XP (`achievements`, `user_xp`, supprimés avec le compte). Le miroir passe par `youtube-nocookie.com`.

### Performance

20 utilisateurs à 1 message par seconde au plus, soit 20 messages par seconde pour une goroutine : estimation, à mesurer. Le seul coût notable est `yt-dlp`, de quelques secondes et jusqu'à 20 s par appel (estimation, à mesurer). D'où la limite de concurrence et le cache.

### Déploiement et retour arrière

*   Une seule instance : SQLite et la goroutine Room ne supportent pas plusieurs instances.
*   Retour arrière : `nixos-rebuild switch --rollback`. Revenir à un schéma antérieur demande de restaurer à la main la copie `<db>.bak-<version>`.

## Open Questions

*   **Pubs dans le kiosque** : accepter les pubs YouTube ou installer un bloqueur dans le navigateur du lecteur ? C'est une décision d'exploitation, mais elle change l'expérience et le délai `TEUBBY_START_TIMEOUT`.
*   **Intervalle de rechargement du lecteur** : 4 h par défaut, à mesurer sur le PC.
*   **Place d'un nouvel arrivant** : fin du tour en cours (choix actuel). À revoir si l'usage montre un problème.
*   **Existant (Alt. E)** : évaluation facultative, voir Risks & Mitigations.

## Additional Resources

*   `concepts_brief.md` : brainstorm et première revue qui ont mené à ce design. Ce document fait foi en cas d'écart.
*   `consolidated_review_report.md` et `goldfish_review_report.md` : revue du 2026-12-09 et correctifs appliqués.
*   YouTube IFrame Player API (codes d'erreur, `onStateChange`), SoundCloud Widget API, documentation `yt-dlp`.

## Future Improvements

*   **Collègues à distance avec le son** : le protocole transmet déjà la position et l'heure du serveur. Il pourra servir de base à un miroir avec son. La tolérance de synchronisation reste à définir.
*   **Recherche** : `yt-dlp ytsearch` ou API YouTube Data.
*   **Plusieurs salles** : une Room par salle, une clé `room_id` sur les tables concernées.
*   **Préchargement** du morceau suivant dans une iframe cachée, pour supprimer le blanc entre deux morceaux.
*   **Groupes OIDC** pour désigner les admins, réordonner sa file, historique visible.

## Detailed Implementation Plan

Module Go `teubby` (Go 1.23 ou plus). Décisions mécaniques :
*   configuration par variables d'environnement ;
*   gestion des lecteurs par CLI ;
*   actions admin courantes (pause, vider une file, skip) depuis la page client quand `me.is_admin` vaut vrai.

Le plan est découpé en 6 phases. À la fin de chaque phase, `go build ./...` et `go test -race ./...` passent.

| Phase | Fichiers | État stable atteint |
|---|---|---|
| 1. Socle | 1, 2 (sous-commandes `migrate` et `backup` seulement), 3-7, 36 | La base se crée, migre et se sauvegarde. |
| 2. Morceaux | 13-15, 17 | Un lien devient une référence validée avec ses métadonnées. |
| 3. Salle | 18-23 | Rotation, votes, présence et lecteur testés avec une horloge factice. |
| 4. Auth | 8-12 | Login OIDC, sessions, CSRF, jetons lecteur, limite de tentatives. |
| 5. Réseau | 24-31, 2 (`serve`, `player`) | Serveur complet, contrat front documenté. |
| 6. Déploiement | 32-35 | Build Nix, modules serveur et kiosque, README. |

### Target Files to Create/Modify

#### 1. `go.mod`, `go.sum` (Create)

*   **Type / Scope** : module Go.
*   **Proposed Changes** : module `teubby`. Dépendances `github.com/coder/websocket`, `github.com/coreos/go-oidc/v3`, `golang.org/x/oauth2` (v0.13 ou plus, pour les fonctions PKCE) et `modernc.org/sqlite`, à leur dernière version stable, figées dans `go.sum`. Aucune autre dépendance sans la signaler.

#### 2. `cmd/teubby/main.go` (Create)

*   **Type / Scope** : point d'entrée.
*   **Proposed Changes** :
    *   Sous-commandes : `serve` (par défaut), `player create <nom>` (affiche le jeton une fois), `player revoke <id>`, `player list`, `migrate`, `backup <dossier>`.
    *   `backup` fait `VACUUM INTO <dossier>/teubby-YYYYMMDD.db`, échoue si le fichier existe, supprime les copies au-delà de 7, puis purge les `plays` de plus de `TEUBBY_PLAYS_RETENTION`.
    *   `serve` charge la config, ouvre le store (avec migration), crée le resolver, la Room et le hub, monte les routes, puis démarre un `Tick` horaire qui appelle `PurgeExpiredSessions` et `PurgePlays`.
    *   Arrêt sur SIGTERM, dans cet ordre : `http.Server.Shutdown`, fermeture des WebSocket par le hub (code 1001 `StatusGoingAway`), arrêt de la Room, fermeture de la base.

#### 3. `internal/config/config.go` (Create)

*   **Type / Scope** : configuration.
*   **Proposed Changes** : `type Config struct` et `Load() (Config, error)`. Variables d'environnement, avec leur défaut :

    | Variable | Défaut |
    |---|---|
    | `TEUBBY_PUBLIC_ORIGIN` | (obligatoire) |
    | `TEUBBY_LISTEN_ADDR` | `127.0.0.1:8080` |
    | `TEUBBY_TRUSTED_PROXIES` | `127.0.0.1/32,::1/128` |
    | `TEUBBY_OIDC_ISSUER` | (obligatoire) |
    | `TEUBBY_OIDC_CLIENT_ID` | (obligatoire) |
    | `TEUBBY_OIDC_CLIENT_SECRET_FILE` | (obligatoire) |
    | `TEUBBY_ADMINS` | (vide) |
    | `TEUBBY_DB_PATH` | (obligatoire) |
    | `TEUBBY_YTDLP_PATH` | (obligatoire) |
    | `TEUBBY_PRESENCE_GRACE` | `150s` |
    | `TEUBBY_VOTE_RATIO` | `0.5` |
    | `TEUBBY_VOTE_MIN` | `2` |
    | `TEUBBY_START_TIMEOUT` | `45s` |
    | `TEUBBY_STALL_TIMEOUT` | `30s` |
    | `TEUBBY_FAILURE_BREAKER` | `3` |
    | `TEUBBY_PLAYER_RELOAD` | `4h` |
    | `TEUBBY_LONG_TRACK_WARN` | `600s` |
    | `TEUBBY_MAX_QUEUE` | `500` |
    | `TEUBBY_PLAYS_RETENTION` | `2160h` |

    *   `TEUBBY_ADMINS` est une liste séparée par des virgules d'éléments `sub:<valeur>` ou `email:<valeur>`.
    *   Validation :
        *   l'origine est normalisée (schéma et hôte en minuscules, pas de slash final, pas de chemin) et doit être en `https://`, sauf `http://localhost` ;
        *   le ratio est dans ]0, 1] ;
        *   les durées sont positives ;
        *   les CIDR sont valides ;
        *   le fichier secret est lisible.
    *   Une erreur fait échouer le démarrage.

#### 4. `internal/config/config_test.go` (Create)

*   **Type / Scope** : test unitaire.
*   **Proposed Changes** : valeurs par défaut, normalisation de l'origine, rejet de `http` hors localhost, ratio hors bornes, CIDR invalide, lecture du secret, analyse de `TEUBBY_ADMINS`.

#### 5. `internal/store/store.go` (Create)

*   **Type / Scope** : accès SQLite.
*   **Proposed Changes** :
    *   `Open(path)` utilise le DSN du Technical Plan.
    *   Méthodes typées, sans ORM :
        *   utilisateurs et sessions : `UpsertUser`, `CreateSession`, `SessionByHash`, `DeleteSession`, `PurgeExpiredSessions` ;
        *   lecteurs : `CreatePlayer`, `PlayerByTokenHash`, `PlayerRevoked`, `RevokePlayer`, `ListPlayers` ;
        *   morceaux : `UpsertTrack`, `Track` ;
        *   files : `AddQueueItem`, `RemoveQueueItem`, `PopQueueItem`, `PushFrontQueueItem`, `DeleteQueue`, `QueueOf` ;
        *   rotation : `Rotation`, `SetRotation` ;
        *   salle et historique : `LoadRoom`, `SaveRoom`, `InsertPlay`, `EndPlay`, `PurgePlays`.
    *   `WithTx` pour les opérations composées. `Backup(dst)` fait `VACUUM INTO`.

#### 6. `internal/store/migrations.go` et `internal/store/migrations/001_init.sql` (Create)

*   **Type / Scope** : schéma et migrations.
*   **Proposed Changes** : `migrations.go` embarque les fichiers SQL. Il compare `PRAGMA user_version` au nombre de migrations :
    *   schéma plus récent que le binaire : échec ;
    *   migration en attente : `VACUUM INTO <db>.bak-<version>` (échec si le fichier existe), puis chaque migration dans une transaction, puis mise à jour de `user_version`.

    Schéma de `001_init.sql` :

    ```sql
    CREATE TABLE users (
      sub TEXT PRIMARY KEY,
      display_name TEXT NOT NULL,
      email TEXT,
      email_verified INTEGER NOT NULL DEFAULT 0,
      created_at INTEGER NOT NULL,
      updated_at INTEGER NOT NULL
    );
    CREATE TABLE players (
      id INTEGER PRIMARY KEY,
      name TEXT NOT NULL,
      token_hash BLOB NOT NULL UNIQUE,
      created_at INTEGER NOT NULL,
      revoked_at INTEGER
    );
    CREATE TABLE sessions (
      id_hash BLOB PRIMARY KEY,
      kind TEXT NOT NULL CHECK (kind IN ('user','player')),
      user_sub TEXT REFERENCES users(sub) ON DELETE CASCADE,
      player_id INTEGER REFERENCES players(id) ON DELETE CASCADE,
      csrf_token BLOB NOT NULL,
      created_at INTEGER NOT NULL,
      expires_at INTEGER NOT NULL,
      absolute_expires_at INTEGER NOT NULL,
      CHECK ((kind = 'user' AND user_sub IS NOT NULL AND player_id IS NULL)
          OR (kind = 'player' AND player_id IS NOT NULL AND user_sub IS NULL))
    );
    CREATE TABLE tracks (
      key TEXT PRIMARY KEY,
      source TEXT NOT NULL CHECK (source IN ('yt','sc')),
      source_id TEXT NOT NULL,
      canonical_url TEXT NOT NULL,
      title TEXT NOT NULL,
      uploader TEXT,
      duration_s INTEGER NOT NULL,
      thumbnail_url TEXT,
      fetched_at INTEGER NOT NULL
    );
    CREATE TABLE queue_items (
      id INTEGER PRIMARY KEY,
      user_sub TEXT NOT NULL REFERENCES users(sub) ON DELETE CASCADE,
      track_key TEXT NOT NULL REFERENCES tracks(key),
      position INTEGER NOT NULL,
      added_at INTEGER NOT NULL,
      UNIQUE (user_sub, position)
    );
    CREATE TABLE rotation (
      user_sub TEXT PRIMARY KEY REFERENCES users(sub) ON DELETE CASCADE,
      position INTEGER NOT NULL UNIQUE
    );
    CREATE TABLE room (
      id INTEGER PRIMARY KEY CHECK (id = 1),
      current_play_id TEXT,
      current_item_json TEXT,  -- morceau en cours, déjà retiré de la file
      paused INTEGER NOT NULL DEFAULT 0,
      consecutive_failures INTEGER NOT NULL DEFAULT 0,
      last_player_hello_at INTEGER
    );
    INSERT INTO room (id) VALUES (1);
    CREATE TABLE plays (
      play_id TEXT PRIMARY KEY,
      track_key TEXT NOT NULL REFERENCES tracks(key),
      user_sub TEXT NOT NULL,
      started_at INTEGER NOT NULL,
      ended_at INTEGER,
      end_reason TEXT CHECK (end_reason IN ('eof','voted','skipped','failed','timeout','removed'))
    );
    CREATE INDEX plays_started_at ON plays(started_at);
    ```

    Les dates sont en secondes Unix. Les positions sont réécrites dans une transaction à chaque modification de l'ordre.

#### 7. `internal/store/store_test.go` (Create)

*   **Type / Scope** : test unitaire, avec une base dans un fichier temporaire.
*   **Proposed Changes** :
    *   migration depuis une base vide, idempotence ;
    *   la sauvegarde avant migration est créée, et la migration échoue si ce fichier existe déjà ;
    *   refus d'un `user_version` venant d'un schéma futur ;
    *   les clés étrangères sont appliquées sur **toutes** les connexions : ouvrir plusieurs connexions et insérer un item orphelin dans chacune ;
    *   `CHECK` de `sessions` : une session `player` avec un `user_sub` est refusée ;
    *   ordre FIFO de `PopQueueItem`, `PushFrontQueueItem`, transaction annulée sur erreur, rotation des sauvegardes.

#### 8. `internal/auth/oidc.go` (Create, revue de sécurité)

*   **Type / Scope** : login OIDC.
*   **Proposed Changes** :
    *   `NewOIDC(cfg)` fait la découverte au démarrage. Si elle échoue, le démarrage échoue.
    *   `GET /auth/login` :
        *   génère `state` et `nonce` (32 octets aléatoires chacun) et le verifier PKCE (`oauth2.GenerateVerifier()`) ;
        *   les stocke dans le cookie `teubby_oidc` (HttpOnly, Secure, SameSite=Lax, Path=/auth, 5 min) ;
        *   redirige avec `oauth2.S256ChallengeOption` et les scopes `openid profile email`.
    *   `GET /auth/callback` :
        *   compare `state` en temps constant ;
        *   échange le code avec `oauth2.VerifierOption` ;
        *   vérifie l'`id_token` avec `provider.Verifier(&oidc.Config{ClientID})`, puis vérifie `idToken.Nonce` ;
        *   appelle `UpsertUser`, crée la session, supprime `teubby_oidc` et redirige vers `/`.
    *   En cas d'erreur, la réponse est un 400 générique, et la cause est seulement journalisée.

#### 9. `internal/auth/session.go` (Create, revue de sécurité)

*   **Type / Scope** : sessions utilisateur et lecteur.
*   **Proposed Changes** :
    *   Identifiant de 32 octets (`crypto/rand`) encodé en base64url. Seul son SHA-256 est stocké.
    *   **Utilisateur** : cookie `teubby_session` (HttpOnly, Secure, SameSite=Lax, Path=/). Expire après 7 jours d'inactivité, renouvelé au plus une fois par heure, et jamais au-delà de `absolute_expires_at` (30 jours après la création).
    *   **Lecteur** : cookie `teubby_player` (HttpOnly, Secure, SameSite=Strict). Valable 365 jours, sans renouvellement.
    *   Middlewares `RequireUser` (401 en JSON, ou redirection vers `/auth/login` pour une page) et `RequirePlayer`. Les deux types de session ne sont jamais interchangeables.
    *   `IsAdmin(cfg, user)` : vrai si `sub` figure dans la liste, ou si `email` y figure et que `email_verified` est vrai. Appelé à chaque requête et à chaque commande, jamais mis en cache dans la session.
    *   `POST /auth/logout` vérifie le CSRF, supprime la session et demande au hub de fermer ses connexions.

#### 10. `internal/auth/csrf.go` (Create)

*   **Type / Scope** : CSRF.
*   **Proposed Changes** :
    *   Le jeton est stocké dans `sessions.csrf_token` et injecté dans les pages par `html/template` (`<meta name="csrf-token">`). Le formulaire de déconnexion le renvoie dans le champ `csrf`. La comparaison se fait en temps constant.
    *   Pour `/player/login`, qui n'a pas encore de session : `GET` pose le cookie `teubby_csrf_pre` (aléatoire, HttpOnly, Secure, SameSite=Strict, Path=/player/login, 10 min) et injecte la même valeur dans le formulaire. `POST` compare les deux.

#### 11. `internal/auth/player.go` et `internal/auth/ratelimit.go` (Create, revue de sécurité)

*   **Type / Scope** : jetons lecteur et limite de tentatives.
*   **Proposed Changes** :
    *   `CreatePlayer(name)` génère 32 octets, stocke leur SHA-256 et renvoie le jeton une seule fois.
    *   `POST /player/login` vérifie le CSRF de pré-login, cherche le hash, refuse un lecteur révoqué, crée une session lecteur et redirige vers `/player`.
    *   `RevokePlayer(id)` pose `revoked_at` et supprime les sessions de ce lecteur. Le hub coupe la connexion au `Tick` suivant (fichier n°25).
    *   `ratelimit.go` :
        *   `ClientIP(r, trusted []netip.Prefix)` : si `RemoteAddr` appartient à un préfixe de confiance, il prend la valeur la plus à droite de `X-Forwarded-For`, sinon `RemoteAddr` ;
        *   `Limiter` : une map protégée par un mutex, une fenêtre glissante de 5 tentatives par minute et par IP, 10 000 entrées au maximum, purge des entrées expirées toutes les minutes ;
        *   au-delà de la limite, réponse 429.

#### 12. `internal/auth/auth_test.go` (Create)

*   **Type / Scope** : tests, avec un fournisseur OIDC factice (`httptest` et des clés générées).
*   **Proposed Changes** :
    *   login complet ;
    *   rejets : `state` faux, `nonce` faux, `id_token` expiré, mauvaise audience ;
    *   admin reconnu par `sub`, par e-mail vérifié, et **refusé** par e-mail non vérifié ;
    *   un admin retiré de la config perd ses droits sans se reconnecter ;
    *   session refusée après 30 jours, même si elle a servi ;
    *   une session lecteur est refusée sur une route utilisateur, et l'inverse aussi ;
    *   un lecteur révoqué est refusé ;
    *   limite de tentatives ;
    *   un `X-Forwarded-For` forgé par une IP hors des proxys de confiance est ignoré ;
    *   CSRF absent ou faux.

#### 13. `internal/track/urlparse.go` (Create, revue de sécurité)

*   **Type / Scope** : analyse des URL non fiables.
*   **Proposed Changes** :
    *   `Parse(raw string) (Ref, error)`, avec `Ref{Source, ID, CanonicalURL}`.
    *   Refus général :
        *   longueur supérieure à 2048 ;
        *   caractère de contrôle ;
        *   schéma autre que `https` ;
        *   présence d'un userinfo ou d'un port ;
        *   `%2F` ou `%5C` dans le chemin brut (`EscapedPath`).
    *   L'hôte est mis en minuscules, sans point final, puis comparé exactement à la table ci-dessous. Le fragment est ignoré. Le chemin est comparé dans sa forme décodée.

    | Hôte | Chemins acceptés | Identifiant |
    |---|---|---|
    | `youtube.com`, `www.youtube.com`, `m.youtube.com`, `music.youtube.com` | `/watch` (premier paramètre `v`, les autres paramètres sont ignorés), `/shorts/<id>`, `/embed/<id>`, avec ou sans slash final | `^[A-Za-z0-9_-]{11}$` |
    | `youtu.be` | `/<id>`, avec ou sans slash final, query ignorée | `^[A-Za-z0-9_-]{11}$` |
    | `soundcloud.com`, `m.soundcloud.com` | `/<artiste>/<titre>`, avec ou sans slash final, query ignorée. Chaque segment correspond à `^[A-Za-z0-9_-]{1,100}$` et est mis en minuscules. Refusé si le deuxième segment vaut `sets`, `likes`, `reposts`, `tracks`, `albums` ou `popular-tracks`. | résolu par `yt-dlp` |

    *   URL canoniques : `https://www.youtube.com/watch?v=<id>` et `https://soundcloud.com/<artiste>/<titre>`.
    *   `on.soundcloud.com` (liens courts) est refusé en v1.

#### 14. `internal/track/urlparse_test.go` (Create)

*   **Type / Scope** : tests sous forme de table, plus un fuzz.
*   **Proposed Changes** :
    *   **Acceptés** : `youtu.be/<id>?t=30`, `m.youtube.com/watch?v=<id>&list=RD...`, `watch?v=<id>&v=<autre>` (garde le premier), `music.youtube.com/watch`, `/shorts/<id>/`, `soundcloud.com/Artiste/Titre?si=x`.
    *   **Refusés** : `http://...`, `https://evil.com/youtube.com`, `https://youtube.com.evil.com`, `https://user@youtube.com`, `https://youtube.com:8443/...`, `file:///etc/passwd`, un ID de 10 ou de 12 caractères, `soundcloud.com/a/sets/b`, `on.soundcloud.com/x`, un chemin contenant `%2F`.
    *   `https://www.youtube.com/watch?v=-execABCDEF` est accepté comme ID valide. Le test du resolver vérifie que `--` le précède.
    *   `FuzzParse` vérifie que toute entrée acceptée a une `CanonicalURL` qui commence par l'un des deux préfixes, et que `Parse(ref.CanonicalURL)` redonne le même `Ref`.

#### 15. `internal/track/resolver.go` (Create, revue de sécurité)

*   **Type / Scope** : appel à `yt-dlp`.
*   **Proposed Changes** :
    *   `Resolver{path, sem (2), timeout (20s)}`.
    *   `Metadata(ctx, Ref) (Track, error)` lance `exec.CommandContext(ctx, path, "--ignore-config", "--no-playlist", "--skip-download", "-J", "--", ref.CanonicalURL)`.
        *   `cmd.WaitDelay = 2*time.Second`.
        *   Environnement : `PATH` (qui contient `deno`) et `HOME` (dossier d'état).
        *   La sortie standard est lue dans un tampon. Au-delà de 5 Mo, le processus est tué et l'appel renvoie `ErrResolverBroken`. Le stderr est limité à 64 Ko, journalisé, jamais renvoyé au client.
    *   Champs lus : `id`, `title`, `uploader`, `duration`, `thumbnail`, `live_status`, `playable_in_embed`, `formats[].format_id`.
    *   Règles de refus :
        *   `live_status` vaut `is_live`, `is_upcoming` ou `post_live` → `ErrLive` ;
        *   `playable_in_embed` vaut false → `ErrNotEmbeddable`. S'il est absent (SoundCloud), il est considéré comme true ;
        *   `duration` absente ou nulle → `ErrNoDuration` ;
        *   SoundCloud, `duration` ≤ 30 s, ou un `format_id` qui contient `preview` → `ErrPreviewOnly`. Le nom exact des formats doit être vérifié sur une sortie réelle et figé dans `testdata` ;
        *   vidéo indisponible → `ErrUnavailable` ;
        *   dépassement du délai → `ErrTimeout` ;
        *   sortie non JSON ou code de retour inattendu → `ErrResolverBroken`.
    *   Pour SoundCloud, la clé est `sc:<id numérique>` et `canonical_url` reprend le permalien.

#### 16. (supprimé : la recherche est hors v1)

#### 17. `internal/track/resolver_test.go` et `internal/track/testdata/` (Create)

*   **Type / Scope** : tests avec un faux binaire `testdata/fake-yt-dlp` (shebang `#!/bin/sh`, compatible avec le sandbox Nix). Il écrit ses arguments dans un fichier et renvoie un JSON figé selon l'URL.
*   **Proposed Changes** :
    *   cas couverts : métadonnées valides YouTube et SoundCloud (fixtures tirées de sorties réelles), direct, première, intégration interdite, extrait SoundCloud, délai dépassé (le faux binaire dort), sortie non JSON, sortie de plus de 5 Mo ;
    *   `--` toujours placé avant l'URL ;
    *   concurrence limitée à 2.

#### 18. `internal/room/room.go` (Create)

*   **Type / Scope** : cœur de la logique, une goroutine possède l'état.
*   **Proposed Changes** :
    *   `Room.Do(ctx, Cmd) (Result, error)` envoie la commande sur le canal `cmds` (64 places). Si le canal est plein, renvoie tout de suite `ErrBusy`.
    *   Commandes :
        *   utilisateurs : `AddItem{sub, track}`, `RemoveItem`, `VoteSkip`, `UnvoteSkip`, `Skip`, `Leave`, `AdminPause`, `AdminResume`, `AdminClearQueue`, `ClientConnected`, `ClientDisconnected` ;
        *   lecteur : `PlayerHello`, `PlayerStarted`, `PlayerProgress`, `PlayerEnded`, `PlayerFailed`, `PlayerConnected`, `PlayerDisconnected` ;
        *   horloge : `Tick` (toutes les 5 s).
    *   **Les droits sont vérifiés ici** : chaque commande porte `sub` et `isAdmin`, calculé par le hub avec `IsAdmin`.
    *   `AddItem` reçoit un `Track` déjà résolu par la connexion. La Room revérifie la limite `TEUBBY_MAX_QUEUE`.
    *   Après chaque mutation : écriture en base (transaction), puis `Hub.Publish(Snapshot)`. `Snapshot` contient tout l'état. Le hub en tire la vue de chaque utilisateur.
    *   Les ordres au lecteur passent par `Hub.SendPlayer(msg)`, qui ne bloque pas.
    *   Si l'écriture en base échoue, la commande est refusée (`internal_error`), l'état en mémoire ne change pas et l'erreur est journalisée.
    *   Les notices destinées à une personne déconnectée vont dans une map `pending[sub]`, envoyée à sa prochaine connexion. Cette map n'est pas persistée : elle est perdue au redémarrage.
    *   Le temps vient d'une interface `Clock`.

#### 19. `internal/room/rotation.go` (Create)

*   **Type / Scope** : rotation, sous forme de fonctions pures sur `[]string`.
*   **Proposed Changes** :
    *   `Next(list []string, queueLen func(string) int) (sub string, newList []string, ok bool)` : premier membre dont la file n'est pas vide. Il passe en fin de liste, et il est retiré de la liste si sa file devient vide.
    *   `Insert(list, sub) []string` : insère juste avant le dernier élément, ou crée la liste si elle est vide.
    *   `Remove(list, sub) []string`.
    *   La Room retire de la rotation un membre dont la file devient vide pour une autre raison (suppression d'un item ou admin).

#### 20. `internal/room/vote.go` (Create)

*   **Type / Scope** : votes.
*   **Proposed Changes** :
    *   `Votes{playID, voters set}`.
    *   `Count(present set) int` compte les votants qui sont présents.
    *   `Threshold(n, ratio, min) (int, bool)` renvoie `max(min, ceil(ratio × n))`, et `false` si `n < min`.
    *   Remise à zéro à chaque nouveau `play_id`. Un vote dont le `play_id` est différent est ignoré.
    *   À chaque changement de présence, la Room recalcule le seuil et le compte, et passe le morceau si le seuil est atteint.

#### 21. `internal/room/presence.go` (Create)

*   **Type / Scope** : présence.
*   **Proposed Changes** :
    *   Un compteur de connexions par `sub`. Quand il tombe à 0, on enregistre `disconnected_at`.
    *   `Tick` retire de la rotation et vide la file de toute personne dont `now − disconnected_at ≥ grace`. On enregistre alors une notice `queue_cleared` dans `pending`.
    *   Au démarrage, chaque membre de la rotation reçoit `disconnected_at = now`.

#### 22. `internal/room/player.go` (Create)

*   **Type / Scope** : relation avec le lecteur, côté Room.
*   **Proposed Changes** :
    *   État `current{playID, item, owner, track, sentAt, startedAt, lastProgressAt, positionS}`.
    *   `startNext()` ne fait rien si la salle est en pause ou si aucun lecteur n'est connecté. Sinon :
        1.  appelle `rotation.Next` ;
        2.  génère un `play_id` (16 octets en hexadécimal) ;
        3.  écrit `InsertPlay` et l'état de `room` dans une transaction ;
        4.  envoie `play{start_s: 0}`.
    *   Fin d'un morceau :
        *   `eof`, `voted`, `skipped`, `failed` : `EndPlay`, puis `startNext()`. Si `TEUBBY_PLAYER_RELOAD` est dépassé, on envoie `reload` au lieu de `startNext()`.
        *   `failed` incrémente `consecutive_failures`. Au seuil du disjoncteur, la salle passe en pause et une notice `breaker_tripped` part aux admins connectés.
        *   `timeout` (aucun `started` dans `TEUBBY_START_TIMEOUT`) : `PushFrontQueueItem` remet l'item en tête de la file de son propriétaire. Le propriétaire est remis en tête de la rotation, s'il en était sorti. Le morceau ne compte pas pour le disjoncteur, et la Room relance `startNext()`.
    *   Quand aucun `progress` n'arrive pendant `TEUBBY_STALL_TIMEOUT`, `room.player_stalled` passe à vrai et une notice `player_stalled` part aux admins. Le prochain `progress` remet l'indicateur à faux.
    *   `PlayerHello` est réconcilié selon la table du Technical Plan.
    *   `PlayerConnected` met `player_online` à vrai. S'il n'y a pas de morceau en cours, la Room attend le `hello`.

#### 23. `internal/room/*_test.go` (Create)

*   **Type / Scope** : tests unitaires, avec une horloge factice et un store dans un fichier temporaire.
*   **Proposed Changes** :
    *   `rotation_test.go` :
        *   A2/B1/C0 donne A1, B1, A2 ;
        *   le nouvel arrivant est placé en fin de tour (CUJ 1) ;
        *   le propriétaire du morceau en cours sort de la rotation ;
        *   la dernière personne servie part ;
        *   une seule personne ;
        *   liste vide.
    *   `vote_test.go` :
        *   seuils pour 1, 2, 3, 8 et 10 présents ;
        *   un vote périmé est ignoré ;
        *   retrait d'un vote ;
        *   le propriétaire n'est pas compté ;
        *   un votant qui part n'est plus compté ;
        *   le seuil, en baissant, déclenche le passage.
    *   `presence_test.go` :
        *   une reconnexion à 140 s garde la place ;
        *   au bout de 150 s, la file est vidée, le morceau en cours continue et la notice est enregistrée ;
        *   la personne reste présente tant qu'un de ses onglets est ouvert ;
        *   après un redémarrage, le délai repart à zéro.
    *   `room_test.go` :
        *   un `ended` en double ou avec un mauvais `play_id` est ignoré ;
        *   un timeout remet l'item en tête de file sans compter pour le disjoncteur ;
        *   3 `failed` consécutifs mettent la salle en pause ;
        *   pendant la pause, le morceau en cours continue et rien ne s'enchaîne ;
        *   un `skip` par une personne qui n'est ni propriétaire ni admin est refusé ;
        *   un admin retiré de la config ne peut plus passer de morceau ;
        *   chaque ligne de la table de réconciliation `hello` ;
        *   `reload` est envoyé après `TEUBBY_PLAYER_RELOAD` ;
        *   un échec d'écriture en base laisse l'état inchangé ;
        *   canal plein : `ErrBusy`.

#### 24. `internal/ws/protocol.go` (Create)

*   **Type / Scope** : types des messages.
*   **Proposed Changes** :
    *   Une struct Go par message des tableaux du Technical Plan, avec des tags JSON en `snake_case`.
    *   `const ProtocolVersion = 1`.
    *   `Decode` : décodage strict (`DisallowUnknownFields`). Seul `v == ProtocolVersion` est accepté.

#### 25. `internal/ws/hub.go` (Create, revue de sécurité)

*   **Type / Scope** : connexions WebSocket.
*   **Proposed Changes** :
    *   Ouverture de `/ws/client` et `/ws/player`, contrôles dans cet ordre :
        1.  session du bon type, sinon 401 ;
        2.  `Origin` égale à l'origine publique normalisée, sinon 403 ;
        3.  `websocket.Accept` avec `OriginPatterns: []string{<hôte de l'origine publique>}`.
    *   Réglages de connexion :
        *   `c.SetReadLimit(16 << 10)` ;
        *   une boucle `Read` par connexion, nécessaire pour que `Ping` reçoive les pongs ;
        *   ping toutes les 20 s, fermeture si pas de réponse en 40 s ;
        *   messages traités un par un. Pour `queue.add`, `Parse` puis `Resolver.Metadata` sont appelés dans la goroutine de la connexion, puis `Room.Do(AddItem)` ;
        *   au-delà de 10 messages par seconde, fermeture (code 1008).
    *   Envoi : file bornée à 16 messages par connexion. Si elle est pleine, la connexion est fermée : le client se reconnecte et reçoit l'état complet.
    *   `Publish(Snapshot)` construit le `state` de chaque client, avec `server_time`.
    *   `SendPlayer` : un nouveau lecteur ferme l'ancien avec `websocket.StatusCode(4001)`.
    *   Toutes les 5 s, le hub relit en base la session de chaque connexion et `revoked_at` du lecteur. Une session absente ou expirée, ou un lecteur révoqué, entraîne la fermeture (code 4003).

#### 26. `internal/ws/hub_test.go` (Create)

*   **Type / Scope** : tests d'intégration (`httptest` et client `coder/websocket`).
*   **Proposed Changes** :
    *   ouverture sans session : 401 ;
    *   `Origin` étrangère : 403 ;
    *   `Host` réécrit par un proxy et `Origin` correcte : accepté ;
    *   session lecteur sur `/ws/client` : refusée ;
    *   message inconnu ou de version inconnue : erreur ;
    *   message de plus de 16 Ko : fermeture ;
    *   limite de débit ;
    *   deuxième lecteur : le premier reçoit 4001 ;
    *   lecteur révoqué en base : fermé (4003) en moins de 6 s avec une horloge factice ;
    *   état complet reçu à la connexion.

#### 27. `internal/httpapi/routes.go` (Create)

*   **Type / Scope** : routes HTTP (`net/http.ServeMux` de Go 1.22).
*   **Proposed Changes** :
    *   Motifs :
        *   `GET /{$}` : page client, `RequireUser` ;
        *   `GET /player` : page lecteur, `RequirePlayer`, sinon redirection vers `/player/login` ;
        *   `GET /player/login` et `POST /player/login` ;
        *   `GET /auth/login`, `GET /auth/callback`, `POST /auth/logout` ;
        *   `GET /ws/client`, `GET /ws/player` ;
        *   `GET /healthz` ;
        *   `GET /static/`, servi par `http.FileServerFS`.
    *   Toute autre route renvoie 404.
    *   Les trois pages HTML sont rendues par `html/template` avec le jeton CSRF.
    *   En-têtes sur toutes les réponses :
        *   `Content-Security-Policy: default-src 'self'; frame-src https://www.youtube-nocookie.com https://www.youtube.com https://w.soundcloud.com; script-src 'self' https://www.youtube.com https://w.soundcloud.com; img-src 'self' https://*.ytimg.com https://*.sndcdn.com; connect-src 'self' wss://<hôte public>`. À valider sur le kiosque réel avant la phase 6 : l'API IFrame peut charger d'autres domaines ;
        *   `X-Content-Type-Options: nosniff` ;
        *   `Referrer-Policy: strict-origin-when-cross-origin` ;
        *   `Strict-Transport-Security`.
    *   `/healthz` renvoie `ok`, `db_ok`, `player_online`, `player_stalled` et `consecutive_failures`.

#### 28. `internal/httpapi/routes_test.go` (Create)

*   **Type / Scope** : tests d'intégration.
*   **Proposed Changes** :
    *   route inconnue : 404 ;
    *   `/` sans session : redirection vers le login ;
    *   `/player` sans session lecteur : redirection vers `/player/login` ;
    *   `POST /player/login` est routé ;
    *   en-têtes présents ;
    *   `/healthz` ne contient ni donnée utilisateur ni version.

#### 29. `web/embed.go` (Create)

*   **Type / Scope** : embarquement du front.
*   **Proposed Changes** : `//go:embed templates static`. Expose les templates (`client.html`, `player.html`, `player_login.html`) et un `fs.FS` pour `/static/`.

#### 30. `web/templates/`, `web/static/` (Create, produits par l'outil front de l'auteur)

*   **Type / Scope** : front, hors de ce design. Ce document fixe le contrat.
*   **Proposed Changes** :
    *   **Page client** :
        *   ouvre `/ws/client` et affiche le dernier `state` reçu ;
        *   envoie les commandes avec un `request_id` ;
        *   affiche les `notice` et les `error`, ainsi que le statut de présence et le délai ;
        *   montre les contrôles admin seulement si `me.is_admin` est vrai ;
        *   miroir muet optionnel, désactivé par défaut (règle de calcul dans le Technical Plan) ;
        *   reconnexion après 1 à 30 s, avec un peu d'aléa ;
        *   recharge la page sur `incompatible_version`.
    *   **Page lecteur** :
        *   ouvre `/ws/player` et envoie `hello` à chaque connexion ;
        *   exécute `play` (avec `start_s`) et `stop` via la YouTube IFrame API ou la SoundCloud Widget API ;
        *   envoie `started`, `progress` toutes les 5 s, `ended` et `failed{code}` ;
        *   se recharge à réception de `reload` ;
        *   n'enchaîne jamais seule et n'arrête pas la lecture si le WebSocket tombe ;
        *   ne se reconnecte pas après 4001 ou 4003.
    *   Aucun script ni style inline (interdit par la CSP). Le jeton CSRF se lit dans `<meta name="csrf-token">`. Pas de CDN, sauf les API YouTube et SoundCloud.

#### 31. `docs/protocol.md` (Create)

*   **Type / Scope** : documentation du contrat, principale entrée de l'outil front.
*   **Proposed Changes** :
    *   tableaux des messages, table de réconciliation, un exemple JSON par message ;
    *   codes de fermeture : 1001 arrêt, 1008 limite de débit, 4001 `replaced`, 4003 `revoked` ;
    *   table des erreurs :

    | Erreur interne | Code client |
    |---|---|
    | URL hors règles | `invalid_url` |
    | `ErrLive` | `live_not_allowed` |
    | `ErrNotEmbeddable` | `not_embeddable` |
    | `ErrNoDuration`, `ErrUnavailable` | `unavailable` |
    | `ErrPreviewOnly` | `preview_only` |
    | `ErrTimeout`, `ErrResolverBroken` | `resolver_unavailable` |
    | limite de file | `queue_full` |
    | item ou `play_id` inconnu | `not_found` |
    | droits | `forbidden` |
    | vote impossible (pas assez de présents, propriétaire) | `vote_not_allowed` |
    | `ErrBusy`, un appel déjà en cours sur la connexion | `busy` |
    | version | `incompatible_version` |
    | écriture en base | `internal_error` |

#### 32. `flake.nix` et `nix/package.nix` (Create)

*   **Type / Scope** : build Nix.
*   **Proposed Changes** :
    *   `buildGoModule` avec `vendorHash`. La `checkPhase` lance `go test` : le faux binaire utilise `#!/bin/sh`.
    *   Le flake expose `packages.default`, `nixosModules.teubby`, `nixosModules.teubby-kiosk` et un `devShell` (go, gopls, yt-dlp, deno).
    *   `yt-dlp` et `deno` viennent de `nixpkgs-unstable`.

#### 33. `nix/module.nix` et `nix/kiosk.nix` (Create)

*   **Type / Scope** : modules NixOS.
*   **Proposed Changes** :
    *   `module.nix` :
        *   options `services.teubby.{enable, publicOrigin, listenAddr, trustedProxies, oidc.{issuer, clientId, clientSecretFile}, admins, settings}` ;
        *   utilisateur système statique `teubby`, `StateDirectory=teubby`, `ProtectSystem=strict`, `ProtectHome=true`, `PrivateTmp=true`, `NoNewPrivileges=true`, `RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX`, `Restart=always` ;
        *   `LoadCredential=oidc-secret:<chemin>` et `TEUBBY_OIDC_CLIENT_SECRET_FILE=%d/oidc-secret` ;
        *   `PATH` du service : `yt-dlp` et `deno` ;
        *   wrapper `teubby-ctl` = `sudo -u teubby` avec les mêmes variables d'environnement, ajouté à `environment.systemPackages` ;
        *   timer quotidien `teubby backup /var/lib/teubby/backups` sous `User=teubby`.
    *   `kiosk.nix` : `services.teubby-kiosk.{enable, url}`. Utilisateur dédié, `services.cage` avec Chromium `--kiosk --autoplay-policy=no-user-gesture-required --user-data-dir=/var/lib/teubby-kiosk <url>`, `Restart=always`.

#### 34. (fusionné avec le n°2)

#### 35. `README.md` (Create)

*   **Type / Scope** : documentation d'exploitation.
*   **Proposed Changes** :
    *   rôle et architecture en 10 lignes ;
    *   déploiement du serveur et du kiosque (exemples de config NixOS) ;
    *   création d'un lecteur (`teubby-ctl player create`) et login du kiosque ;
    *   variables d'environnement ;
    *   procédure « la musique s'est arrêtée » : `/healthz` (pause ? lecteur en ligne ? figé ?), puis `journalctl -u teubby`, puis version de `yt-dlp` ;
    *   mise à jour de `yt-dlp` par `nix flake update`.

#### 36. `.gitignore` (Create)

*   **Type / Scope** : git.
*   **Proposed Changes** : ignore `result`, `*.db`, `*.db-*`, `*.bak-*`, `backups/`, `.env`.

### Verification Plan

*   **Compilation/Build** : `go build ./...` et `nix build`.
*   **Unit Tests** : `go test -race ./...` à la fin de chaque phase.
*   **Fuzzing** : `go test -fuzz=FuzzParse -fuzztime=60s ./internal/track`, avant chaque merge qui touche `urlparse.go`.
*   **Static Analysis & Linting** : `go vet ./...`, `staticcheck ./...`, `govulncheck ./...`.
*   **Test Coverage Requirement** : au moins 85 % des lignes sur `internal/room`, `internal/track` et `internal/auth`.
*   **E2E/Integration** (manuel, sur le serveur et le PC réels, avant la mise en service) :
    1.  Login OIDC réel, puis ajout d'une vidéo YouTube et d'un morceau SoundCloud : les deux jouent sur le kiosque. Vérifier dans la console du kiosque qu'aucune violation de CSP n'apparaît, et que `yt-dlp` renvoie `duration` et `playable_in_embed` avec la version déployée.
    2.  Trois comptes de test : l'ordre joué est A1, B1, A2.
    3.  Vidéo dont l'intégration est interdite : refusée à l'ajout ou marquée en échec, et la rotation avance.
    4.  Réseau du PC coupé 60 s : la lecture continue. À la reconnexion, le morceau affiché par les clients correspond au `play_id` en cours, sans double lecture.
    5.  `systemctl restart teubby` en plein morceau : le morceau finit, puis le suivant joue. Aucune file n'est vidée. Les clients ouverts affichent le nouvel état sans recharger la page.
    6.  Coupure de courant du PC : le kiosque redémarre et rejoue sans intervention.
    7.  Téléphone verrouillé 3 min : la file est vidée, et la notice s'affiche au retour.
    8.  Journée complète de 9 h à 19 h : aucune intervention. Mémoire de l'onglet lecteur relevée à 13 h et à 19 h : l'écart doit rester sous 50 %.
    9.  `teubby-ctl player revoke` : le kiosque est déconnecté en moins de 6 s.
    10. `kill -STOP` sur le processus de rendu du kiosque : `/healthz` passe à `player_stalled: true` en moins de 35 s, et les admins reçoivent la notice.
*   **Revue de sécurité** : `/security-review`, puis une relecture humaine de `internal/auth/`, `internal/track/urlparse.go`, `internal/track/resolver.go` et `internal/ws/hub.go` avant le premier déploiement.

*Drafted with EGM*
