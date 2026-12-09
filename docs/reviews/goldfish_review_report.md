# Rapport de résolution de la revue Goldfish

**Cible :** `docs/designs/teubby.md` (document complet)
**Source :** `consolidated_review_report.md` (les identifiants A/B/M renvoient à ce rapport)

Décisions de l'auteur reçues le 2026-12-09 :
- garder l'OIDC dans l'application ;
- garder une CLI pour les lecteurs ;
- pas de recherche, uniquement des liens ;
- garder les tables SQL ;
- déploiement sur un serveur ;
- garder la règle de présence de 150 s ;
- évaluation de CyTube, SyncTube et Raveberry : l'auteur ne sait pas.

Les constats sont regroupés par point consolidé pour limiter la taille du rapport.

## Escalade (avis de l'auteur nécessaire)

| ID | Constat | Catégorie | Justification | Modification proposée |
|---|---|---|---|---|
| A4b | Z5-6 : retirer le miroir muet de la v1 | **ESCALATE** | Le document ne dit pas si le miroir est un besoin. Dans le brainstorm, l'auteur voulait que chacun voie la vidéo sur son appareil, mais il n'a pas tranché le miroir pendant la revue. | Aucune par défaut (le miroir reste optionnel). Si l'auteur le retire : supprimer la section Miroir et `youtube-nocookie` de la CSP. |

## Contestés (décision de l'auteur inscrite dans le document)

| ID | Constat | Catégorie | Justification |
|---|---|---|---|
| A2 | Z5-3 : remplacer l'OIDC dans l'application par oauth2-proxy | CONTEST | Décision de l'auteur, inscrite dans l'Alt. I : l'OIDC est préféré. Les correctifs de sécurité qui en découlent (M5, M8) sont appliqués. |
| A3 | Z5-4 : remplacer la table `players` et la CLI par un secret unique | CONTEST | L'auteur garde la CLI. Les défauts qu'elle entraîne (B3, B4, C4) sont corrigés plus bas. |
| A5 | Z5-7 : remplacer les tables par un instantané JSON | CONTEST | L'auteur garde les tables. Les défauts liés (B5, B7, M13) sont corrigés. |
| A6 | D7 : retrait doux sur téléphone | CONTEST | L'auteur garde la règle des 150 s. Elle est inscrite comme risque accepté (voir M17). |

## Correctifs proposés

| ID | Catégorie | Modification proposée |
|---|---|---|
| A1 | PROPOSE FIX | Alt. E : « non évalué ; risque accepté par l'auteur », avec une ligne dans Risks. Open Questions : l'évaluation reste une action facultative. |
| A4a | PROPOSE FIX | **Supprimer la recherche** : section Recherche, messages `search` et `search_results`, fichier n°16, cas de test de recherche, l'Open Question sur la recherche, et la forme `queue.add{key}` (il ne reste que `url`). Les constats R6, C6 et Z5-5 deviennent sans objet. Ajouter la recherche aux Future Improvements. |
| A5b | PROPOSE FIX | **Déploiement sur un serveur** : le serveur tourne sur une machine interne derrière un reverse proxy TLS. Le PC de la salle ne fait tourner que le kiosque. Le module NixOS est découpé en `services.teubby` (serveur) et `services.teubby-kiosk` (PC). |
| B1 | PROPOSE FIX | Rotation = liste ordonnée `rotation(position)`. La personne servie passe en fin de liste. Un nouvel arrivant est inséré juste avant la dernière position (fin du tour en cours). Un départ supprime la ligne. On supprime `last_served_sub` et `joined_seq`. On ajoute les tests « le propriétaire en cours sort de la rotation » et « la personne servie en dernier part ». |
| B2 | PROPOSE FIX | Supprimer `seq`. Principe 4 : le client affiche le dernier `state` reçu sur sa connexion. |
| B3 | PROPOSE FIX | Révocation : à chaque `Tick` (5 s), le hub relit la session du lecteur connecté et `players.revoked_at`. Si l'un des deux est invalide, il ferme la connexion avec le code 4003. La même vérification s'applique aux sessions utilisateur supprimées. On ajoute un test. |
| B4 | PROPOSE FIX | `TEUBBY_TRUSTED_PROXIES` (liste de CIDR). Si `RemoteAddr` appartient à cette liste, on prend la valeur la plus à droite de `X-Forwarded-For`, sinon on prend `RemoteAddr`. Nouveau fichier `internal/auth/ratelimit.go` (map bornée et purge). Test avec un en-tête XFF forgé. |
| B5 | PROPOSE FIX | DDL complet de `001_init.sql` dans le plan : `sessions.kind` et `player_id` avec un `CHECK`, `UNIQUE(players.token_hash)`, `UNIQUE(queue_items.user_sub, position)`, les clés étrangères, et la ligne `room` initiale. Session lecteur : 365 jours, sans prolongation glissante. On supprime `last_seen_at` et `TouchPlayer`. |
| B6 | PROPOSE FIX | Routes `GET /{$}`, `GET /player/login`, `POST /player/login`, `GET /static/`. Test « 404 sur une route inconnue ». |
| B7 | PROPOSE FIX | DSN `file:<path>?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_txlock=immediate`, driver `"sqlite"`. |
| C4 | PROPOSE FIX | Utilisateur système statique `teubby` au lieu de `DynamicUser`. La CLI passe par le wrapper `teubby-ctl` (`sudo -u teubby`). La sauvegarde tourne sous `User=teubby`. |
| M1 | PROPOSE FIX | `hello{play_id?, status: playing\|ended\|idle, position_s?}`. Trois règles de réconciliation, plus un `start_s` dans `play`. |
| M2 | PROPOSE FIX | Kiosque avec `Restart=always`. Objectif réduit : une coupure réseau ou un plantage du navigateur est rattrapé en moins d'une minute, et un onglet figé est visible dans `/healthz` et dans une `notice` aux admins. |
| M3 | PROPOSE FIX | Un `timeout` remet le morceau en tête de la file de son propriétaire et ne compte pas pour le disjoncteur. Seuls les `failed{code}` comptent. |
| M4 | PROPOSE FIX | Le serveur envoie `reload` au moment du `ended` si `TEUBBY_PLAYER_RELOAD` est dépassé. Le code 4001 `replaced` n'entraîne pas de reconnexion. |
| M5 | PROPOSE FIX | Admins désignés par `sub`, ou par e-mail seulement si `email_verified=true`. `is_admin` est calculé depuis la config à chaque commande (la colonne sert à l'affichage). Session : 7 jours glissants, avec un maximum absolu de 30 jours. Scopes `openid profile email`. Fonctions PKCE de `x/oauth2`. |
| M6 | PROPOSE FIX | Origine publique normalisée au chargement. On compare exactement `Origin` (403) après la session (401), puis on passe `OriginPatterns` = l'hôte public. |
| M7 | PROPOSE FIX | Table de règles par hôte dans le fichier n°13 : premier `v` seulement, chemin décodé, `%2F` refusé, slash final et query SoundCloud ignorés, majuscules acceptées puis mises en minuscules. Le fuzz vérifie `Parse(Canonical) == Ref`. Test `watch?v=-execABCDEF`. |
| M8 | PROPOSE FIX | Les pages `/`, `/player` et `/player/login` sont rendues par `html/template` avec `<meta name="csrf-token">`, lu par le JS externe. Cookie de pré-login `teubby_csrf_pre`. |
| M9 | PROPOSE FIX | `exec.CommandContext(ctx, …)`, `WaitDelay=2s`, arrêt au-delà de 5 Mo, faux binaire en `#!/bin/sh`. |
| M10 | PROPOSE FIX | `live_status` ∉ {is_live, is_upcoming, post_live}. Un `playable_in_embed` absent vaut true. Extrait SoundCloud : `duration` ≤ 30 s, ou un `format_id` qui contient `preview` (non vérifié). On ajoute `ErrPreviewOnly` et `preview_only`. |
| M11 | PROPOSE FIX | `deno` dans le `PATH` du service (nixpkgs). Vérification dans le test E2E n°1 (non vérifié). |
| M12 | PROPOSE FIX | `TEUBBY_OIDC_CLIENT_SECRET_FILE=%d/oidc-secret`. Sauvegardes `backups/teubby-YYYYMMDD.db`, 7 copies, rotation dans `teubby backup`. Kiosque avec `services.cage`. |
| M13 | PROPOSE FIX | Sauvegarde avant migration par `VACUUM INTO`, qui échoue si la cible existe. |
| M14 | PROPOSE FIX | Signatures `Room.Do(ctx, Cmd) (Result, error)`, `Hub.Publish(Snapshot)`, `Hub.SendPlayer(msg)`. Les droits sont vérifiés dans la Room. Canal `cmds` de 64 places : s'il est plein, `error busy`. Chaque connexion traite ses messages un par un. Table erreur → code. `startNext` retire la personne dont la file est vide. |
| M15 | PROPOSE FIX | Plan en 6 phases, chacune compile et passe ses tests. |
| M16 | PROPOSE FIX | Open Questions : on retire les questions tranchées (transport, admins, ratio, recherche). On garde les pubs, l'intervalle de rechargement, le nouvel arrivant et l'existant. |
| M17 | PROPOSE FIX | Nouvelle section `## Risks & Mitigations` de 8 lignes : `yt-dlp` cassé, blocage anti-bot, pubs plus longues que le timeout, onglet dégradé, perte de SQLite, instance unique, Alt. E non évaluée, files vidées sur téléphone (risque accepté). |
| M18 | PROPOSE FIX | Lecteur : CLI partout (pas d'« interface admin »). Pause : définie comme « plus d'enchaînement, le morceau en cours continue », et retirée des Non-Goals. Alertes : `notice` aux admins connectés et `/healthz`. Miroir : `position_s + (now − position_at)`, horloge du serveur envoyée dans `state.server_time`. |
| M19 | PROPOSE FIX | Objectif « état unique » : 2 s au plus. Ligne 151 corrigée. Alt. F : « hypothèse non mesurée ». Future Improvements : ton prudent. Tests E2E mesurables. |
| M20 | PROPOSE FIX | `## Additional Resources` et `## Future Improvements` passent en H2. |
| Mineurs (sélection) | PROPOSE FIX | Accepter seulement `v` (pas `v-1`). Un seul seuil de limite de débit WS. « Rejected by author » devient « Rejeté par l'auteur ». `backup` ajouté aux sous-commandes et n°34 fusionné avec le n°2. CSP : `wss://`, `*.ytimg.com`, code d'erreur 153. Ordre d'arrêt. Tick horaire de purge. Les votes d'une personne partie sont retirés. Diagramme réaligné. |
| Autres mineurs | DECLINE | Z5-13 et Z5-14 (doublons Technical Plan / plan), S7, S8, T6 à T8, comp-8 à comp-10, Y5 : du style uniquement, sans effet sur l'implémentation. |

**Totaux :** 1 escalade, 4 contestés, 33 correctifs proposés, environ 12 mineurs déclinés.
