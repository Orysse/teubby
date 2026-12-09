# Étape 5 : Zoom Out (revue initiale)

Cible : `docs/designs/teubby.md` (l. 1-723). Relecteur : egm-zoom-out, sans contexte supplémentaire.

**Verdict** : le contexte suffit pour juger le document, et aucun point ne bloque. Le périmètre de la v1 est trop large pour l'objectif « moins de 2 h de maintenance par mois ».

| # | Gravité | Où | Problème | Correctif proposé |
|---|---|---|---|---|
| 1 | Majeur | Open Questions l.61, Alt. E l.330-334 | CyTube, SyncTube et Raveberry sont rejetés sans avoir été évalués, alors que le plan prévoit de créer 36 fichiers. | Évaluer ces outils pendant 1 h, comme prérequis avant de créer le premier fichier, et noter le résultat dans l'Alt. E. |
| 2 | Majeur | l.211, l.510, l.424, l.438, E2E l.718 | Le Technical Plan parle d'une « interface admin », alors que le plan d'implémentation passe par la CLI. La CLI tourne dans un autre processus et ne peut pas joindre le hub, donc la coupure en moins de 5 s après révocation n'est pas réalisable. | Choisir un seul mécanisme. Exemple : la Room vérifie `revoked_at` toutes les 5 s, à chaque `Tick`. |
| 3 | Majeur | Alt. I l.354-358, Auth l.266-273, fichiers 8-12 | Le rejet d'oauth2-proxy est faible. Un reverse proxy TLS est déjà obligatoire, `services.oauth2-proxy` existe dans NixOS, et l'app écoute sur 127.0.0.1. Le code OIDC est la partie la plus coûteuse à relire. | Réévaluer : avec oauth2-proxy, on supprime oidc.go, csrf.go, la plus grande partie de session.go et la table `sessions`. |
| 4 | Majeur | l.211-213, table `players`, fichiers 10-11 | Gérer les jetons lecteur demande beaucoup de code (table, CLI, CSRF en double cookie, limite de débit) pour un seul PC. | Un secret unique en config (`TEUBBY_PLAYER_TOKEN_FILE`). Pour révoquer, on change le secret et on redémarre. |
| 5 | Majeur | Recherche l.202-207, fichier 16 | La recherche est encore une question ouverte, mais elle est déjà entièrement planifiée, et aucun CUJ ne l'utilise. | Sortir la recherche de la v1. Coller un lien suffit. |
| 6 | Majeur | Miroir l.222-225, CSP l.638 | Le miroir muet est optionnel, désactivé par défaut, et ne résout aucun des trois problèmes. | Le retirer de la v1 et afficher la miniature à la place. |
| 7 | Majeur | Modèle de données l.136-151, fichiers 5-7, 18 | 8 tables, environ 25 méthodes, et des transactions sur chaque mutation, alors que les files sont vidées après 150 s d'absence. | Stocker l'état de la Room dans un seul instantané JSON. Garder en tables seulement `users`, `tracks`, et éventuellement `plays`. |
| 8 | Majeur | Open Questions l.55-62 | Le transport, les admins et le ratio de vote sont listés comme ouverts alors qu'ils sont tranchés ailleurs dans le document. | Ne garder dans Open Questions que les points réellement ouverts. |
| 9 | Mineur | l.229, l.400, fichier 24 | Accepter `v` et `v-1` du protocole n'est utile à personne : les pages sont servies par le même binaire. | Accepter seulement `v` et recharger la page si la version diffère. |
| 10 | Mineur | l.143-144, fichier 9 l.495 | La colonne `sessions.kind` est absente du schéma. `players.last_seen_at` et `TouchPlayer` ne servent à rien. | Corriger le schéma ou appliquer le #4. |
| 11 | Mineur | hub l.623, menaces l.383 | La limite de débit à deux niveaux (10/s puis 50/s) est excessive. | Un seul seuil, qui ferme la connexion. |
| 12 | Mineur | l.217, l.94, l.216 | Le document ne dit pas par quel canal les admins sont « alertés ». | Une `notice` aux admins connectés et `/healthz`, sans e-mail ni webhook. |
| 13 | Mineur | l.138, 290, 399, 471, 679 | Les sauvegardes sont décrites à trois endroits différents. | Les décrire une fois dans Exploitation et y renvoyer ailleurs. |
| 14 | Mineur | l.180-200 vs fichiers 13 et 15 | Les détails de validation sont écrits deux fois avec des écarts (`/embed/`). | Garder le flux dans le Technical Plan et les détails dans le plan d'implémentation. |

**Non vérifié** : la sécurité fine (CSP, en-têtes, `/healthz` qui expose la version de `yt-dlp`). **Risque principal** : si les points 3 à 7 sont retenus, la v1 rétrécit fortement. Le point 1 doit être tranché avant tout le reste.
