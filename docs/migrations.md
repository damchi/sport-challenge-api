# Migrations en déploiement

Les migrations (golang-migrate, dossier `migrations/`) s'appliquent par un **job Cloud Run dédié**, `sc-migrate`, lancé **avant** le déploiement de la nouvelle version. L'API ne touche jamais au schéma en démarrant.

Qui peut lancer `down` et `force` : quiconque a, sur le projet ou sur le job `sc-migrate`, un rôle qui permet de lancer un job avec d'autres arguments (`roles/run.developer`, `roles/run.jobsExecutorWithOverrides`, `roles/run.admin`, `roles/editor` ou propriétaire) ; à limiter, en prod, à deux personnes. Ces exécutions sont tracées dans les journaux d'audit. Côté comptes de service (`docs/deploiement.md`, droits donnés ressource par ressource depuis le 2026-11-17) :

- le compte `sc-scheduler` n'a `roles/run.invoker` que sur les jobs du worker : il **ne peut pas** lancer `sc-migrate` ;
- le compte de déploiement `sc-deploy` lance `migrate up` ; son script ne lance jamais `down` ni `force`, mais ce n'est qu'une convention (ses droits : document privé). Ce qui l'en empêche est l'accès à ce compte : côté GCP, seul le jeton du job de l'Environment `production`, sur `main`, de ce dépôt l'obtient ; l'approbation elle-même (reviewers de l'Environment) se règle côté GitHub.

Le job utilise la même image que l'API et le worker, avec la commande `migrate` : les fichiers SQL sont embarqués dans le binaire, donc le schéma correspond toujours à la version du code. Il ne reçoit que la variable `DATABASE_URL` (son compte, `sc-run`, peut aussi lire `auth0-mgmt-client-secret-ca` (injecté dans l'API et le worker) et `subject-hmac-key-ca` (injecté dans l'API seulement), car ce compte exécute aussi l'API et le worker ; des comptes distincts par charge n'ont pas été jugés utiles pour l'instant), et une migration en échec n'est jamais relancée automatiquement.

| Commande | Effet |
|---|---|
| `migrate up` | applique les migrations en attente (rien à faire : code de sortie 0) |
| `migrate down <n>` | annule les `n` dernières migrations (`n` obligatoire, de 1 à 3 : au-delà, restaurer une sauvegarde) |
| `migrate force <version>` | fixe la version après un échec : **à la main seulement** |

> Les commandes ci-dessous visent la production (`sport-challenge-prod`, le seul environnement GCP) et se copient telles quelles, sauf `<image>` et `<version>`. Elles modifient la base : jamais sans accord.

## Ordre d'un déploiement

1. Mettre l'image du job à jour, puis l'exécuter en attendant sa fin :

   ```
   gcloud run jobs update sc-migrate --project=sport-challenge-prod --region=northamerica-northeast1 --image=<image>
   gcloud run jobs execute sc-migrate --project=sport-challenge-prod --region=northamerica-northeast1 --wait
   ```

   `--wait` rend un code de sortie non nul si la migration échoue : **le pipeline s'arrête là et le déploiement n'a pas lieu**. L'échec est visible dans l'exécution du pipeline (et, avec le ticket d'observabilité, dans une alerte).
2. Seulement si le job a réussi : déployer l'API et le worker.

### Changer un ratio ou une allure plafond du catalogue

L'API garde en mémoire les ratios de distance et les allures plafond de `sports` après leur première lecture. Une migration qui les change ne vaut donc que pour de **nouvelles instances** : le déploiement qui suit la migration les crée. Appliquée seule, il faut déployer une nouvelle révision. Le worker relit le catalogue à chaque exécution.

### Refigeage des résultats avec le ratio du vélo (`000063`)

`000063_refreeze_ride_factor_results` efface les résultats figés des défis terminés que le ratio du vélo change (README §2.4) ; `finalize-challenges` les refige à son passage suivant. Elle ne se déploie **qu'une fois le code de SC-API-785 en production** : le job de migration passe avant le déploiement, et un passage du worker de l'ancienne version entre les deux refigerait les résultats sans le ratio. Entre la migration et ce passage (une heure au plus), le classement de ces défis est calculé à la lecture, déjà avec le ratio. Sa descente ne fait rien : les résultats effacés ne reviennent pas, mais le worker les refige depuis les activités. Avant de la remonter : « Second passage », ci-dessous.

### Refigeage des résultats avec le plafond de la marche (`000065`)

`000065_refreeze_walk_pace_results` efface les résultats figés des défis terminés que le plafond de la marche change (README §2.4 bis) : une marche d'un participant dans la fenêtre plus lente que 4 km/h, dans un défi sans allure plafond sur son sport de référence qui a un temps cumulé ou un critère de temps des Points. `finalize-challenges` les refige à son passage suivant. Comme `000063`, elle ne se déploie **qu'une fois le code de SC-API-790 en production**, pour la même raison : un passage du worker de l'ancienne version refigerait les résultats sans le plafond. Sa descente ne fait rien. Avant de la remonter : « Second passage », ci-dessous.

### Second passage de `000063` et `000065`

Un `down` puis un `up` relance celles qu'il a annulées : elles effacent de nouveau les résultats figés des défis concernés, et `finalize-challenges` les refige avec les règles et les données du moment, **sans ligne au journal admin**, alors que le README (§2.4, §2.4 bis) prévoit un seul refigeage. Leur descente ne faisant rien, les annuler n'apporte rien : préférer une correction en avant. Si une descente les a quand même passées, avant tout `migrate up` (donc avant tout déploiement) :

- base à la version 64 (seule `000065` est annulée) : `migrate force 65`, qui la note comme appliquée sans l'exécuter ;
- base à la version 63 : `migrate up` relance `000064`, nécessaire (elle recrée la colonne de l'allure plafond), puis `000065` ;
- base à la version 62 : `migrate force 63` évite `000063` ; la suite est celle de la version 63 ;
- base plus basse : `migrate up` relance les deux.

Ne jamais forcer 65 depuis une version plus basse que 64 : la colonne de `000064` manquerait. Dans les trois derniers cas, demander d'abord l'accord du propriétaire du produit : des résultats de défis terminés peuvent changer.

### Livraison de `crossfit`

L'ancien code tourne encore pendant le job de migration et jusqu'à la bascule du trafic : une migration livrée avec du code ne retire rien que l'ancien code lit, et ne rend obligatoire rien qu'il laisse vide. La livraison de `crossfit` se fait donc en deux déploiements :

1. La fusion de `crossfit` livre les migrations jusqu'à `000060` :
   - jusqu'à `000043`, elles gardent `wod_scores` et les colonnes `score_type`, `time_cap_seconds` et `load_unit` de `wod_parts`, que lit le code d'avant, et laissent `wods.format` facultatif, car le code d'avant crée des WODs sans format. `000043` vérifie seulement qu'aucun WOD n'est sans format : jusqu'à `000061`, seul le code de `crossfit` impose le format, pas le schéma ;
   - `000045` retire l'unicité (défi, jour) des WODs ; `000046` ajoute `kind` (retirée par `000053`) et `coach_note` aux WODs et y copie la nature, la note et la description de leur partie unique, sans toucher `wod_parts` ; `000047` ajoute le format `max` et `max_unit` ; `000048` rend la description d'un WOD obligatoire ; `000049` ajoute `wod_results.max_value`. Chacune échoue sans rien changer si les données ne s'y prêtent pas (un WOD à plusieurs parties, un WOD sans description) ;
   - `000053` retire `wods.kind`, que le code d'avant ne lit pas (il lit les parties) ; `000054` permet un temps imparti sur un Max ; `000055` rend la description facultative si le WOD a un titre (contrainte `wods_title_or_description`), et le code d'avant écrit toujours une description ; `000056` crée `creator_exercises`, les exercices créés par un utilisateur, une table que le code d'avant ignore ; `000057` ajoute aux WODs leurs parties d'exercices (`parts`) et leur départ régulier (`start_interval_seconds`), facultatifs : le code d'avant écrit des WODs sans eux, et un départ est refusé à un WOD sans format ; `000058` permet un Max en pouces (`in`) ; `000059` ajoute `wod_results.set_times`, un temps par série d'un For Time à départ régulier, facultatif : le code d'avant écrit des résultats sans lui ; `000060` retire `wods_title_or_description` : un WOD peut n'avoir ni nom ni description, et `wods.description` reste jusqu'à `000061`, plus lue ni écrite par le code de `crossfit`, mais écrite par le code d'avant ;
   - aucune ne gêne le code d'avant pendant le job et jusqu'à la bascule : il écrit toujours une description et des parties, sans unité ni valeur de Max, et `wods_max_unit_by_format` accepte son format nul. Un WOD qu'il créerait dans cette fenêtre garderait sa nature, sa note et la description de sa partie dans `wod_parts`, que le nouveau code ne lit plus ; la production n'en a pas, puisque le code d'avant refuse d'y créer un défi CrossFit.
2. Après ce déploiement (v0.1.244, le 2026-12-21), `000061` (SC-API-672) rend `wods.format` obligatoire et supprime l'ancien modèle : `wod_scores`, `wod_parts`, `wods.description` et les catégories `attendance`. Elle échoue sans rien changer s'il reste un score par partie, un WOD sans format ou un résultat figé (`result_snapshot`) d'une catégorie `attendance`.

**Si `000061` échoue** : la base est `dirty` à la version 61, mais le schéma est resté celui de `000060`. Corriger les données avec l'accord du propriétaire du produit (donner un format aux WODs qui n'en ont pas, retirer les scores par partie et les résultats figés d'`attendance`), puis `migrate force 60` (« Migration sale ») et `migrate up`.

**Si `000066` échoue** : un WOD est sans parties, la base est `dirty` à la version 66 et le schéma est resté celui de `000065`. Donner des parties à ce WOD avec l'accord du propriétaire du produit, puis `migrate force 65` et `migrate up`.

**Retour arrière** : une révision à partir de v0.1.244 tourne sur le schéma de `000061`, sans annuler de migration. `000066` (SC-API-811) rend `wods.parts` obligatoire : ces révisions écrivent toujours des parties. Une révision d'avant `crossfit` lit `wod_scores` et `wod_parts` : annuler d'abord les migrations jusqu'à `000061` comprise (`migrate down`, trois au plus par exécution), qui les recrée vides, ainsi que `wods.description` ; les catégories `attendance` supprimées ne reviennent pas. Ce que le code de `crossfit` a écrit ne s'y voit pas : un WOD sans partie et les résultats de `wod_results`. Revenir plus loin (« Retour arrière », 3) passe par `migrate down` dans l'ordre inverse : `000060` échoue s'il existe un WOD sans nom ni description (la description, perdue avec `000061`, est à redonner), `000059` échoue s'il existe un résultat avec des temps de séries, `000058` s'il existe un Max en pouces, et `000057` s'il existe un WOD avec des parties (tous en ont) ou un départ, plutôt que de perdre des données ; `000056` supprime `creator_exercises`, avec les exercices que les utilisateurs ont créés (les WODs en gardent leur copie) ; `000055` échoue s'il existe un WOD sans description, `000054` s'il existe un Max avec un temps imparti, et `000053` recrée `kind`, vide ; `000049` puis `000047` échouent s'il existe un résultat ou un WOD Max, et `000045` s'il existe un jour à plusieurs WODs, plutôt que de perdre des données ; `000048` et `000046` ne refusent rien, mais `000046` retire `kind` et `coach_note`, y compris ceux des WODs créés après le déploiement.

## Migration interrompue

Cloud Run arrête un job par SIGTERM : `migrate` laisse finir la migration en cours, puis sort en **code non nul** avec `migrations interrupted by a signal at version N`, et le pipeline s'arrête. La base n'est pas `dirty` : relancer `migrate up` applique la suite (après un `down <n>`, recompter ce qui reste à annuler depuis la version `N`). Un arrêt pendant la dernière migration sort aussi en erreur ; une nouvelle exécution n'a alors rien à appliquer. Si Cloud Run tue le job avant la fin de la migration en cours, la base reste `dirty` : voir ci-dessous.

## Migration « sale » (`dirty`)

Une migration qui échoue en route laisse la base marquée `dirty` : `up` et `down` refusent alors de s'exécuter (`database is dirty at version N`). **Rien n'est forcé automatiquement.**

1. Lire les journaux de l'exécution (Cloud Logging, job `sc-migrate`) pour connaître la migration en cause.
2. Regarder l'état réel du schéma : ce que la migration a appliqué avant d'échouer. Chaque fichier est exécuté d'un bloc, mais vérifier plutôt que supposer.
3. Remettre le schéma dans l'état d'une version connue, à la main (`force` ne répare rien : il change seulement la version notée), puis indiquer **la dernière version dont la migration s'est entièrement appliquée** :

   ```
   gcloud run jobs execute sc-migrate --project=sport-challenge-prod --region=northamerica-northeast1 --wait --args=migrate,force,<version>
   ```

4. Corriger la migration, puis relancer `migrate up`. Une migration qu'aucun environnement n'a appliquée en entier peut se corriger sur place ; dès qu'elle a été appliquée quelque part, la correction va **dans une nouvelle migration** (une migration appliquée ne se modifie jamais).

`000050` (SC-API-742) vide `deleted_subjects` : les empreintes deviennent des HMAC à clé, et les anciennes (SHA-256) ne se convertissent pas. Revenir à une révision d'avant SC-API-742 ne refuse plus aucun compte supprimé : le code d'avant cherche un SHA-256 et ne lit pas `pending_auth0_deletions`. Seul un access token encore valide (15 min) d'un compte supprimé pourrait alors en recréer un ; revenir à la révision suivante rétablit les refus. Pendant le déploiement, `sc-migrate` passe avant que `sc-api` change de révision : une suppression de compte faite par l'ancienne révision dans cet intervalle écrit une empreinte SHA-256 que le nouveau code ne retrouve pas (même effet, purgée par SC-API-743). Un `down` puis un `up` de `000050` vide aussi les empreintes HMAC déjà écrites.

## Retour arrière

Du plus sûr au plus risqué :

1. **Revenir à la révision précédente de l'API et du worker** (Cloud Run garde les révisions). Cela suffit tant que la migration appliquée est compatible avec l'ancien code, c'est-à-dire ajoute sans retirer ni renommer ; c'est ce qu'il faut viser pour chaque migration.
2. **Corriger en avant** : une nouvelle migration qui répare ou annule l'effet de la précédente. C'est le chemin normal.
3. **Annuler la dernière migration** avec son fichier `.down.sql` :

   ```
   gcloud run jobs execute sc-migrate --project=sport-challenge-prod --region=northamerica-northeast1 --wait --args=migrate,down,1
   ```

   Un `.down.sql` supprime souvent des colonnes ou des tables, donc des données. Avant : lancer une sauvegarde à la demande (`gcloud sql backups create --instance=sc-db --location=northamerica-northeast1 --project=sport-challenge-prod`) et relire le fichier.
4. **Restaurer la base** à un instant précédant la migration (récupération à un instant donné, 7 jours de journaux), en dernier recours : `gcloud sql instances clone` vers une nouvelle instance, puis bascule à décider avec l'équipe.

## À vérifier au premier passage sur une base neuve

- Le premier `migrate up` crée toutes les tables : vérifier que l'utilisateur `sport` a le droit de créer dans le schéma `public` sur Cloud SQL (PostgreSQL 15 et plus ont retiré ce droit par défaut). S'il manque, il se donne une fois, à la main, puis le job réussit.

## En-têtes antérieurs à l'effacement des comptes supprimés

Les commentaires des migrations `000004` à `000009` décrivent l'état d'avant SC-API-117, où les lignes d'un compte supprimé restaient en base : « results stay when a user is anonymized » (`000004`, `000007`), « the deleted account's row stays, anonymized, so that results are not changed » (`000005`), « an anonymized account keeps its activities » (`000006`), « an account anonymized later shows under a neutral name » (`000008`), « an account is anonymized, never removed » (`000009`). Ces migrations sont appliquées : elles ne se modifient pas.

Le comportement actuel : à la suppression d'un compte, dans la même transaction, la ligne de `users` est anonymisée et reste (notamment pour `created_by` des challenges créés par le compte), et toutes les autres lignes du compte sont **effacées**, challenges terminés compris : activités, participations, éliminations, rôles de créateur, invitations créées (avec leurs liens), liens aux invitations des autres, et entrées des résultats figés (`result_snapshot`, l'ordre des autres est gardé et les rangs sont recalculés à la lecture). L'absence de cascade reste voulue : l'effacement est fait par le code, module par module, jamais par la base.

## Autres en-têtes périmés

D'autres commentaires de migrations appliquées décrivent des règles changées depuis. Ils ne se modifient pas non plus ; voici ce qui les remplace :

- **Coefficients de distance** (« a suggested factor » et « frozen copy of the factors », `000003_create_sports` ; « the distance factors of cumulative_distance », `000004_create_challenges` ; « the distances of the cumulative distance category are brought back to it », `000013_add_challenge_reference_sport` ; « froze their factors », `000020_add_crossfit_hyrox_paragliding`) : retirés par `000034_drop_distance_factors` ; les défis n'en portent plus. Depuis `000062_add_sports_distance_factor`, le catalogue porte un ratio fixe par sport (`distance_factor` : 0,3 pour le vélo, 1 pour les autres, README §2.4), que ni le créateur ni l'admin ne choisissent.
- **« never week 1 »** pour l'élimination (`000007_create_week_closure_and_elimination`) : depuis `000033_add_elimination_first_week_minimum`, la semaine 1 est jugée avec un minimum de 1 km dans les défis créés ensuite (minimum figé sur le défi, 0 quand elle n'est pas jugée ; README §2.3).
- **« display only »** pour le dénivelé (`000015_add_activity_elevation_gain`) : la catégorie D+ cumulé (`000017_allow_elevation_category`) le compte (README §2.3).

## Limite connue

Les rôles PostgreSQL de l'API et du job de migration, et le durcissement prévu, sont décrits dans le document privé.
