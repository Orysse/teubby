# Étape 9 : le plan est-il prêt à implémenter ?

Cible : `docs/designs/teubby.md`, plan d'implémentation (l. 420-724). Trois relecteurs sans contexte : implémentation, exactitude technique, style. **Verdict des deux relecteurs techniques : pas prêt.**

## Implémentation (egm-implementation-readiness)

| # | Gravité | Où | Problème | Correctif proposé |
|---|---|---|---|---|
| R1 | **Bloquant** | l.438, 510, 718 | La CLI `player revoke` tourne dans un autre processus : elle ne peut pas joindre le hub, donc le test E2E 9 ne peut pas passer. | Au `Tick`, relire en base la session et `revoked_at` du lecteur connecté. Si besoin, fermer avec le code 4003. |
| R2 | **Bloquant** | l.509, 287 | La limite « 5 tentatives par IP » ne marche pas derrière le proxy : toutes les requêtes arrivent de 127.0.0.1. | `TEUBBY_TRUSTED_PROXIES`, et ne lire `X-Forwarded-For` que si la requête vient de ce proxy. Ajouter un `ratelimit.go` borné et un test avec un en-tête XFF forgé. |
| R3 | **Bloquant** | l.470, 495 | Le schéma SQL n'est pas écrit. Il manque `sessions.kind` et `player_id`, les contraintes `UNIQUE`, `FK`, `CHECK`, et la ligne initiale de `room`. La durée de session du lecteur n'est pas chiffrée. | Écrire le DDL complet de `001_init.sql` dans le plan. Session lecteur : 365 jours, sans prolongation glissante. |
| R4 | Majeur | l.445, 485 | `is_admin` reste figé tant que la session n'expire pas. Désigner un admin par son e-mail sans `email_verified` permet une élévation de droits. | Calculer `is_admin` à partir de la config à chaque chargement de session. Exiger `email_verified`. |
| R5 | Majeur | l.563, 658 | `seq` repart à 0 après un redémarrage : les clients se figent (cas du test E2E 5). | Remettre `seq` à 0 à chaque reconnexion, ou ajouter un `epoch`. |
| R6 | Majeur | l.244, 549 | `queue.add{key}` n'est pas validé, et `sc:<id>` ne permet pas de reconstruire une URL. | Valider le format par regex, et n'accepter une clé que si elle est dans `tracks` ou dans le cache de recherche. |
| R7 | Majeur | l.522-524 | Les règles de `urlparse` ne sont pas tranchées : `v` en double, `%2F`, slash final, `?si=`, majuscules dans le chemin SoundCloud, couples hôte × chemin. Le test `-exec` ne sert à rien. | Une table de règles par hôte. Remplacer le test par `watch?v=-execABCDEF`. Ajouter au fuzz la propriété `Parse(Canonical) == Ref`. |
| R8 | Majeur | l.621 | Derrière un proxy, `Accept` compare `Origin` à `Host`, qui a été réécrit : toutes les connexions seraient refusées. | Comparer `Origin` exactement à `PUBLIC_ORIGIN` normalisée, puis `OriginPatterns` = l'hôte public. |
| R9 | Majeur | l.496, 501, 649-660 | Le plan ne dit pas comment le jeton CSRF arrive dans des pages statiques sans script inline. | Utiliser `html/template` pour les pages, ou un champ `me.csrf`. Nommer le cookie de pré-login. |
| R10 | Majeur | l.561-566, 665 | Le contrat Room↔hub est flou : signatures, canal plein, où se vérifient les droits. Il manque une table erreur → code. | Signatures `Room.Do`, `Hub.Publish` et `Hub.SendPlayer`, plus une table des erreurs. |
| R11 | Majeur | l.427 | 36 fichiers à plat, sans phases. | Découper en 6 phases, chacune compile et passe `go test`. |
| R12 | Mineur | l.458, 586, 679, 685 | `PurgeExpiredSessions` n'est jamais appelée. Les notices en attente ne sont pas gardées. La rotation des 7 sauvegardes n'est pas décrite. | Ajouter un `Tick` horaire, documenter la map des notices et le nom des fichiers de sauvegarde. |

## Exactitude technique (egm-codebase-details)

Ce relecteur a travaillé de mémoire, sans accès réseau. Les points qu'il n'a pas pu vérifier sont marqués [nv].

| # | Gravité | Où | Problème | Correctif proposé |
|---|---|---|---|---|
| C1 | **Bloquant** | l.636 | Motifs `ServeMux` invalides : `GET\|POST /player/login` ne correspond jamais, `/static/*` est pris au sens littéral, et `GET /` attrape toutes les URL. | Deux motifs séparés pour GET et POST, `GET /static/` avec `FileServerFS`, `GET /{$}`, et un test qui vérifie le 404. |
| C2 | **Bloquant** | l.456 | Les PRAGMA ne s'appliquent qu'à une connexion du pool. Les autres connexions n'ont pas les clés étrangères, et une transaction peut échouer en `SQLITE_BUSY`. | DSN avec `_pragma=...` et `_txlock=immediate`, ou `SetMaxOpenConns(1)`. Nom du driver : `"sqlite"`. |
| C3 | Majeur | l.471 | En mode WAL, copier le fichier avant une migration peut produire une sauvegarde incohérente. | Utiliser `VACUUM INTO`, et faire échouer si la cible existe déjà. |
| C4 | Majeur | l.438, 677, 692 | La CLI lancée en root crée des fichiers `-wal` en root, dans un dossier `DynamicUser` : le service ne peut plus écrire. | Un wrapper `systemd-run` avec le même utilisateur, ou un utilisateur statique `teubby`. |
| C5 | Majeur | l.539-541 | `is_live` ne couvre pas les premières, `playable_in_embed` n'existe que pour YouTube, et le critère « titre » pour détecter un extrait ne peut pas être implémenté. | Utiliser `live_status`, considérer qu'un `playable_in_embed` absent vaut true, et donner un critère exact pour les extraits [nv]. |
| C6 | Majeur | l.548-549 | `scsearch --flat-playlist` renvoie peut-être des URL `api.soundcloud.com`, que `Parse` rejette [nv]. | Prendre le permalink, et ajouter une fixture réelle. |
| C7 | Majeur | l.539 | `yt-dlp` récent demande un runtime JS (deno) pour YouTube [nv]. | Décider explicitement : ajouter deno au PATH, ou documenter que les métadonnées suffisent. |
| C8 | Majeur | l.539 | `CommandContext` sans `ctx`, pas de `WaitDelay`, et un `LimitReader` qui peut bloquer le processus. Le shebang `/usr/bin/env` n'existe pas dans le sandbox Nix. | Ajouter `WaitDelay`, tuer le processus au-delà de 5 Mo, utiliser `#!/bin/sh`. |
| C9 | Majeur | l.485, 445 | Admin désigné par e-mail sans `email_verified`. Les scopes ne sont pas fixés. | Scopes `openid profile email`, et les helpers PKCE de `x/oauth2` (`GenerateVerifier`, `S256ChallengeOption`, `VerifierOption`). |
| C10 | Majeur | l.509 | Limite par IP derrière un proxy (même problème que R2). | — |
| C11 | Majeur | l.677, 679 | Chemin du secret (`%d/oidc-secret`), rotation des sauvegardes et session graphique du kiosque ne sont pas précisés. | Fixer les trois. Kiosque : `services.cage`. |
| C12 | Mineur | l.638, 621 | Ajouter `wss://` et `*.ytimg.com` à la CSP, et le code IFrame 153 [nv]. Détails de `coder/websocket` : `SetReadLimit`, une boucle `Read` est nécessaire pour `Ping`, codes d'état. Ordre d'arrêt : `Shutdown`, fermeture 1001, Room, base. | — |

## Style (egm-style)

| # | Gravité | Où | Problème | Correctif proposé |
|---|---|---|---|---|
| Y1 | Majeur | l.541, 540, 665 | Le critère « extrait » n'est pas testable. `ErrPreviewOnly` est absent des erreurs et des codes. | Nommer le champ vérifié, et ajouter `preview_only`. |
| Y2 | Majeur | l.596 | « Signale bloqué » ne dit pas ce qui se passe. Les délais sont écrits en dur au lieu de renvoyer à la variable de config. | Citer `TEUBBY_START_TIMEOUT` et décrire l'action précise. |
| Y3 | Majeur | l.713, 717 | Les tests E2E ne sont pas mesurables (« état juste », « mémoire stable »). | Fixer des critères chiffrés. |
| Y4 | Mineur | l.659 | « Toutes les `TEUBBY_PLAYER_RELOAD` heures », alors que la variable contient déjà une durée. | Corriger la phrase. |
| Y5 | Mineur | 6 endroits | « Relecture approfondie » n'est jamais défini. | Écrire « revue de sécurité » et renvoyer à la l.719. |
| Y6 | Mineur | l.682, 438 | Le n°34 décrit le même fichier que le n°2. `backup` manque dans la liste des sous-commandes. | Fusionner les deux. |
