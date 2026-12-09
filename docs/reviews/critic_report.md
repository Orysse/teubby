# Étape 7 : revue critique (design, structure, style)

Cible : `docs/designs/teubby.md`, spec (l. 1-419). Trois relecteurs sans contexte. Le relecteur design a utilisé la persona `design_critic.md`, parce que le chemin `design.md` que je lui avais transmis n'existait pas. Il a pour cette raison refusé de rendre un verdict formel, mais ses constats sont complets.

## Design (egm-design)

| # | Gravité | Où | Problème | Correctif proposé |
|---|---|---|---|---|
| D1 | **Bloquant** | l.147, 155-158 | `last_served_sub` peut désigner quelqu'un qui n'est plus dans la rotation. C'est le cas normal : le propriétaire du morceau en cours sort de la rotation dès que sa file est vide. « Le membre après lui » et « juste avant lui » ne sont alors plus définis. L'insertion d'un nouvel arrivant contredit aussi le tri par `joined_seq`. | Garder les membres présents même avec une file vide, ou stocker le pointeur comme une position. Définir `joined_seq` pour l'insertion. Ajouter des tests « le propriétaire courant sort de la rotation » et « la dernière personne servie part ». |
| D2 | **Bloquant** | l.134, 151 | `seq` n'est pas persisté. Après un redémarrage, il repart de 0 et les clients ignorent tous les nouveaux états : leur affichage reste figé. | Ajouter un `epoch` (un par démarrage) et comparer `(epoch, seq)`, ou remettre `seq` à zéro à chaque nouvelle connexion. |
| D3 | Majeur | l.109, 132, 190 | Le document ne dit pas comment la goroutine Room évite d'être bloquée. Un appel `yt-dlp` (jusqu'à 20 s) ou une écriture vers un téléphone en veille la figerait. | Le resolver tourne hors de la Room et lui renvoie un message. La Room revérifie ensuite les conditions (rotation, limite de 30). Les envois aux clients passent par des tampons bornés, avec timeout. |
| D4 | Majeur | l.257-264 | La réconciliation au `hello` ne couvre pas le plantage de l'onglet en plein morceau. Le morceau est soit compté comme terminé (`eof`) en silence, soit traité par aucun cas prévu. | Compter `eof` seulement si la position était proche de la fin. Sinon renvoyer `play`. Ajouter le cas « idle sans `play_id` alors qu'un morceau est en cours ». |
| D5 | Majeur | l.216, but l.35 | Un lecteur figé n'est jamais relancé. Le ping WebSocket reçoit toujours sa réponse même si le JS est bloqué, et un plantage de Chromium n'est pas couvert. Ça contredit le but « reprise en moins d'une minute ». | Sans `progress` depuis 30 s, envoyer `reload` puis couper. Ajouter un watchdog systemd sur le kiosque. |
| D6 | Majeur | l.216-217 | Une panne du lecteur consomme le tour des gens et fait sauter le disjoncteur : 3 timeouts font 3 morceaux perdus. | Ne pas envoyer `play` quand le lecteur est hors ligne. En cas de timeout, remettre le morceau en tête de file. Ne compter pour le disjoncteur que les échecs liés au contenu. Décider du cas d'une pub de plus de 45 s. |
| D7 | Majeur | l.166-168, 47 | Sur téléphone, le WebSocket se ferme quand l'écran se verrouille. La file est alors supprimée de façon irréversible, alors que le téléphone est l'appareil principal. | Retrait doux : la personne est sautée dans la rotation mais sa file est gardée N minutes. À défaut, permettre de restaurer la file, et inscrire ce risque. |
| D8 | Majeur | l.58, 270, 272 | Trois problèmes d'auth. Un admin désigné par e-mail peut être usurpé si l'e-mail n'est pas vérifié. Le statut `is_admin` n'est recalculé qu'au login. La session glissante n'a pas de durée maximale, donc un collègue parti garde l'accès. | Désigner les admins par `sub`, ou exiger `email_verified`. Recalculer les droits à chaque commande. Fixer une durée absolue aux sessions. |
| D9 | Majeur | l.190, 383 | Un seul utilisateur peut occuper les 2 emplacements `yt-dlp` en continu et bloquer les ajouts de tout le monde. | Au plus 1 appel `yt-dlp` en cours par utilisateur, avec la réponse `busy` au-delà. Quota de recherches par minute. |
| D10 | Majeur | l.61, 330-334 | L'alternative E est rejetée sans avoir été évaluée. | Faire l'évaluation d'une heure avant d'approuver le design. |
| D11 | Mineur | l.213, 218, 253 | On ne sait pas qui déclenche le rechargement de la page lecteur, et il n'y a pas de moment « entre deux morceaux » pour le faire. Un lecteur remplacé qui se reconnecte en boucle peut aussi faire sortir le son en double. | Le serveur décide du rechargement au moment du `ended`. Un lecteur fermé avec la raison `replaced` ne se reconnecte pas. |
| D12 | Mineur | l.174-178 | Que devient le vote d'une personne qui part ? Le seuil n'est pas réévalué quand il baisse. | Retirer ses votes au départ et réévaluer le seuil après chaque recalcul. |

Remarques mineures : `/healthz` expose la version de `yt-dlp`. Le document ne dit pas comment `sc:<id>` est reconverti en URL canonique. Le canal d'alerte des admins n'est pas défini.

## Structure (egm-structural)

| # | Gravité | Où | Problème | Correctif proposé |
|---|---|---|---|---|
| S1 | Majeur | l.374-400 | Il n'y a pas de section Risks & Mitigations : les risques sont dispersés dans six endroits. | Ajouter un tableau `## Risks & Mitigations` (yt-dlp, anti-bot, pubs, onglet dégradé, perte SQLite, instance unique, Alt. E). |
| S2 | Majeur | l.404, 410 | Additional Resources et Future Improvements sont en H3 sous les NFR. | Les passer en `##`. |
| S3 | Majeur | l.53-62 | Des Open Questions sont déjà tranchées ailleurs. La section arrive aussi avant le Technical Plan qu'elle cite. | Marquer les questions résolues, et déplacer la section. |
| S4 | Mineur | l.112-114 | Le diagramme ASCII est cassé. | Réaligner le cadre. |
| S5 | Mineur | l.310-370 | « Rejected by author: » est en anglais dans un document en français. L'Alt. E n'a pas de motif vérifié. | Écrire « Rejeté : » et traiter l'Alt. E. |
| S6 | Mineur | l.387 vs l.211 | Le document parle tantôt de CLI, tantôt d'interface admin pour la révocation. | Aligner les deux passages. |
| S7 | Mineur | l.378 | Des chemins de code sont cités sans décrire les paquets. | Ajouter une liste des paquets Go dans le Technical Plan. |
| S8 | Mineur | divers | `0,5` et `0.5` sont mélangés, une liste n'est pas précédée d'une ligne vide (l.277), et les `---` sont placés de façon irrégulière. | Harmoniser. |

## Style (egm-style)

| # | Gravité | Où | Problème | Correctif proposé |
|---|---|---|---|---|
| T1 | Majeur | l.35 vs l.216, 218 | Le but « un plantage de l'onglet se rattrape en moins d'une minute » n'est couvert par aucun mécanisme. | Réduire le but, ou ajouter un mécanisme (voir D5). |
| T2 | Majeur | l.34 | « Au plus quelques secondes » n'est pas mesurable. | Fixer une valeur, par exemple 2 s. |
| T3 | Majeur | l.151 | « Se reconstruisent en quelques secondes » est faux : les votes sont perdus et la présence se rétablit en 150 s. | Corriger la phrase. |
| T4 | Majeur | l.338, 340 | « Les iframes cassent moins que yt-dlp » et « rien ne se dégrade » sont affirmés sans preuve, alors qu'ils fondent le choix central. | Les présenter comme des hypothèses non mesurées. |
| T5 | Majeur | l.412 vs l.44, 225 | « Il suffira d'un mode miroir non muet » surestime ce qu'il reste à faire : une tolérance de 2 s ne suffit pas pour le son. | Reformuler avec prudence. |
| T6 | Mineur | l.47, 55, 364 | « 2-3 min » contredit les 150 s fixées ailleurs, et la règle est répétée 3 fois. | Écrire « 150 s » et renvoyer à la section Présence. |
| T7 | Mineur | l.29 | « Pour éviter la dégradation » promet trop. | Écrire « pour limiter ». |
| T8 | Mineur | l.394 | « Charge négligeable » et « 1 à 5 s » ne sont pas sourcés. | Donner un chiffre, et marquer « à mesurer ». |

Remarques mineures : le registre « Ça » est familier, « skill de l'auteur » est du jargon, et « ne sert plus qu'à » renvoie à un historique que le lecteur ne connaît pas.
