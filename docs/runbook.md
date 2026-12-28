# Runbook de production

Ce document rassemble les gestes d'exploitation de la production et la liste de contrôle avant l'ouverture au public. Il renvoie aux documents de détail plutôt que de les répéter.

> **Notations.** Les commandes nomment la production telle qu'elle est (projet `sport-challenge-prod`, région `northamerica-northeast1`, ressources Cloud Run préfixées `sc`) : elles se copient sans rien remplacer (le préfixe `sc` vaut tant que la variable `CLOUD_RUN_NAME_PREFIX` de l'Environment `production` n'est pas redéfinie), sauf les paramètres propres à chaque incident, entre chevrons (`<révision>`, `<sha court précédent>`, `<version>`, `<secret>`, `<utilisateur>`, `<suffixe>`). L'infrastructure est décrite dans `docs/deploiement.md`.
>
> Toute commande qui modifie la production (base, secrets, révisions, ressources GCP) se fait à deux : une personne lance, une autre relit. Rien n'est lancé sur la production sans accord explicite.

## 1. Déploiement

Détail : `docs/deploiement.md`, `docs/release.md`.

- **Chemin normal** : une pull request fusionnée dans `main` (CI verte) reçoit une version patch (workflow `Release`), puis le workflow `Deploy` attend l'approbation de l'Environment `production`. Une fois approuvé : image construite et poussée, migrations (`sc-migrate`), API et jobs du worker mis à jour, test de fumée.
- **Approuver** : onglet Actions > `Deploy` > *Review deployments*. Avant d'approuver, lire les notes de la release (onglet Releases) et vérifier qu'aucune migration risquée n'en fait partie (`migrations/`).
- **Vérifier après coup** :
  - l'exécution `Deploy` est verte (le test de fumée vérifie que la révision qui sert tout le trafic utilise l'image du commit, puis que `/ready` répond) ;
  - aucune erreur 5xx dans les minutes qui suivent : l'alerte « API : erreurs 5xx » prévient au-delà de 5 réponses 5xx en 5 minutes (`docs/deploiement.md`, « Alertes ») ; une erreur isolée se lit dans les journaux du service `sc-api` ; si l'API ne répond plus du tout (aucune requête, donc aucun 5xx) ou que sa base est injoignable, c'est l'alerte « API injoignable » qui arrive (vérification de `/ready` toutes les 5 minutes, échec pendant 10 minutes) ;
  - Error Reporting ne montre pas de nouvelle erreur.
- **Un déploiement échoue** :
  - au build : rien n'est changé en production, corriger et refusionner ;
  - aux migrations : rien n'est déployé, voir §3 ;
  - au test de fumée : la nouvelle révision est déjà en place. Lire les journaux du service, puis revenir en arrière (§2) si l'API ne répond pas correctement.

## 2. Retour arrière

Détail : `docs/deploiement.md` (Retour arrière) et `docs/migrations.md` (Retour arrière).

Du plus rapide au plus lourd :

1. **Revenir à la révision précédente de l'API** (Cloud Run garde les révisions), le plus rapide quand seule l'API est en cause :

   ```
   gcloud run revisions list --service=sc-api --project=sport-challenge-prod --region=northamerica-northeast1
   gcloud run services update-traffic sc-api --to-revisions=<révision>=100 --project=sport-challenge-prod --region=northamerica-northeast1
   ```

   Le trafic reste alors épinglé sur cette révision : le prochain déploiement crée une révision **sans trafic**, et son test de fumée échoue. Une fois le correctif déployé, remettre le trafic sur la dernière révision (`gcloud run services update-traffic sc-api --to-latest --project=sport-challenge-prod --region=northamerica-northeast1`), vérifier `/ready`, puis relancer le workflow pour obtenir une exécution verte.

   Ce geste ne touche **pas le worker** : ses jobs n'ont pas de trafic et gardent la nouvelle image. Si le worker est en cause (une clôture de semaine fausse élimine à tort à chaque heure), utiliser le point 2, ou remettre l'image précédente sur les jobs du worker :

   ```
   gcloud run jobs update sc-worker-close-weeks --image=northamerica-northeast1-docker.pkg.dev/sport-challenge-prod/sport-challenge/api:<sha court précédent> --project=sport-challenge-prod --region=northamerica-northeast1
   gcloud run jobs update sc-worker-finalize-challenges --image=northamerica-northeast1-docker.pkg.dev/sport-challenge-prod/sport-challenge/api:<sha court précédent> --project=sport-challenge-prod --region=northamerica-northeast1
   gcloud run jobs update sc-worker-retry-auth0-deletions --image=northamerica-northeast1-docker.pkg.dev/sport-challenge-prod/sport-challenge/api:<sha court précédent> --project=sport-challenge-prod --region=northamerica-northeast1
   gcloud run jobs update sc-worker-purge-deleted-subjects --image=northamerica-northeast1-docker.pkg.dev/sport-challenge-prod/sport-challenge/api:<sha court précédent> --project=sport-challenge-prod --region=northamerica-northeast1
   ```
2. **Redéployer une version précise** par le workflow (API et worker ensemble, trafic sur la dernière révision) : Actions > `Deploy` > *Run workflow*, avec un tag (`v0.1.4`) ou un SHA de `main`. L'image existante est redéployée sans reconstruction **et sans migrations**, après approbation. Les jobs du worker reprennent aussi cette image.
3. **Corriger en avant** : une nouvelle pull request, le chemin normal dès que l'urgence est passée.

Un retour arrière n'annule jamais une migration. Le code plus ancien doit rester compatible avec le schéma actuel, ce que vise chaque migration (ajouter sans retirer ni renommer).

## 3. Migration en échec

Détail : `docs/migrations.md`.

- **Symptôme** : l'étape *Apply the migrations* du workflow `Deploy` échoue (l'alerte « Job Cloud Run en échec » arrive par courriel pour `sc-migrate` ; l'échec se voit aussi dans le workflow et les journaux du job). Rien n'est déployé : la production continue de tourner sur l'ancienne version.
- **Diagnostic** : journaux de l'exécution du job `sc-migrate` dans Cloud Logging. Si la base est marquée `dirty`, ni `up` ni `down` ne s'exécutent.
- **Réparer** : suivre la section « Migration sale » de `docs/migrations.md` (état réel du schéma, remise en état à la main, `migrate force <version>`, correction dans une **nouvelle** migration). Avant toute action sur le schéma, lancer une sauvegarde à la demande :

  ```
  gcloud sql backups create --instance=sc-db --location=northamerica-northeast1 --project=sport-challenge-prod
  ```

- `down` et `force` ne se lancent qu'à la main, par les personnes qui ont, sur le projet ou sur le job `sc-migrate`, un rôle qui permet de lancer un job avec d'autres arguments (`roles/run.developer`, `roles/run.admin`, propriétaire…) : deux au plus (`docs/migrations.md`).

## 4. Relance du worker

Les tâches sont idempotentes : une relance ne refait pas un travail déjà fait.

| Tâche | Planification (`America/Toronto`) | Job Cloud Run |
|---|---|---|
| `close-weeks` | chaque heure pile | `sc-worker-close-weeks` |
| `finalize-challenges` | chaque heure, à :10 | `sc-worker-finalize-challenges` |
| `retry-auth0-deletions` | chaque heure, à :20 | `sc-worker-retry-auth0-deletions` |
| `purge-deleted-subjects` | chaque heure, à :30 | `sc-worker-purge-deleted-subjects` |

- **Symptômes** : l'alerte « Job Cloud Run en échec » (une exécution en échec dans Cloud Run > Jobs, nom du job dans l'incident) ou « close-weeks : aucune exécution réussie depuis 3 heures » / « retry-auth0-deletions » ou « purge-deleted-subjects : aucune exécution réussie depuis 6 heures » (le job ne tourne plus ou échoue à chaque fois ; vérifier aussi la planification dans Cloud Scheduler), `docs/deploiement.md`, « Alertes ». Selon le job : les semaines ne se clôturent pas, les classements finaux ne se figent pas, ou les comptes supprimés restent chez Auth0 (voir « Suppressions Auth0 en attente » ci-dessous).
- **Diagnostic** : journaux de la dernière exécution (Cloud Run > Jobs > le job > Exécutions), puis cause (base indisponible, migration en attente, erreur de code).
- **Relancer** une fois la cause traitée :

  ```
  gcloud run jobs execute sc-worker-close-weeks --project=sport-challenge-prod --region=northamerica-northeast1 --wait
  gcloud run jobs execute sc-worker-finalize-challenges --project=sport-challenge-prod --region=northamerica-northeast1 --wait
  ```

  Les relancer dans l'ordre de la planification. Chacune juge ses propres semaines : `close-weeks` les semaines intermédiaires, `finalize-challenges` la dernière semaine d'un challenge, puis fige ses résultats.
- **Suppressions Auth0 en attente** (comptes supprimés dans l'API mais pas encore chez Auth0) : la tâche tourne chaque heure ; pour ne pas attendre, la lancer à la main :

  ```
  gcloud run jobs execute sc-worker-retry-auth0-deletions --project=sport-challenge-prod --region=northamerica-northeast1 --wait
  ```

  Chaque suppression de compte est enregistrée en attente dans sa transaction et retirée une fois faite chez Auth0 : une ligne qui reste dans `pending_auth0_deletions` vient d'un appel à Auth0 échoué ou interrompu (arrêt de l'instance, déploiement).

  À faire après une panne d'Auth0, après une rotation du secret Auth0 (§5), ou si des comptes supprimés peuvent encore se connecter.

  **Alerte « retry-auth0-deletions : aucune exécution réussie depuis 6 heures »** : les suppressions en attente ne se font plus chez Auth0, l'identité (donc l'e-mail) des comptes supprimés y reste et l'effacement promis (README §6) n'est pas fait. Si l'incident « Job Cloud Run en échec » de ce job se ferme et se rouvre chaque heure, c'est le même problème, pas du bruit.

  1. **Planification** : Cloud Scheduler > `retry-auth0-deletions` doit être `ENABLED`, `20 * * * *`, fuseau `America/Toronto`, avec une dernière tentative de moins d'une heure (`gcloud scheduler jobs describe retry-auth0-deletions --project=sport-challenge-prod --location=northamerica-northeast1 --format='yaml(state,schedule,timeZone,lastAttemptTime,status)'`). Aucune exécution récente dans Cloud Run > Jobs veut dire que la planification est absente, en pause, ou que `sc-scheduler` a perdu `roles/run.invoker` sur le job (`docs/deploiement.md`).
  2. **Journaux** de la dernière exécution : la ligne `task failed` (niveau ERROR ; `task done` quand tout est passé) donne `deleted`, `failed` (nombre de suppressions encore en échec pour une cause passagère, seules à faire échouer la tâche) et `blocked` (refusées pour de bon par Auth0, voir « Suppressions bloquées » ci-dessous) ; l'erreur, écrite en fin d'exécution sur la sortie d'erreur, donne le statut d'Auth0 (`replay auth0 deletion: auth0 delete user: token request: status 401`…). `token request: status 401` : demande de jeton refusée, le Client ID ou le secret `auth0-mgmt-client-secret-ca` n'est plus le bon (révoqué, ou rotation incomplète, §5) ; `token request: status 403` : l'application `Olympish API (management)` n'est plus autorisée sur l'API de gestion ; `auth0 delete user: status 403` : l'autorisation existe mais `delete:users` en a été retiré (`docs/auth0-setup.md`) ; un 429 ou un 5xx vient d'Auth0 lui-même (page d'état d'Auth0).
  3. **Avant toute relance**, noter le nombre de lignes en attente et la plus ancienne, sans afficher les `sub` : `SELECT count(*), min(created_at), count(*) FILTER (WHERE blocked) FROM pending_auth0_deletions;` (Cloud SQL Studio). Une relance réussie efface ces lignes, et avec elles la date de début et le nombre de comptes touchés, utiles au registre.
  4. **Relancer** la tâche à la main (commande ci-dessus) une fois la cause traitée, puis vérifier que `failed` vaut 0 et que la même requête ne compte plus aucune ligne.
  5. **Registre** : si des identités sont restées chez Auth0 pendant la panne, le noter au registre des incidents (§7) : dates (la plus ancienne `created_at` relevée à l'étape 3, la découverte), nombre de comptes concernés (sans les `sub`), cause, mesures. Prévenir la personne responsable de la protection des renseignements personnels, qui qualifie l'incident et juge du risque de préjudice (§7, « Procédure »). Les `sub` ne s'extraient qu'à sa demande (pour aviser les personnes concernées), hors du dépôt et hors des journaux, et avant la relance.

  **Suppressions bloquées** (tableau de bord admin : `blocked_auth0_deletions` non nul ; journaux : ligne `auth0 deletion refused, blocked`, niveau ERROR, avec `user_id` du compte local et `error_code`) : Auth0 a refusé la suppression pour de bon au dernier essai (réponse 4xx propre au compte, comme `auth0_status_400` pour un identifiant refusé ; un 401 ou un 403, qui refusent toutes les suppressions, ne bloquent pas : ils font échouer la tâche, étape 2). Ces lignes ne font pas échouer la tâche, donc pas d'alerte « aucune exécution réussie » : elles attendent une intervention. Les lister sans les `sub` : `SELECT user_id, attempts, last_error_code, created_at FROM pending_auth0_deletions WHERE blocked;` (`user_id` vide : suppression enregistrée avant SC-API-158, à repérer par `created_at`). À examiner avec la personne responsable de la protection des renseignements personnels : pour supprimer l'utilisateur à la main dans le tableau de bord Auth0, son `sub` se lit dans Cloud SQL Studio, une ligne à la fois et à sa demande (`SELECT auth_subject FROM pending_auth0_deletions WHERE user_id = '<uuid>';`), jamais copié dans une issue, une PR, un journal ou un ticket ; la ligne disparaît au passage suivant, Auth0 répondant 404. Tant qu'une ligne reste bloquée, l'identité reste chez Auth0 : même registre qu'à l'étape 5.
- Une semaine déjà verrouillée se juge selon l'horloge, jamais selon le passage du worker : une relance tardive donne le même résultat qu'une exécution à l'heure. Une exécution au moment exact du verrouillage attend d'abord la fin des écritures d'activité en cours (verrou consultatif, ADR 0001, « Écriture au moment du verrouillage ») : dans les journaux, un `close-weeks` ou un `finalize-challenges` qui dure plus que d'habitude peut attendre une écriture lente. Pendant cette attente, les nouvelles écritures d'activité attendent derrière le worker et gardent chacune une connexion : si elles occupent tout le pool d'une instance de l'API, ses lectures attendent aussi. L'attente du worker est bornée à 30 secondes ; au-delà, l'exécution échoue avec `await activity writes` sans rien juger, et l'exécution suivante donne le même résultat. Une correction par un admin (README §2.12) prend ce verrou seule pendant sa transaction : le worker, comme les écritures d'activité, attend qu'elle se termine. Chaque défi est jugé dans une transaction : un défi en erreur n'enregistre rien de ce passage, pas même ses semaines précédentes, que l'exécution suivante juge avec le même résultat. Une correction admin n'attend pas le verrou plus de 10 secondes (sous l'échéance de 25 s de sa requête) : au-delà, elle répond 503 `busy`, comme lorsque l'échéance de sa requête tombe avant la fin de sa transaction.
- **Tester une fin de semaine sans attendre** : seulement en local (`CLOCK_OFFSET` n'est accepté qu'avec `ENV=local`). Les tests d'intégration couvrent le scénario complet avec une horloge simulée (`internal/closure/service_integration_test.go` : élimination semaine par semaine, relance sans effet, abandon, résultats figés). Pour le voir à la main, en local : avancer l'horloge de l'API et du worker du même décalage, au-delà du verrouillage de la semaine, qui se fait à 7 h le premier jour de la semaine suivante (`CLOCK_OFFSET=176h make run`, puis `CLOCK_OFFSET=176h make worker TASK=close-weeks`) ; une activité datée d'une semaine verrouillée doit alors être refusée (`week_locked`) avant même le passage du worker. Entre la fin de la semaine et 7 h, elle est encore acceptée et la semaine n'est pas jugée.

## 5. Rotation des secrets

Aucun secret dans le dépôt ; les valeurs vivent dans Secret Manager (projet `sport-challenge-prod`). Les secrets sont lus en version `latest` : chaque exécution d'un job (worker, migrations) et chaque nouvelle instance de l'API prennent la nouvelle valeur. Les instances de l'API déjà démarrées gardent l'ancienne : forcer une nouvelle révision de l'API (par exemple `gcloud run services update sc-api --revision-suffix=<suffixe> --project=sport-challenge-prod --region=northamerica-northeast1`, à valider une première fois hors production). Passer par le workflow (§2, point 2) marche aussi, mais attend l'approbation.

Pour saisir un secret sans le laisser dans l'historique du shell :

```
read -rs S && printf '%s' "$S" | gcloud secrets versions add <secret> --data-file=- --project=sport-challenge-prod; unset S
```

| Secret | Quand | Comment |
|---|---|---|
| `auth0-mgmt-client-secret-ca` | exposition, départ d'une personne, au moins une fois par an | Auth0 : **Credentials → Rotate** sur l'application machine à machine (l'ancien secret cesse aussitôt de marcher). Nouvelle version du secret (commande ci-dessus), nouvelle révision de l'API, vérification (une suppression de compte de test passe chez Auth0), **désactivation** de l'ancienne version (`gcloud secrets versions disable <version> --secret=auth0-mgmt-client-secret-ca --project=sport-challenge-prod`), puis `retry-auth0-deletions` (§4) pour les suppressions échouées entre-temps. Voir `docs/auth0-setup.md`. |
| `database-url-ca` (mot de passe de l'utilisateur `sport`) | exposition, départ d'une personne | Nouveau mot de passe généré par le gestionnaire de mots de passe (32 caractères au moins, jamais affiché dans le terminal), saisi dans Cloud SQL (`gcloud sql users set-password <utilisateur> --instance=sc-db --prompt-for-password --project=sport-challenge-prod`) ; l'URL complète se compose dans le gestionnaire (mot de passe encodé pour URL, hôte = socket du connecteur : `docs/deploiement.md`, « Connexion à la base »), jamais avec `echo` ni une variable exportée, puis devient une nouvelle version du secret `database-url-ca` (commande ci-dessus) ; enfin, **destruction** de l'ancienne version (`gcloud secrets versions destroy <version> --secret=database-url-ca --project=sport-challenge-prod`), qui contient un mot de passe révoqué. L'ancien mot de passe cesse de marcher dès le premier geste : prévoir une courte coupure de l'API : forcer aussitôt une nouvelle révision, puis vérifier `/ready` et un job du worker. |
| Client OAuth Google (dans Auth0) | exposition | Nouveau secret dans Google Cloud (*Credentials*), saisi dans Auth0 ; il ne passe jamais par l'API ni par le dépôt. |

Le déploiement n'utilise **aucune clé** (Workload Identity Federation) : rien à faire tourner côté GitHub. En cas de doute sur un accès, retirer la personne des reviewers de l'Environment `production`, des droits d'écriture du dépôt et des rôles GCP.

Ne jamais coller un secret dans un ticket, un message ou un journal. Un secret exposé se traite comme un incident (§7).

## 6. Liste de contrôle avant l'ouverture au public

> Les points juridiques sont à faire valider par une personne compétente (README §6) : cette liste dit ce qui doit exister, pas ce qui suffit.

### Confidentialité et conformité

- [ ] **Politique de confidentialité** publiée en **français et en anglais**, qui mentionne :
  - que les activités détaillées d'un participant sont **visibles par les autres participants** du challenge (l'application le dit aussi avant de rejoindre un challenge depuis sa page, mais pas quand un lien d'invitation inscrit directement : la politique est alors la seule à le dire, README §6), **y compris après avoir quitté le challenge ou en avoir été exclu**, pour toutes les activités datées de sa fenêtre (README §5.7) ;
  - que le **prénom et le nom** d'un participant sont visibles par les autres utilisateurs (participants, classements ; pour un challenge public, par tout utilisateur connecté), et que son **adresse e-mail**, reçue d'Auth0, n'est visible que de lui et des admins de l'app (README §2.8, §6) ;
  - les données conservées (profil : pseudo, prénom, nom, division, e-mail ; résumés d'activité), leur lieu (Canada, Montréal) et leur durée de conservation : celle du compte pour les activités, même supprimées ; **illimitée** pour les challenges supprimés, jamais purgés et qu'un admin peut restaurer ; 26 h au plus en base, plus 7 jours au plus dans les sauvegardes, pour l'empreinte de l'identifiant d'un compte supprimé (README §6, §8) ;
  - l'effet d'une suppression de compte (anonymisation : pseudo, prénom, nom et e-mail effacés ; effacement des données du compte dans tous ses challenges, terminés compris : activités, participations, résultats figés, liens d'invitation ; les challenges qu'il a créés restent) ;
  - la personne responsable de la protection des renseignements personnels et comment la joindre.
- [ ] **Loi 25** : validation juridique faite (consentement, personne responsable désignée, registre des incidents ouvert, évaluation des facteurs relatifs à la vie privée du système, évaluation avant tout transfert hors Québec).
- [ ] **Accord de traitement des données** signé avec **Auth0** (Okta), et région du tenant vérifiée (Canada) ; ce tenant est unique, partagé avec le développement local (`docs/auth0-setup.md`).
- [ ] **Inventaire des sous-traitants** tenu à jour, avec la région de chacun : GCP (Montréal), Auth0 (Canada), le fournisseur de courriel configuré dans Auth0 (il traite les adresses courriel, `docs/auth0-setup.md`), et tout ajout.

### Vérifications techniques

- [ ] **Suppression de compte testée** en production avec un compte de test : anonymisation dans l'API, compte retiré des challenges à venir ou en cours (sans abandon enregistré), compte absent des classements, des participants et des activités (challenges terminés compris), **aucune ligne restante** pour son identifiant dans `activities`, `participants`, `elimination`, `challenge_creators`, `invitations`, `invitation_recipients` ni dans le JSON de `result_snapshot`, **utilisateur supprimé chez Auth0** (et reprise par `retry-auth0-deletions` si Auth0 a échoué).
- [ ] **Tenant Auth0 partagé** : `Olympish Web` n'a que les URL de production (aucun `localhost`) et n'est autorisée que sur `https://api.sport-challenge` ; la SPA locale n'est autorisée que sur `https://api.local.sport-challenge` ; utilisateurs de test nettoyés du tenant (`docs/auth0-setup.md`, « Conséquences du tenant unique »).
- [ ] **Sauvegardes testées** : restauration d'une sauvegarde (ou clone à un instant donné) vers une **instance séparée**, puis vérification des données ; durée de l'opération notée ici.
- [ ] **Quotas** vérifiés : instances maximales de Cloud Run, connexions Cloud SQL, quotas de l'API de gestion Auth0 (suppressions) et du plan Auth0 (utilisateurs actifs).
- [ ] **Budget** : alertes de budget actives (50 %, 90 %, 100 %) et reçues par une adresse lue ; coût fixe de Cloud SQL (gamme dans le document privé) connu.
- [ ] **Alertes** reçues au moins une fois (5xx, échec de job, absence de `close-weeks`, absence de `retry-auth0-deletions`, absence de `purge-deleted-subjects`, API injoignable) : chaque courriel est arrivé lors du test du 2026-11-17 (`docs/deploiement.md`, « Alertes ») ; à refaire si le canal ou l'adresse change.
- [ ] **Accès** : Environment `production` avec reviewers, tags `v*` protégés, deux personnes au plus avec les droits `down`/`force` sur le job de migration, vérifié dans la politique IAM du projet (`gcloud projects get-iam-policy sport-challenge-prod`).
- [ ] Ce runbook relu, et les contacts du §7 remplis.

## 7. Incidents

### Contacts

| Rôle | Personne | Moyen de contact |
|---|---|---|
| Responsable de la protection des renseignements personnels (Loi 25) | _à remplir_ | _à remplir_ |
| Astreinte technique (API, base, déploiement) | _à remplir_ | _à remplir_ |
| Remplaçant·e | _à remplir_ | _à remplir_ |
| Support Auth0 | compte du tenant | tableau de bord Auth0 > Support |
| Support GCP | compte de facturation | console GCP > Support |

### Procédure

1. **Constater** : alerte, signalement d'un utilisateur ou anomalie. Noter l'heure (UTC).
2. **Contenir** : retour arrière (§2), désactivation d'un accès, rotation d'un secret (§5). Préférer le geste réversible.
3. **Évaluer** : des renseignements personnels sont-ils touchés (accès, perte, communication non autorisée) ? Si oui, prévenir **sans attendre** la personne responsable de la protection des renseignements personnels.
4. **Notifier si nécessaire** : la Loi 25 impose d'aviser la Commission d'accès à l'information et les personnes concernées quand l'incident présente un **risque de préjudice sérieux**. La décision revient à la personne responsable.
5. **Corriger** puis **clore** : correctif déployé, cause comprise, action de prévention notée.

### Registre des incidents

La Loi 25 impose de tenir un registre de **tous** les incidents de confidentialité, même sans risque de préjudice sérieux. Chaque entrée se conserve au moins **5 ans** après la prise de connaissance de l'incident, et la Commission d'accès à l'information peut en demander une copie. Le registre ne se tient **pas dans ce dépôt** (il peut contenir des renseignements personnels) : il vit dans un espace privé, accessible à la personne responsable et à l'astreinte. Chaque entrée contient :

- date et heure de l'incident, et de sa découverte ;
- description des renseignements touchés et du nombre approximatif de personnes ;
- circonstances et cause ;
- mesures prises pour réduire le risque ;
- évaluation du risque de préjudice, et décision de notifier ou non (avec la date des avis envoyés).
