# Étape 6 : test de compréhension

Cible : `docs/designs/teubby.md` (spec l. 1-419, plan l. 420-723). Relecteur : egm-comprehension, sans contexte.

## Ce que le document propose

Teubby remplace pubby.club dans une salle de bureau.

Un serveur Go unique, protégé par l'OIDC de l'entreprise, tient une file par personne. Il choisit le morceau suivant à tour de rôle : il prend le membre suivant de la rotation qui a une file non vide. Chaque morceau joué, passé ou en échec consomme le tour de son propriétaire.

Un lecteur web en kiosque (Chromium) est le seul appareil qui joue le son, via les iframes officielles YouTube et SoundCloud. Il exécute uniquement les ordres `play` et `stop`, qui portent un `play_id`.

Les clients (téléphones, portables) envoient des commandes par WebSocket et reçoivent en retour un état complet, numéroté (`seq`).

Règles de fonctionnement :

- Une personne déconnectée depuis 150 s perd sa file.
- On passe un morceau par vote, avec un seuil `max(2, ceil(0,5 × présents hors propriétaire))`. Le propriétaire du morceau et les admins peuvent le passer directement.
- Après 3 échecs consécutifs, la salle se met en pause.
- Les liens collés sont filtrés en Go (liste blanche, URL canonique) avant d'appeler `yt-dlp`, qui sert aux métadonnées et à la recherche.

## Le système existant, selon ce document

Aujourd'hui, l'équipe utilise pubby.club, qui pose trois problèmes :

- La file est commune et sans équité.
- Chaque navigateur lit la vidéo et le service tente de les synchroniser, ce qui donne des fronts incohérents.
- Le PC de la salle, branché aux enceintes, fait tourner pubby pendant des heures et finit par planter.

Il n'existe pas de code : le projet part de zéro.

## Constats

| # | Gravité | Où | Problème | Correctif proposé |
|---|---|---|---|---|
| 1 | Majeur | l.211 vs l.424, 387 | Le Technical Plan parle d'une « interface admin », alors que le plan d'implémentation passe par la CLI. | Aligner la l.211 sur la CLI. |
| 2 | Majeur | l.211, 510, 718 | La révocation se fait par la CLI, donc dans un autre processus. Le document n'explique pas comment ce processus ferme la connexion du lecteur dans le hub. | Décrire le mécanisme : le serveur relit `revoked_at`, ou un signal, ou une route admin. |
| 3 | Majeur | l.143 vs l.495 | La table `sessions` n'a ni colonne `kind` ni `player_id`, alors que le plan y range les sessions lecteur. | Compléter le modèle de données. |
| 4 | Majeur | l.50 vs l.217, 250 | La « pause globale » est classée en Non-Goals, mais `admin.pause` et le disjoncteur existent. Le document ne dit pas si une pause arrête le morceau en cours ou seulement l'enchaînement. | Définir la pause et la distinguer de la pause exclue. |
| 5 | Majeur | l.94, 216, 217 | Le canal d'alerte vers les admins n'est pas précisé. | Nommer le message ou le champ du `state` utilisé. |
| 6 | Majeur | l.225 | La formule du miroir contient un `offset` jamais défini et ne correspond pas aux champs `position_s` et `position_at`. L'horloge utilisée n'est pas précisée. | Utiliser `position_s + (now − position_at)` et préciser l'horloge. |
| 7 | Majeur | l.55, 58, 60 | Plusieurs Open Questions sont déjà tranchées ailleurs dans le document : WebSocket, admins en config, recherche via `yt-dlp`. | Les marquer comme résolues, avec un renvoi. |
| 8 | Mineur | l.127, 654, 665 | « Skill front », « brief », « Goldfish » et « EGM » ne sont pas définis. | Ajouter une phrase de définition à la première occurrence. |
| 9 | Mineur | l.157, 70 | « Tour » n'est pas défini, et il faut faire un calcul mental pour vérifier le CUJ 1. | Définir le tour et dérouler l'exemple. |
| 10 | Mineur | l.159, 215, 253, 586 | Plusieurs précisions manquent : savoir si un item supprimé avant d'être joué consomme un tour, les codes d'échec SoundCloud, ce qui déclenche `reload{}`, et le sort de `queue_cleared` après un redémarrage. | Une phrase pour chaque point. |

Remarque hors constats : la sous-commande `backup` (n°34) manque dans la liste du n°2.
