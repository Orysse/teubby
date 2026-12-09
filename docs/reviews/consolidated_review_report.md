# Revue consolidée : `docs/designs/teubby.md`

* **Date :** 2026-12-09
* **Mode :** rapport consolidé, étapes 5 à 9, 11 relecteurs sans contexte.
* **Rapports détaillés :** `zoom_out_report.md`, `comprehension_report.md`, `critic_report.md`, `intermediate_zoom_out_report.md`, `implementation_readiness_report.md`.

**Verdict : le design n'est pas prêt à implémenter.** Le problème et l'architecture sont compris : la paraphrase de l'étape 6 est fidèle. Mais il reste 7 points bloquants, et le périmètre est trop large pour l'objectif « moins de 2 h de maintenance par mois ».

Plusieurs points dépendent de **décisions de l'auteur**. Une partie des bloquants disparaît selon ces choix, donc il faut les prendre en premier.

## 1. Décisions de l'auteur (à prendre avant toute correction)

| # | Décision | Options | Bloquants et majeurs touchés |
|---|---|---|---|
| A1 | **Évaluer CyTube, SyncTube et Raveberry (1 h)** | Évaluer avant le premier fichier / assumer le rejet comme risque | Z5-1, D10, S5 |
| A2 | **Authentification** | Garder l'OIDC dans l'app / passer à oauth2-proxy (`services.oauth2-proxy` existe sous NixOS, un proxy TLS est déjà prévu) | Z5-3, D8, R4, R9 (en partie), C9. Avec oauth2-proxy, `oidc.go`, `csrf.go`, la plupart de `session.go` et la table `sessions` utilisateur disparaissent. |
| A3 | **Identité du lecteur** | Table `players` + CLI + limite de débit / un seul secret en config, échangé contre un cookie | Z5-4, R1, R2, R3 (en partie), C4, C10. Avec un secret unique, la révocation se fait en changeant le secret puis en redémarrant, sans limite de débit par IP ni CLI à lancer en root. |
| A4 | **Recherche et miroir muet en v1 ?** | Les garder / les reporter (aucun CUJ ne les utilise) | Z5-5, Z5-6, R6, C6, C7 (en partie). Sans recherche, `sc:<id>` n'arrive jamais par une clé, et la question du runtime JS se réduit aux métadonnées. |
| A5 | **Persistance** | 8 tables + environ 25 méthodes / un instantané JSON de la Room, plus `users`, `tracks` et `plays` | Z5-7, R3, C2, C3 |
| A6 | **Présence sur téléphone** (D7) | (a) garder la règle des 150 s et la noter comme risque accepté / (b) supprimer le minuteur : on vide la file sur « je pars » et par une purge quotidienne | D7, Z8-6. L'option (b) supprime `presence.go`. |

## 2. Bloquants (à corriger quelles que soient les décisions)

| # | Problème | Correctif retenu | Sources |
|---|---|---|---|
| B1 | **Pointeur de rotation invalide.** `last_served_sub` peut désigner une personne sortie de la rotation, ce qui arrive normalement quand sa file se vide. L'insertion contredit aussi le tri par `joined_seq`. | Une liste ordonnée : la personne servie passe en fin de liste, un nouvel arrivant est inséré avant le dernier, un départ la retire. Ajouter des tests « le propriétaire courant sort » et « la dernière personne servie part ». | D1, Z8-1 |
| B2 | **`seq` repart à 0 après un redémarrage, et les clients restent figés.** | Supprimer `seq`. Le WebSocket garantit déjà l'ordre des messages sur une connexion. | D2, R5, Z8-2 |
| B3 | **La révocation par CLI ne peut pas joindre le hub.** | Au `Tick`, relire `revoked_at` et la session du lecteur. Le problème disparaît avec A3 en « secret unique ». | Z5-2, R1, comp-2 |
| B4 | **Limite de débit par IP inopérante derrière le proxy.** | `TEUBBY_TRUSTED_PROXIES` et lecture de `X-Forwarded-For`, ou suppression de la limite avec A3. | R2, C10 |
| B5 | **Schéma SQL incomplet ou incohérent.** | Écrire le DDL complet, ou appliquer A5. | R3, comp-3, Z5-10 |
| B6 | **Motifs `ServeMux` invalides.** | `GET /player/login` et `POST /player/login` séparés, `GET /static/`, `GET /{$}`, test du 404. | C1 |
| B7 | **PRAGMA SQLite appliqués à une seule connexion.** | DSN `_pragma=...&_txlock=immediate`, ou `SetMaxOpenConns(1)`. | C2 |

## 3. Majeurs

**Robustesse du lecteur**
- **M1 : réconciliation au `hello`** (D4, Z8-3). Le lecteur envoie son statut (`playing`, `ended` ou `idle`). Le serveur applique 3 règles, et envoie `play` avec `start_s` dans les autres cas.
- **M2 : lecteur figé ou navigateur planté** (D5, T1, Z8-4). Ajouter `Restart=always` sur le kiosque. Réduire le but : la coupure réseau et le plantage du navigateur sont rattrapés en moins d'une minute, un onglet figé est seulement visible dans `/healthz`.
- **M3 : timeouts** (D6, Z8-5). Un `timeout` remet le morceau en tête de file et ne compte pas pour le disjoncteur. Seuls les `failed{code}` comptent.
- **M4 : rechargement et remplacement** (D11). Le serveur envoie `reload` au moment de `ended`. Après le code 4001, le lecteur ne se reconnecte pas.

**Sécurité** (à relire en profondeur)
- **M5 : droits admin** (D8, R4, C9). Désigner les admins par `sub`, ou par e-mail seulement si `email_verified` est vrai. Recalculer `is_admin` à chaque commande. Fixer une durée absolue de session, côté app ou côté proxy selon A2.
- **M6 : `Origin` derrière le proxy** (R8). Comparer à `PUBLIC_ORIGIN` normalisée, puis régler `OriginPatterns` sur l'hôte public.
- **M7 : règles de `urlparse`** (R7). Une table de règles par hôte. Ajouter au fuzz la propriété `Parse(Canonical) == Ref`. Remplacer le test `-exec`.
- **M8 : jeton CSRF dans des pages statiques** (R9). À trancher, sauf si A2 retient oauth2-proxy.
- **M9 : `exec` de `yt-dlp`** (C8). `CommandContext(ctx, …)`, `WaitDelay`, arrêt au-delà de 5 Mo, `#!/bin/sh` dans les tests.

**Exactitude technique**
- **M10 : champs `yt-dlp`** (C5, Y1). Utiliser `live_status`. Traiter un `playable_in_embed` absent comme true. Donner un critère exact pour les extraits SoundCloud, et ajouter `preview_only`.
- **M11 : runtime JS de `yt-dlp`** (C7) [non vérifié]. Décider si deno est nécessaire.
- **M12 : NixOS** (C4, C11). CLI ou `DynamicUser`, chemin `%d/oidc-secret`, rotation des sauvegardes, `services.cage` pour le kiosque.
- **M13 : sauvegarde avant migration** (C3). Utiliser `VACUUM INTO`, pas une copie du fichier.

**Clarté et structure**
- **M14 : contrat Room ↔ hub et table erreur → code** (R10, D3, D9, Z8-8).
- **M15 : découper le plan en phases** (R11). config/store → track → room → auth → ws/http/web → Nix.
- **M16 : Open Questions déjà tranchées** (Z5-8, comp-7, S3). Les marquer comme résolues et déplacer la section.
- **M17 : ajouter une section Risks & Mitigations** (S1, Z8-10), de 7 lignes au plus.
- **M18 : contradictions internes.** Interface admin ou CLI (comp-1, S6) ; pause classée en non-goal alors qu'`admin.pause` existe (comp-4) ; canal d'alerte des admins non précisé (comp-5, Z5-12, Y2) ; formule du miroir (comp-6).
- **M19 : affirmations non calibrées** (T2-T5, Y3). Des buts sans chiffres, des hypothèses présentées comme des faits, des tests E2E non mesurables.
- **M20 : titres H3 qui devraient être H2** (S2).

## 4. Mineurs

Z5-9 (`v-1`), Z5-11 (deux niveaux de limite de débit), Z5-13 (sauvegardes décrites 3 fois), Z5-14 (détails en double), comp-8 à comp-10 (jargon, notion de « tour », cas limites), D12 (votes au départ), S4 (diagramme), S5 (« Rejected by author »), S7, S8, T6-T8, C12 (CSP `wss:`, `*.ytimg.com`, code 153, détails `coder/websocket`, ordre d'arrêt), R12, Y4-Y6.

## 5. Matrice de traçabilité

| Point consolidé | Constats d'origine |
|---|---|
| A1 | Z5-1, D10, S5 |
| A2 | Z5-3, D8, Z8-7 |
| A3 | Z5-4, Z5-10, Z8-9 |
| A4 | Z5-5, Z5-6, T5, comp-6 |
| A5 | Z5-7, T3 |
| A6 | D7, Z8-6 |
| B1 | D1, Z8-1, comp-9 |
| B2 | D2, R5, Z8-2 |
| B3 | Z5-2, comp-2, R1 |
| B4 | R2, C10 |
| B5 | R3, comp-3, Z5-10 |
| B6 | C1 |
| B7 | C2 |
| M1-M4 | D4, D5, D6, D11, T1, Z8-3/4/5/9 |
| M5-M9 | D8, R4, R7, R8, R9, C8, C9 |
| M10-M13 | C3, C4, C5, C7, C11, Y1 |
| M14-M20 | R10, R11, D3, D9, Z5-8, Z5-12, comp-1/4/5/7, S1-S3, S6, T2-T4, Y2, Y3 |

Préfixes : Z5 = étape 5, comp = étape 6, D/S/T = étape 7 (design, structure, style), Z8 = étape 8, R/C/Y = étape 9 (implémentation, technique, style).

## Non vérifié par les relecteurs

- La CSP réelle nécessaire aux API YouTube et SoundCloud.
- Le format des URL `scsearch`.
- Le besoin de deno pour `yt-dlp`.
- Le code IFrame 153.
- Le partage d'UID entre unités `DynamicUser`.
- L'identité transmise par oauth2-proxy avec le fournisseur de l'entreprise.
- Le comportement de l'iframe YouTube pendant les pubs.
