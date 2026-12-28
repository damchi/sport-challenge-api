# Contribuer

## Branches et pull requests

- Une branche par ticket, créée depuis `main` à jour : `sc-api-0xx-<résumé>` (voir le skill `next-task`).
- Toute modification de `main` passe par une pull request, fusionnée seulement quand la CI est verte.

## Intégration continue

Le workflow `.github/workflows/ci.yml` s'exécute sur chaque pull request et sur chaque push vers `main`. Un premier job (`what changed`, script `.github/scripts/code-changed.sh`) regarde les fichiers modifiés : si seule la documentation change (`docs/`, fichiers `*.md`, `.claude/`), les quatre jobs ci-dessous sont **sautés**, ce qui compte comme réussi pour les vérifications obligatoires et évite de faire tourner les tests pour une pull request qui ne touche pas au code (le dépôt est public : ses journaux de CI le sont aussi) ; dans le doute, ou si ce premier job échoue, tout tourne. Sinon : `make fmt` (aucune différence attendue), `make openapi-lint`, `make generate` (le code généré doit être identique à celui du dépôt), `make lint`, `make vuln` (`govulncheck` : échoue sur une vulnérabilité connue que le code atteint), `make test`. Le workflow `.github/workflows/vuln.yml` relance `make vuln` chaque jour sur `main` (et à la demande), pour qu'une vulnérabilité publiée pendant que le dépôt est au repos soit vue sans attendre la pull request suivante ; Dependabot (`.github/dependabot.yml`) propose chaque semaine les mises à jour des modules Go, des actions et des images Docker, mais pas des outils épinglés dans le `Makefile`. D'autres tâches tournent en parallèle : migrations appliquées, annulées puis réappliquées sur une base PostgreSQL vide (`migrations up, down, up`), tests d'intégration contre PostgreSQL (`integration tests`) et build de l'image (`docker image`).

Les images de Docker Hub (`postgres`, `redocly/cli`, `golang`) sont téléchargées avec un compte Docker Hub : sans compte, Docker Hub limite les téléchargements par adresse, et les runners de GitHub partagent les leurs, ce qui fait échouer la CI avant tout test (`429 Too Many Requests`). Les jobs Docker de `ci.yml`, `release.yml` et `deploy.yml` se connectent avec deux secrets du dépôt, créés une fois :

1. Sur Docker Hub, **Account settings → Personal access tokens** : un jeton en lecture seule (« Public Repo Read-only »).
2. `gh secret set DOCKERHUB_USERNAME` puis `gh secret set DOCKERHUB_TOKEN` (la valeur est demandée sans être affichée), et la même chose avec `--app dependabot` : les pull requests de Dependabot ne reçoivent pas les secrets d'Actions.

Sans ces secrets (pull request d'un fork), le téléchargement reste anonyme : rien n'échoue à cause de la connexion, seule la limite partagée s'applique. Un jeton expiré ou révoqué fait échouer ces jobs (le déploiement compris) : le remplacer avec les mêmes commandes. Le jeton n'est jamais écrit dans le dépôt.

## Base locale et fuseau horaire

La base locale `sport_challenge` affiche les heures en heure de Montréal (`deploy/initdb/01-timezone.sql`, exécuté à la création du volume ; pour un volume existant, lancer une fois la commande donnée dans ce fichier). La CI, la production et la base `postgres` des tests d'intégration restent en UTC. C'est un réglage d'affichage seulement : **aucune requête SQL ne doit dépendre du fuseau de session**. Un découpage par jour ou par semaine passe toujours le fuseau du challenge (`AT TIME ZONE ?`), jamais un `::date`, `date_trunc` ou `now()::date` nu sur un `timestamptz`.

## Ajouter ou modifier une route

L'API est **spec-first** : le contrat `api/openapi.yaml` est la source, le code de routage est généré à partir de lui. Il n'y a donc aucun `router.GET(...)` écrit à la main.

1. **Contrat** : décris la route dans `api/openapi.yaml` (chemin, méthode, `operationId`, paramètres, schémas de requête et de réponse, erreurs possibles). Une route est protégée par défaut (`bearerAuth` global) : n'ajoute `security: []` que pour une route publique, et ajoute-la aussi à la liste publique de `newRouter` dans `cmd/api/router.go`. Vérifie avec `make openapi-lint` ; `make doc` affiche le contrat dans Swagger UI sur http://localhost:8082.
2. **Génération** : `make generate` réécrit `internal/api/api.gen.go` (configuration dans `api/oapi-codegen.yaml`). Ce fichier contient l'enregistrement des routes Gin, les types de requête et de réponse, et l'interface `StrictServerInterface` avec une méthode par `operationId`. Il est versionné et **jamais modifié à la main** : la CI échoue s'il ne correspond plus au contrat.
3. **Handler** : implémente la nouvelle méthode de l'interface dans le module concerné (exemple : `internal/health/handler.go` pour `GET /health`). Le handler reçoit un objet de requête typé et renvoie une réponse typée (par exemple `api.GetHealth200JSONResponse`) : il ne manipule ni `gin.Context` ni code HTTP écrit à la main, et seules les réponses prévues par le contrat compilent. Tant qu'une méthode de l'interface n'est pas implémentée, le code ne compile pas.
4. **Câblage** : `newRouter` (`cmd/api/router.go`) passe l'implémentation, assemblée dans `cmd/api/main.go` à partir des services de `cmd/api/wiring.go`, à `api.NewStrictHandlerWithOptions` puis à `api.RegisterHandlersWithOptions`, qui enregistre toutes les routes du contrat sur le routeur. Les gestionnaires d'erreur par défaut d'oapi-codegen (qui renvoient le texte de l'erreur au client) y sont remplacés par ceux de `internal/platform/httpx` : ne les retire pas.
5. **Validation** : chaque requête est vérifiée contre le contrat (paramètres, corps, types, motifs, énumérations, `null` et champs inconnus refusés) par `httpx.RequestValidator`, avant le handler : une requête non conforme répond 400 `validation_failed`, avec les champs fautifs dans `params.fields`. Décris donc les contraintes dans le contrat ; le service garde les règles métier (par exemple le format du pseudo) et celles qui demandent la base (unicité). Un corps pèse au plus 64 Kio ; une opération qui a besoin de plus le déclare dans le contrat avec l'extension `x-max-body-bytes` (un entier, en octets, comme les 256 Kio de `createChallenge`), et un corps trop lourd répond aussi 400 `validation_failed`.
6. **Tests** : le serveur de test embarque le handler du module à côté de `apitest.Others`, qui complète l'interface avec les autres opérations (une nouvelle opération s'y ajoute une seule fois) ; le test de la route appelle `apitest.ValidateResponse` (`internal/api/apitest`), qui vérifie que la réponse réelle (statut, en-têtes, corps) correspond au contrat.

Chemin d'une requête : middlewares (`SecurityHeaders`, `RequestID`, `Logger`, `Recovery`, `Timeout`, `CORS`, `RateLimitIP`, puis `Authenticate`, `CurrentUser` et `RateLimitUser` sauf pour les routes publiques listées dans `newRouter` ; ordre détaillé au README §5.7) → route générée → validation contre le contrat → lecture des paramètres → handler strict généré → ton handler → réponse typée écrite par le code généré. Avec `LOG_LEVEL=debug`, l'API journalise au démarrage la liste des routes enregistrées.

## Protection de `main` (réglage GitHub, à faire une fois)

Dans **Settings → Rules → Rulesets → New branch ruleset**, cible `main`, statut **Active** :

1. **Bypass list** : vide (même l'administrateur ne contourne pas les règles).
2. **Require a pull request before merging** : activé, avec **Required approvals** à `0` (un développeur seul doit pouvoir fusionner sa propre pull request) et **Require conversation resolution before merging** coché.
3. **Require status checks to pass** : activé, avec les contrôles `fmt, lint, test`, `integration tests`, `migrations up, down, up` et `docker image`, source **GitHub Actions** (ils apparaissent après la première exécution de la CI) ; **Require branches to be up to date before merging** reste décoché.
4. **Block force pushes** et **Restrict deletions** : activés.

Dans **Settings → Actions → General** :

- **Workflow permissions** : *Read repository contents and packages permissions* (jeton en lecture seule par défaut).
- **Fork pull request workflows** : exiger une approbation avant d'exécuter les workflows des contributeurs externes.
