# Teubby : file musicale partagée par salle

* **Auteur :** Abel Chartier
* **Date :** 2026-12-08
* **Statut :** brainstorm, revue Goldfish passe 1 (6 angles)

> **Remplacé en partie par le design (2026-12-09).** Le design fait foi sur quatre points :
> 1. Le lecteur est une page web en kiosque avec les iframes officielles. Il n'utilise ni mpv ni `yt-dlp`, et les sections du brief sur mpv, la résolution du flux côté lecteur et `ytdl_hook` sont obsolètes.
> 2. Le lecteur s'authentifie par un jeton, échangé contre un cookie de session sur `/player/login` (pas d'en-tête `Bearer`).
> 3. La pause de la salle par un admin est dans le périmètre.
> 4. Le front est produit à part, à partir d'un contrat JSON sur WebSocket.

## Vue d'ensemble

Un watch together de bureau avec une file plus juste : environ 20 collègues de confiance, et un PC (NixOS, x86_64) branché à l'écran et aux enceintes de la salle. Chaque personne a sa propre file de morceaux (YouTube, SoundCloud). Le système joue un morceau de la file de chaque personne, à tour de rôle, pour que personne ne monopolise la musique. Un serveur derrière l'OIDC de l'entreprise gère les files, les droits et les votes pour passer un morceau. Le PC lit la vidéo et le son en plein écran avec `mpv` + `yt-dlp`, sans navigateur. C'est la seule sortie son de la salle. Sur leur appareil, les gens voient ce qui joue et pilotent leur file. Ils peuvent aussi afficher la vidéo en miroir, muette.

Le besoin vient de pubby.club. C'est un service de watch party : chaque navigateur lit la vidéo dans une iframe YouTube/SoundCloud et un serveur synchronise tout le monde. Sur le vieux PC, l'onglet ouvert pendant des heures devient instable, et la synchro entre clients produit un front incohérent.

## Analyse

### Lecture : une seule sortie son, des miroirs muets

**Décidé par l'auteur :** le but est un watch together, avec un écran commun dans la salle et chacun sur son appareil. Pas de collègues à distance pour l'instant.

- **Écran de la salle** = le lecteur (mpv sur le PC). Seule sortie son, seule source de vérité pour la position de lecture.
- **Appareils personnels** = télécommande : file, votes, morceau en cours. En option, un miroir vidéo **muet** via l'iframe YouTube. Le serveur diffuse `play_id` + heure de départ réelle, rapportée par le lecteur. Le client se recale quand l'écart dépasse environ 2 s.
- Raison : dans une même pièce, plusieurs appareils qui jouent le son produisent de l'écho même avec 200 ms d'écart. C'est la synchro du son entre navigateurs qui a cassé pubby. Muet, un décalage de 1 à 2 s ne se voit pas.
- Limites du miroir : vidéos dont l'intégration est interdite, pubs YouTube dans l'iframe, pas de vidéo pour SoundCloud. Le miroir est optionnel : s'il casse, rien d'autre ne casse.
- Un mode audio seul (`--no-video`) reste un réglage de config si le PC peine.

### Construire ou réutiliser

Les six relecteurs concluent qu'il faut construire. Aucun outil existant ne fait la rotation équitable entre files personnelles. Une précision sur le motif de rejet de Mopidy : « une seule file globale » n'est pas une vraie raison. Un service externe pourrait garder la file de Mopidy à un seul morceau et choisir le suivant lui-même. Les vraies raisons :

- Mopidy-YouTube dépend de `yt-dlp` et suit ses changements avec du retard.
- GStreamer est lourd pour le vieux PC.
- Piloter `mpv` directement demande à peu près autant de code que de coller quelque chose à Mopidy.

**À vérifier avant de coder (30 min) : Raveberry**, une app Django + Mopidy avec YouTube, SoundCloud et votes. C'est l'existant le plus proche. Il faut voir si elle gère l'équité par personne et l'OIDC.

### Les plus gros risques sont hors du code

1. **YouTube peut bloquer l'IP du bureau** (vérification anti-bot, ralentissement du débit). Aucun design ne corrige ça. La seule parade est d'utiliser des cookies de compte, avec un risque de bannissement du compte et de violation des CGU.
2. **L'architecture CPU du vieux PC.** `yt-dlp` demande maintenant un runtime JavaScript (Deno par défaut) pour résoudre YouTube. Il n'existe qu'en x86_64 et arm64 : un PC 32 bits est bloqué.

À vérifier tous les deux avant d'écrire du code.

### Topologie : le désaccord principal

Tu as choisi un serveur central et un lecteur client. Le relecteur « scope » y voit la première source de complexité, parce que la séparation réseau impose :

- une identité de service pour le lecteur ;
- un protocole versionné ;
- une logique de reconnexion et de resynchronisation ;
- un comportement défini quand le serveur est en panne ;
- deux cibles de déploiement.

Son alternative pour la v1 : un seul binaire sur le vieux PC, à côté de mpv, qui lui parle par socket local. Plusieurs salles reviennent alors à lancer une instance par salle.

**Décidé par l'auteur :** séparation maintenue. Le lecteur est un client Linux maison (agent + mpv) qui tourne sur le PC NixOS. La v1 n'a qu'une salle. Les règles ci-dessous (`play_id`, reconnexion, identité du lecteur, protocole versionné) sont donc obligatoires.

Contre-argument conservé : avec une seule salle, la séparation n'apporte rien de fonctionnel en v1, c'est un investissement pour plus tard. Pour en réduire le coût, on peut faire tourner le serveur sur le même PC au départ. Le lecteur s'y connecte quand même par le protocole réseau (en local), et on pourra déplacer le serveur ailleurs sans toucher au protocole.

### Qui décide du morceau suivant

- **Le serveur choisit chaque morceau. Le lecteur n'enchaîne jamais seul.**
- Chaque lecture reçoit un identifiant unique (`play_id`) généré par le serveur. Tous les ordres (`play`, `stop`) et tous les retours (`started`, `progress`, `ended` avec la raison : fin, arrêt, erreur) portent cet identifiant.
- Un message avec un identifiant périmé est ignoré. Un double « terminé » ou un vote arrivé en retard n'a donc aucun effet.
- Les votes sont rattachés au `play_id`.
- Serveur en panne : le lecteur finit le morceau en cours puis se tait.

### Reconnexion

- À chaque connexion, le lecteur annonce son état : version du protocole, identité, version de `yt-dlp`, `play_id` en cours, position.
- Le serveur répond avec un état complet. Il ne rejoue pas les événements manqués.
- Il réconcilie : même `play_id`, rien à faire ; lecteur à l'arrêt, le serveur clôt le morceau et envoie le suivant ; `play_id` inconnu, le serveur laisse finir ou arrête.
- Une coupure réseau n'arrête jamais l'audio.
- Reconnexion avec attente croissante de 1 à 30 s.
- Le serveur accepte la version courante du protocole et la précédente. Les autres sont refusées et signalées comme « incompatible ».

### Présence et départ : conflit avec ta décision

Tu as décidé que quelqu'un qui part est retiré des files. Tous les relecteurs déconseillent de mesurer la présence par la connexion WebSocket : un portable en veille ou un onglet fermé fait sortir quelqu'un qui écoute toujours. Ils proposent :

- On reste dans la rotation tant que sa file n'est pas vide.
- Un bouton explicite « mettre ma file en pause / partir ». Un admin peut aussi mettre en pause ou vider la file de quelqu'un.
- En option, retrait automatique après 60 à 120 min sans aucune activité, ou en fin de journée.
- (Proposition des relecteurs, rejetée par l'auteur, voir plus bas) Partir ne supprime pas les morceaux. Revenir remet la personne en fin de tour.

Variante proposée par un relecteur : délai de grâce de 3 min après la dernière déconnexion.

**Décidé par l'auteur :** une personne déconnectée depuis 2 à 3 min sort de la rotation. C'est simple, mais il faut garder l'onglet ouvert pour rester dans la rotation. Sur mobile, le navigateur coupe le WebSocket peu après le verrouillage de l'écran. Conséquence acceptée.

**Décidé par l'auteur, contre l'avis des relecteurs :** au-delà de 2-3 min de déconnexion, **la file est supprimée**. Le morceau en cours, s'il appartient à cette personne, joue jusqu'à la fin. Rouvrir la page la remet en fin de tour, avec une file vide.
Risque accepté : un téléphone verrouillé plus de 3 min fait perdre toute la file, et il faut tout remettre. Atténuation peu coûteuse : afficher clairement le délai et le statut (« tu seras retiré dans 2 min si tu te déconnectes »).
Le bouton « je pars » fait la même chose, tout de suite.

### Algorithme de rotation

La rotation est une liste ordonnée de membres et un pointeur sur le dernier servi. Le suivant est le premier membre après le pointeur dont la file n'est pas vide.

| Cas | Comportement proposé |
|---|---|
| Nouvel arrivant | Placé en fin de tour actuel (à confirmer) |
| Morceau passé ou en échec | Consomme le tour de la personne |
| Toutes les files vides | Le lecteur s'arrête, le premier ajout relance |
| Une seule personne | Ses morceaux s'enchaînent |
| Suppression du morceau en cours | Équivaut à un skip par son propriétaire |

Test d'acceptation : A a 2 morceaux, B en a 1, C aucun. L'ordre attendu est A1, B1, A2.

### Vote pour passer

- Le propriétaire du morceau et les admins passent instantanément.
- Un vote par personne et par `play_id`, retirable.
- Afficher la progression (« 2/5 pour passer »).
- **Base du seuil, à trancher :**
  - Majorité des relecteurs : les auditeurs présents, avec `max(2, ceil(ratio × présents))`. Sinon, 3 personnes avec une file peuvent l'emporter sur 15 auditeurs.
  - Alternative plus simple : la moitié des personnes qui ont une file, minimum 2. Pas besoin de notion de présence.
- Question ouverte : la musique joue-t-elle quand la salle est vide ?

### Salles et files personnelles

« Une file par personne » et « plusieurs salles » se contredisent. Il faut choisir entre une file par (personne, salle) et une personne dans une seule salle à la fois. La question disparaît si la v1 n'a qu'une salle.

### Sécurité : chemin des URL non fiables (relecture approfondie avant merge)

- À l'ajout, le serveur appelle `yt-dlp --ignore-config --no-playlist -J --use-extractors youtube,soundcloud -- <url>`, sans shell, avec un timeout de 20 s et au plus 2 appels simultanés.
- Il ne garde que `<source>:<id>` (ex. `yt:dQw4w9WgXcQ`) et reconstruit une URL propre. **La chaîne collée par l'utilisateur n'atteint jamais le lecteur ni mpv.**
- mpv est une deuxième surface d'injection. `loadfile` accepte `file://`, `edl://`, des chemins locaux et des playlists. Les commandes IPC sont envoyées uniquement en tableaux JSON, et le socket IPC est en mode 0600.
- Refusés : les directs (`is_live`), les playlists et mixes YouTube (`list=RD…`), les extraits de 30 s SoundCloud Go+ (repérés à leur durée).
- Les liens courts `on.soundcloud.com` redirigent n'importe où : soit on les résout via l'extracteur de `yt-dlp`, soit ils sont exclus de la v1.
- La durée est affichée, avec un avertissement au-delà de 10 min. La règle des 10 min reste une convention sociale, pas un blocage.

### Résoudre le flux sur le lecteur

Les URL googlevideo expirent après environ 6 h et sont liées à l'IP qui les a résolues. Une URL obtenue par le serveur peut donc renvoyer 403 sur le lecteur. Le serveur ne récupère que les métadonnées. Le lecteur résout le flux au moment de jouer, via le `ytdl_hook` de mpv qui pointe vers le binaire `yt-dlp`. Aucune URL de flux n'est stockée.

### Pannes de yt-dlp

- Un morceau en échec est marqué « échec », son auteur est prévenu avec la raison, et la rotation avance.
- Pas de nouvel essai automatique en v1.
- **Disjoncteur :** après 3 échecs consécutifs, la salle se met en pause et les admins sont alertés. Sinon un `yt-dlp` cassé vide toutes les files en quelques secondes.

### Mises à jour de yt-dlp

- Binaire standalone (pas le paquet de l'OS ni pip), mis à jour chaque jour par un timer systemd (`yt-dlp -U`).
- Le binaire précédent est conservé. Un test sur un ID YouTube et un ID SoundCloud connus suit chaque mise à jour, avec retour arrière et alerte en cas d'échec.
- Le runtime JS est installé et sa version épinglée.
- Avec deux machines (serveur + lecteur), il y a deux `yt-dlp` qui peuvent diverger. Leurs versions sont exposées dans le message de connexion et sur `/health`.
- Pas de cookies de compte sauf nécessité, et la politique est écrite noir sur blanc.
- Repli documenté : l'API YouTube Data. Une recherche coûte 100 unités sur un quota de 10 000 par jour.

### yt-dlp sous NixOS (le lecteur tourne sous NixOS, x86_64)

La section précédente (binaire standalone + `yt-dlp -U`) ne s'applique pas telle quelle :
- `yt-dlp -U` ne peut pas modifier un binaire du `/nix/store`.
- Le binaire standalone Linux de `yt-dlp` est compilé pour une distribution classique et ne démarre pas sous NixOS sans `nix-ld` ou `steam-run`.

Options :
- **A (recommandée) :** `yt-dlp` et `deno` pris dans `nixpkgs-unstable`. Une mise à jour automatique (`flake update` + rebuild) tourne chaque jour, avec un test sur un ID YouTube et un ID SoundCloud connus. En cas d'échec, `nixos-rebuild --rollback`. Reste à vérifier le délai entre une release de `yt-dlp` et son arrivée dans unstable.
- **B :** un overlay qui épingle la dernière release de `yt-dlp` (version + hash), avec une mise à jour scriptée. Plus rapide que A, mais c'est du code à maintenir.
- **C :** activer `programs.nix-ld` et gérer le binaire standalone hors du store dans un dossier d'état (`/var/lib/...`). Ça marche, mais on sort du modèle déclaratif.

Avantage de NixOS : le lecteur (service systemd mpv + agent, utilisateur dédié, ALSA) se décrit en un module NixOS. La machine est donc reconstructible par définition.

### Recherche

`yt-dlp --flat-playlist -J -- "ytsearch5:<requête>"` (ou `scsearch5:`). La recherche se lance à la validation, pas à chaque frappe, avec un cache de quelques minutes. Sans `--flat-playlist`, `yt-dlp` extrait chaque résultat en entier : c'est N fois plus lent. Elle doit tourner depuis le réseau du bureau, car une IP de datacenter déclenche plus vite les vérifications anti-bot.

### Identité du lecteur

- Recommandé : un jeton aléatoire par lecteur, émis et révocable par un admin, dont le serveur ne stocke que le hash. Il est envoyé en en-tête `Bearer` sur un WebSocket sortant et limité à « jouer / rendre compte » pour une salle.
- OIDC client credentials : possible, mais demande un enregistrement chez le fournisseur et un rafraîchissement de jeton. Le jeton n'a pas d'utilisateur, donc pas de claims de groupe.
- À éviter : le device flow, qui lie le PC à un compte humain et tombe en silence quand le jeton expire.
- Si le serveur tourne sur le PC, cette identité n'existe plus.

### Auth des utilisateurs

- **Option A :** OIDC authorization code + PKCE dans l'app, puis un cookie de session HttpOnly SameSite=Lax. Vérifier l'en-tête `Origin` à l'ouverture du WebSocket, contre le détournement cross-site.
- **Option B :** un reverse proxy OIDC (oauth2-proxy ou le SSO existant de l'entreprise) qui transmet l'identité en en-tête. L'app n'accepte cet en-tête que du proxy et n'écoute que sur localhost ou le réseau du proxy.
- Admins : une liste de `sub` ou d'e-mails en config, tant qu'on n'a pas confirmé que le fournisseur envoie les groupes. Les groupes ne se rafraîchissent qu'à la connexion.
- Écrire un tableau des actions par rôle : voter, forcer le skip, supprimer le morceau d'un autre, mettre une file en pause, gérer les lecteurs.

### Blancs entre morceaux

Extraction plus challenge JS : 5 à 20 s sur du vieux matériel. En v1, on accepte le blanc. Plus tard, le serveur peut envoyer un `preload` 30 à 60 s avant la fin. Ne pas utiliser la playlist interne de mpv, qui enchaînerait seule et casserait la règle « le serveur décide ».

### Lecteur : machine à états

`IDLE → RESOLVING → PLAYING → (ENDED | FAILED) → IDLE`, avec `stop` accepté depuis n'importe quel état. « Déconnecté » est un indicateur à part, pas un état de lecture. Si `started` n'arrive pas dans les 30 s après `play`, le morceau est compté en échec.

### Persistance

SQLite, migrations versionnées dès le départ, copie du fichier avant chaque migration. On persiste les files, la rotation et son pointeur, et le `play_id` courant. Les votes et la présence restent en mémoire. On stocke l'ID canonique, jamais l'URL collée. Un relecteur juge qu'un snapshot JSON en mémoire suffit pour la v1.

### Exploitation du vieux PC

- Debian minimale, utilisateur système dédié, systemd avec `Restart=always`.
- ALSA en direct, sans session graphique ni PipeWire.
- mpv lancé en plein écran avec `--idle --fullscreen --ytdl-format="bestvideo[height<=720][vcodec^=avc1]+bestaudio/best[height<=720]" --hwdec=auto --input-ipc-server`. Le 720p en H.264 permet le décodage matériel sur un PC modeste. Mesurer la charge CPU avant d'augmenter. Sur SoundCloud, pas de vidéo : afficher la pochette ou un écran « en cours ».
- mpv est redémarré si l'IPC ne répond plus pendant 10 s. Le serveur signale le lecteur si la position n'avance plus depuis 30 s.
- journald plafonné. Machine sans état, reconstructible par script.
- À vérifier : x86_64, au moins 2 Go de RAM, Ethernet filaire. Mesurer le temps entre `yt-dlp -g` et le premier son.

### Observabilité

- Chaque échec remonte l'ID du morceau, l'extracteur, la version de `yt-dlp` et la fin du stderr.
- Les erreurs anti-bot YouTube sont distinguées des autres.
- Afficher « lecteur hors ligne » et les versions.
- Journaliser les modifications de file et les votes, pour pouvoir répondre à « pourquoi mon morceau a disparu ».

### Front : la leçon de pubby

Une seule page rendue côté serveur (HTML simple ou htmx), sans SPA ni chaîne de build. Mises à jour par SSE ou polling toutes les 2-3 s. Contenu minimal :

- le morceau en cours (titre, qui l'a mis, temps restant) ;
- ta position (« dans N tours, environ M min ») ;
- l'ordre de rotation à venir ;
- la progression du vote et qui a voté ;
- ton statut (dans la rotation ou en pause) ;
- les échecs (« X n'a pas pu être joué : raison »).

### Vocabulaire à fixer

- **Skip** : terminer le morceau en cours.
- **Retirer** : supprimer un morceau à venir.
- **Skip forcé** : un admin passe le morceau sans vote.
- **Admin** : global ou par salle, à décider.
- **« Lecteur »** : un seul terme dans tout le projet.

## Objectifs et non-objectifs

**Dans le périmètre (v1) :**
- une salle ;
- serveur séparé et client lecteur Linux (agent + mpv), reliés par un protocole versionné (`play_id`, état complet à la reconnexion) ;
- jeton de service révocable pour le lecteur ;
- module NixOS pour le lecteur ;
- login OIDC, admins listés en config ;
- une file par personne et la rotation équitable ;
- départ explicite (bouton) ou après 2-3 min de déconnexion : sortie de la rotation et suppression de la file. Une file vide sort aussi de la rotation ;
- votes pour passer, skip instantané pour le propriétaire et les admins ;
- ajout par URL (canonisée côté serveur) et recherche `ytsearch5` / `scsearch5` ;
- mpv piloté par IPC JSON, `yt-dlp` standalone mis à jour automatiquement avec test et retour arrière ;
- remontée des échecs et disjoncteur ;
- une page rendue côté serveur.

**Hors périmètre (reporté) :**
- spectateurs distants avec son synchronisé. Le protocole garde déjà `play_id` + heure de départ, donc l'ajout restera possible sans refonte ;
- plusieurs salles (ou une instance par salle) ;
- mapping des groupes OIDC ;
- présence par WebSocket avec délai de grâce ;
- préchargement ;
- réordonnancement de sa file ;
- historique ;
- cookies et PO tokens ;
- contrôle du volume ;
- application d'une durée max.

## Alternatives écartées

| Option | Raison du rejet |
|---|---|
| pubby.club | Rejeté par l'auteur : SaaS fermé, lecture dans le navigateur instable sur le vieux PC, synchro multi-clients qui rend le front incohérent. |
| Spotify Jam / Festify | Rejeté par l'auteur : catalogue Spotify uniquement, l'équipe veut YouTube/SoundCloud. |
| MPD / Mopidy + Mopidy-Party / Iris | Pas de rotation équitable par personne. Mopidy-YouTube suit les changements de `yt-dlp` avec retard, GStreamer est lourd sur le vieux PC, et la colle nécessaire équivaut à piloter mpv directement. |
| Navidrome / Jellyfin jukebox | Bibliothèque locale uniquement. |
| Snapcast | Inutile : une seule sortie audio par salle. |
| Raveberry | **Pas encore évalué.** À vérifier avant de coder (équité par personne, OIDC). |

## Décisions prises et points à trancher avant `/egm-draft`

**Décidé :**
- Sources : YouTube et SoundCloud via `yt-dlp`, pas d'API officielle sauf en repli.
- Une file personnelle par personne, jouées à tour de rôle.
- Le vote pour passer est toujours actif. Les admins tranchent.
- Le lecteur (vieux PC) contrôle la lecture. Le serveur est la source de vérité pour les files, les droits et les votes.
- Utilisateurs de confiance : on évite les abus accidentels, mais les permissions restent vérifiées côté serveur.
- 10 min max : convention sociale, non appliquée par le système.
- Petite équipe de mainteneurs : une seule stack, un seul processus serveur.

**À trancher :**

| # | Question | Option proposée par défaut |
|---|---|---|
| 1 | ~~Topologie~~ | **Décidé :** serveur central + lecteur = client Linux maison (agent + mpv sur le PC NixOS). Une seule salle en v1. |
| 2 | ~~Présence~~ | **Décidé :** retrait de la rotation après 2-3 min sans connexion. |
| 3 | ~~Partir supprime-t-il les morceaux ?~~ | **Décidé :** oui, la file est supprimée. Le morceau en cours finit. |
| 1b | ~~Modèle de lecteur~~ | **Décidé (2026-12-09, pendant le draft) :** lecteur web en kiosque avec iframes officielles YouTube/SoundCloud. Remplace « mpv + yt-dlp sans navigateur ». `yt-dlp` ne sert plus que côté serveur, pour la recherche et les métadonnées. Le serveur est en Go. |
| 3b | ~~Algorithme~~ | **Décidé :** tour de rôle simple, un morceau par personne. Pas de pondération par durée. |
| 4 | Base du seuil de vote | Auditeurs présents, minimum 2. |
| 5 | Place d'un nouvel arrivant | Fin du tour actuel. |
| 6 | File par (personne, salle) ou une salle à la fois | Disparaît si la v1 n'a qu'une salle. |
| 7 | Vieux PC : RAM, Ethernet, temps jusqu'au premier son | 64 bits et NixOS confirmés. Le reste est à mesurer. |
| 7b | Mise à jour de `yt-dlp` sous NixOS | Voir « yt-dlp sous NixOS ». |
| 8 | Le fournisseur OIDC envoie-t-il les groupes ? Existe-t-il un proxy SSO ? | Admins en config. |
| 9 | Blocage anti-bot YouTube : accepter les coupures ou utiliser des cookies ? | Accepter, pas de cookies. |
| 10 | Langage | Go (binaire unique, simple à déployer sur un vieux PC) ou TypeScript. |
| 11 | Raveberry couvre-t-il déjà le besoin ? | À vérifier. |

## Tests d'acceptation v1

1. Une connexion WebSocket sans authentification, ou avec un `Origin` étranger, est refusée.
2. Un jeton de lecteur révoqué ou invalide reçoit 401. Un jeton de lecteur ne peut pas appeler les endpoints utilisateur ou admin.
3. Les liens youtu.be, youtube.com/watch et soundcloud.com sont stockés sous forme d'ID canonique. Un domaine hors liste, une playlist, un direct, ou une URL qui commence par `-` sont refusés.
4. A a 2 morceaux, B en a 1, C aucun : l'ordre est A1, B1, A2.
5. Le seuil de vote est respecté et les votes repartent à zéro au morceau suivant. Le skip est instantané pour le propriétaire et pour un admin.
6. Une personne déconnectée depuis plus de 3 min (ou qui clique « je pars ») sort de la rotation et sa file est supprimée. Si elle était en train de jouer, le morceau en cours va jusqu'au bout. Une reconnexion à 2 min ne change rien.
7. Serveur tué en plein morceau : le morceau finit, puis silence. Au redémarrage, le suivant joue, sans double lecture.
8. Lecteur coupé du réseau pendant 60 s : la lecture continue, l'état est juste à la reconnexion, aucun double « terminé ».
9. Un morceau non résolu est marqué en échec et son auteur prévenu. 3 échecs consécutifs mettent la salle en pause.
10. Un événement avec un `play_id` en double ou périmé ne modifie pas l'état.
11. Après une coupure de courant, le PC rejoue de l'audio sans intervention humaine.
12. Une mise à jour cassée de `yt-dlp` échoue au test et l'ancienne version est restaurée.
13. Un lecteur avec une version de protocole non supportée est refusé avec une erreur visible.

## Non vérifié

Les relecteurs n'avaient pas accès au web. Restent à vérifier dans la doc actuelle :

- les options `--js-runtimes` et `--use-extractors` de `yt-dlp` ;
- si le `ytdl_hook` de mpv passe bien `--` à `yt-dlp` ;
- les fonctionnalités de Raveberry ;
- le comportement du fournisseur OIDC de l'entreprise.
