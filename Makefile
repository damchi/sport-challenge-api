# Local environment: .env is optional. Only the recipes that start with
# $(LOAD_ENV) (run, worker, test-integration, migrations) read it, through the
# shell, and its values override the defaults below in their environment;
# make variables such as IMAGE or DOC_PORT are not read from it. Included as a
# Makefile, a `$` would be expanded, a `#` would cut the value and quotes
# would stay in it. Being run by the shell, .env must stay a local file; an
# error in it (set -e) stops the recipe instead of falling back to the defaults.
LOAD_ENV := [ ! -f .env ] || { set -ae; . ./.env; set +ae; };
export

DATABASE_URL ?= postgres://sport:sport@localhost:5432/sport_challenge?sslmode=disable
# Maintenance database where integration tests create and drop their own databases.
TEST_DATABASE_URL ?= postgres://sport:sport@localhost:5432/postgres?sslmode=disable

COMPOSE_FILE   := deploy/docker-compose.yml
DOCKERFILE     := deploy/Dockerfile
IMAGE          := sport-challenge-api:local
# Which build the image is: the nearest tag (or the short commit), the full
# commit and its date. The release workflow gives them its own values.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse HEAD 2>/dev/null || echo unknown)
DATE    ?= $(shell git show -s --format=%cI HEAD 2>/dev/null || echo unknown)
MIGRATIONS_DIR := migrations
TOOLS_BIN      := $(CURDIR)/bin
# The binaries of the project, apart from the tools: cmd/migrate would
# otherwise replace the golang-migrate tool of the migrate-* targets.
APP_BIN        := $(CURDIR)/bin/app

MIGRATE_VERSION       := v4.20.1
GOLANGCI_LINT_VERSION := v2.15.0
GOFUMPT_VERSION       := v0.12.0
OAPI_CODEGEN_VERSION  := v2.8.1
GOVULNCHECK_VERSION   := v1.9.0

REDOCLY_IMAGE    := redocly/cli:2.72.1@sha256:d39a229ebd8250fea62f44c377ddb04797e8a155140eda49db17f1caaa9334ff
SWAGGER_UI_IMAGE := swaggerapi/swagger-ui:v5.34.0@sha256:58c1fbf5f5cf6d2ae857e4d1296cb02192fa5de472c1cd76f58b2be99523e1d0
DOC_PORT         := 8082

MIGRATE       := $(TOOLS_BIN)/migrate
GOLANGCI_LINT := $(TOOLS_BIN)/golangci-lint
GOFUMPT       := $(TOOLS_BIN)/gofumpt
OAPI_CODEGEN  := $(TOOLS_BIN)/oapi-codegen
GOVULNCHECK   := $(TOOLS_BIN)/govulncheck

# Tools are built with the Go version of go.mod: bumping it rebuilds them
# (golangci-lint refuses to lint code newer than the Go that built it).
GO_VERSION := $(shell awk '/^go /{print $$2}' go.mod)

MIGRATE_STAMP       := $(TOOLS_BIN)/.migrate-$(MIGRATE_VERSION)-go$(GO_VERSION)
GOLANGCI_LINT_STAMP := $(TOOLS_BIN)/.golangci-lint-$(GOLANGCI_LINT_VERSION)-go$(GO_VERSION)
GOFUMPT_STAMP       := $(TOOLS_BIN)/.gofumpt-$(GOFUMPT_VERSION)-go$(GO_VERSION)
OAPI_CODEGEN_STAMP  := $(TOOLS_BIN)/.oapi-codegen-$(OAPI_CODEGEN_VERSION)-go$(GO_VERSION)
GOVULNCHECK_STAMP   := $(TOOLS_BIN)/.govulncheck-$(GOVULNCHECK_VERSION)-go$(GO_VERSION)

# Lint and test are skipped only while the repository has no Go file at all.
GO_FILES := $(shell find . -name '*.go' -not -path './bin/*' -print -quit)

# Hosts migrate-up and migrate-down accept: this machine or the compose service.
LOCAL_DB_HOSTS := localhost 127.0.0.1 postgres

.DEFAULT_GOAL := help

.PHONY: help run worker build tools fmt lint vuln test test-integration check generate openapi-lint doc \
	migrate-new migrate-up migrate-down migrate-version \
	docker-up docker-down docker-build guard-local-db

help: ## Show available targets
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z_-]+:.*## / {printf "  %-16s %s\n", $$1, $$2}' $(firstword $(MAKEFILE_LIST))

run: ## Run the API locally
	$(LOAD_ENV) go run ./cmd/api

worker: ## Run a worker task locally: make worker TASK=close-weeks
	@test -n "$(TASK)" || { echo "usage: make worker TASK=close-weeks"; exit 2; }
	$(LOAD_ENV) go run ./cmd/worker $(TASK)

build: ## Build the binaries into bin/app/
	@mkdir -p $(APP_BIN)
	go build -o $(APP_BIN)/ ./cmd/...

tools: $(MIGRATE_STAMP) $(GOLANGCI_LINT_STAMP) $(GOFUMPT_STAMP) $(OAPI_CODEGEN_STAMP) $(GOVULNCHECK_STAMP) ## Install pinned dev tools into bin/

# Stamp files carry the tool and Go versions: changing either reinstalls the tool.
$(MIGRATE_STAMP):
	GOBIN=$(TOOLS_BIN) go install -tags postgres github.com/golang-migrate/migrate/v4/cmd/migrate@$(MIGRATE_VERSION)
	@touch $@

$(GOLANGCI_LINT_STAMP):
	GOBIN=$(TOOLS_BIN) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
	@touch $@

$(GOFUMPT_STAMP):
	GOBIN=$(TOOLS_BIN) go install mvdan.cc/gofumpt@$(GOFUMPT_VERSION)
	@touch $@

$(OAPI_CODEGEN_STAMP):
	GOBIN=$(TOOLS_BIN) go install github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@$(OAPI_CODEGEN_VERSION)
	@touch $@

$(GOVULNCHECK_STAMP):
	GOBIN=$(TOOLS_BIN) go install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)
	@touch $@

fmt: $(GOFUMPT_STAMP) ## Format the code (gofumpt, a stricter gofmt)
	$(GOFUMPT) -w .

lint: $(GOLANGCI_LINT_STAMP) ## Run golangci-lint
ifeq ($(GO_FILES),)
	@echo "No Go package yet: nothing to lint."
else
	$(GOLANGCI_LINT) run ./...
endif

# Fails only on a known vulnerability that the code reaches (in a module or
# in the standard library of the Go of go.mod): an unused one is listed, not
# fatal.
vuln: $(GOVULNCHECK_STAMP) ## Scan the dependencies for known vulnerabilities (govulncheck)
	$(GOVULNCHECK) ./...

test: ## Run unit tests, with the race detector
ifeq ($(GO_FILES),)
	@echo "No Go package yet: nothing to test."
else
	go test -race ./...
endif

test-integration: ## Run integration tests against PostgreSQL (make docker-up first)
	$(LOAD_ENV) go test -tags integration -count=1 ./...

check: fmt lint test ## Run fmt, lint and test

generate: $(OAPI_CODEGEN_STAMP) ## Regenerate internal/api from api/openapi.yaml
	$(OAPI_CODEGEN) -config api/oapi-codegen.yaml api/openapi.yaml

openapi-lint: ## Validate api/openapi.yaml (Redocly, in Docker)
	docker run --rm -v $(CURDIR)/api:/spec:ro -w /spec $(REDOCLY_IMAGE) lint openapi.yaml

doc: ## Serve Swagger UI for api/openapi.yaml on http://localhost:8082
	@echo "Swagger UI: http://localhost:$(DOC_PORT) (Ctrl+C to stop)"
	docker run --rm -p 127.0.0.1:$(DOC_PORT):8080 -e SWAGGER_JSON=/spec/openapi.yaml -v $(CURDIR)/api:/spec:ro $(SWAGGER_UI_IMAGE)

migrate-new: $(MIGRATE_STAMP) ## Create a migration pair: make migrate-new NAME=x
	@test -n "$(NAME)" || { echo "Usage: make migrate-new NAME=<name>"; exit 1; }
	$(MIGRATE) create -ext sql -dir $(MIGRATIONS_DIR) -seq -digits 6 $(NAME)

migrate-up: guard-local-db $(MIGRATE_STAMP) ## Apply all migrations (local database only)
	@$(LOAD_ENV) $(MIGRATE) -path $(MIGRATIONS_DIR) -database "$$DATABASE_URL" up

migrate-down: guard-local-db $(MIGRATE_STAMP) ## Roll back the last migration (local database only)
	@$(LOAD_ENV) $(MIGRATE) -path $(MIGRATIONS_DIR) -database "$$DATABASE_URL" down 1

migrate-version: $(MIGRATE_STAMP) ## Show the current migration version
	@$(LOAD_ENV) $(MIGRATE) -path $(MIGRATIONS_DIR) -database "$$DATABASE_URL" version

# Extracts the host from DATABASE_URL and refuses anything that is not local.
# Only sslmode is allowed in the query: libpq parameters such as host= would
# override the host checked here. DATABASE_URL is read from the environment so
# that make never expands it, and it is never printed: it contains the password.
guard-local-db:
	@$(LOAD_ENV) host=$$(printf '%s' "$$DATABASE_URL" | sed -E 's#^[^:]+://##; s#[/?].*$$##; s#^.*@##; s#:[0-9]*$$##'); \
	case " $(LOCAL_DB_HOSTS) " in \
		*" $$host "*) ;; \
		*) echo "Refusing to migrate: DATABASE_URL host '$$host' is not local (allowed: $(LOCAL_DB_HOSTS))."; exit 1 ;; \
	esac; \
	case "$$DATABASE_URL" in *\?*) query=$${DATABASE_URL#*\?} ;; *) query= ;; esac; \
	for param in $$(printf '%s' "$$query" | tr '&' ' '); do \
		case "$$param" in \
			sslmode=*) ;; \
			*) echo "Refusing to migrate: DATABASE_URL query parameter '$${param%%=*}' is not allowed (only sslmode)."; exit 1 ;; \
		esac; \
	done

docker-up: ## Start the local PostgreSQL
	docker compose -f $(COMPOSE_FILE) up -d --wait

docker-down: ## Stop the local PostgreSQL (data is kept)
	docker compose -f $(COMPOSE_FILE) down

docker-build: ## Build the image (api and worker) as sport-challenge-api:local
	docker build -f $(DOCKERFILE) -t $(IMAGE) \
		--build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg DATE=$(DATE) .
