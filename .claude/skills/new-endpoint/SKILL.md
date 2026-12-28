---
name: new-endpoint
description: Ajoute une route à l'API du backend Olympish en partant du contrat OpenAPI (spec-first), avec handler fin, autorisation, erreurs à code stable et tests. À utiliser quand on dit « ajoute une route », « nouvel endpoint », « expose X dans l'API ».
---

# Ajouter une route (spec-first)

## Étapes

1. **Vérifie la règle** : relis la règle fonctionnelle concernée dans le `README.md` (§2) et la liste des routes (§5.2). Si une décision est ❓, demande avant d'écrire.
2. **Contrat d'abord** : modifie `api/openapi.yaml` (chemin, méthode, `operationId`, schémas de requête et de réponse, codes d'erreur possibles, sécurité), puis `make openapi-lint` et `make generate`. Le routage est **généré** dans `internal/api/api.gen.go` (jamais modifié à la main) : n'écris aucun `router.GET(...)`. Le flux complet est décrit dans `CONTRIBUTING.md` (« Ajouter ou modifier une route »).
3. **Handler fin** : implémente la méthode ajoutée à `api.StrictServerInterface` (un objet de requête typé en entrée, une réponse typée du contrat en sortie, pas de `gin.Context`). Récupère l'utilisateur **depuis le contexte** (jamais depuis un paramètre), appelle le service, renvoie la réponse. Si le module est nouveau, câble son service dans `cmd/api/wiring.go` (`wire`) et déclare son handler dans `server` (`cmd/api/router.go`, sans retirer les gestionnaires d'erreur de `httpx` posés là), puis instancie-le dans `cmd/api/main.go`.
4. **Service** : vérifie l'**autorisation** d'après la matrice des droits (README §5.7), avec une fonction pure de `policy.go`, applique les règles métier (README §2), renvoie des erreurs `apperr` avec un code stable.
5. **Tests** :
   - service : table-driven avec un faux repository, y compris les cas interdits ;
   - handler : `httptest` (statuts, format d'erreur, authentification absente ou invalide), et **chaque** réponse validée contre le contrat avec `apitest.ValidateResponse`.
6. **Revue** : agents `openapi-contract-reviewer`, `go-reviewer` et `security-reviewer`, `sql-query-reviewer` si la route ajoute ou change une requête, et `spec-guardian` si la route porte une règle métier.

## Conventions

- Préfixe `/api/v1`, ressources au pluriel, identifiants UUID.
- Listes : pagination par curseur (`limit`, `cursor`).
- Créations d'activité : accepter une clé d'idempotence.
- Format d'erreur unique : `{ "error": { "code": "challenge_not_found", "message": "..." } }`. Le `code` est stable (`snake_case`, en anglais) ; le client le traduit.
- Statuts : 200/201/204 en succès ; 400 forme invalide ; 401 non authentifié ; 403 interdit ; 404 introuvable (aussi pour une ressource privée dont l'existence ne doit pas fuiter) ; 409 conflit ; 422 règle métier violée.
- Aucune donnée personnelle ni jeton dans les logs de la route.
