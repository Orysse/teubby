# Étape 8 : Zoom Out intermédiaire

Cible : `docs/designs/teubby.md`, document complet, que personne n'a modifié depuis les étapes 5 à 7. Relecteur : egm-zoom-out. Il s'est concentré sur les correctifs proposés aux étapes 6 et 7.

**Verdict** : la plupart des correctifs D sont justes sur le fond. Plusieurs ont pourtant une version plus simple, qui retire du code au lieu d'en ajouter. Un seul contredit une décision de l'auteur : D7.

| # | Gravité | Correctif concerné | Recommandation |
|---|---|---|---|
| 1 | **Bloquant** | D1 (pointeur de rotation) | Gérer la rotation comme une simple liste ordonnée. Le membre servi passe en fin de liste. Un nouvel arrivant est inséré juste avant le dernier, donc en fin du tour actuel. Partir retire le membre de la liste. `last_served_sub` et `joined_seq` disparaissent. Garder les tests demandés par D1. |
| 2 | Majeur | D2 (`seq` non persisté) | **Supprimer `seq`.** Un WebSocket livre les messages dans l'ordre, et le hub en envoie un seul flux par connexion. `seq` ne protège donc de rien, il crée seulement le bug. |
| 3 | Majeur | D4 (réconciliation) | Le lecteur annonce son `play_id` et son statut (`playing`, `ended` ou `idle`). Trois règles : même `play_id` et `playing`, on ne fait rien. Même `play_id` et `ended`, on passe au suivant. Dans tous les autres cas, on renvoie `play` avec `start_s` (dernière position `progress`). Pas d'heuristique du type « position proche de la fin ». |
| 4 | Majeur | D5 et T1 (lecteur figé) | Envoyer `reload` à un onglet dont le JS est figé ne sert à rien, il ne le traitera pas. Mettre `Restart=always` sur Chromium, et réduire le but à « coupure réseau et plantage du navigateur rattrapés en moins d'une minute ; onglet figé visible dans `/healthz` ». Ne poser un watchdog que si le problème est observé en vrai. |
| 5 | Majeur | D6 (timeouts) | Retenir une seule chose : un `timeout` remet l'item en tête de la file de son propriétaire et ne compte pas pour le disjoncteur. Le reste existe déjà (le document prévoit de ne pas envoyer `play` sans lecteur) ou se règle par la config (une pub de plus de 45 s). |
| 6 | Majeur | D7 (présence sur téléphone) | **Décision de l'auteur.** Ne pas adopter le retrait doux : il ajoute un état et un minuteur. Deux options : **(a)** garder la règle actuelle et la lister comme risque accepté, ou **(b)** supprimer le minuteur de présence. Dans ce cas, la file est vidée sur « je pars » et par une purge quotidienne, et le vote compte les membres de la rotation. |
| 7 | Majeur | D8 (auth) | Avec oauth2-proxy, la durée absolue de session et `email_verified` se règlent dans le proxy. Garder seulement : admins désignés par `sub`, et `is_admin` calculé à chaque commande. Supprimer la colonne `is_admin`. |
| 8 | Mineur | D3 et D9 | Déjà couverts : le resolver tourne hors de la Room et les files d'envoi sont bornées. Ajouter une phrase sur le traitement séquentiel par connexion et sur la revérification de la limite de 30 par la Room. Pas de compteur par utilisateur. |
| 9 | Mineur | D11, D12 | À adopter tels quels. Le serveur envoie `reload` au moment du `ended`. Le code `replaced` (4001) n'est pas suivi d'une reconnexion. Le vote se compte comme l'ensemble des votants qui sont aussi présents (ou membres, si (b) est retenu). |
| 10 | Mineur | S1, T3 | Une table Risks & Mitigations de 7 lignes au plus, qui remplace les mentions dispersées. Corriger la l.151. |

**Compatibilité avec l'étape 5** : aucun correctif retenu ne contredit les simplifications proposées (oauth2-proxy, secret lecteur unique, ni recherche ni miroir, instantané JSON). Avec le secret unique, D11 devient nécessaire.

**Non vérifié** : que le navigateur gère les pings WebSocket hors du thread JS, et l'identité (`sub` ou e-mail) que transmet oauth2-proxy avec le fournisseur de l'entreprise.
