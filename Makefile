# AgentCollab developer tasks.
GO ?= go
NPM ?= npm
BINARY ?= bin/agentcollab
DATABASE_URL ?= postgres://agentcollab:ac_local_dev_pw@127.0.0.1:5432/agentcollab?sslmode=disable
REDIS_URL ?= redis://127.0.0.1:6379/0
TEST_DATABASE_URL ?= postgres://agentcollab:ac_local_dev_pw@127.0.0.1:5432/agentcollab_test?sslmode=disable
TEST_REDIS_URL ?= redis://127.0.0.1:6379/1

.PHONY: help
help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-18s\033[0m %s\n", $$1, $$2}'

.PHONY: build
build: build-frontend build-server ## Build dashboard and server

.PHONY: build-server
build-server: ## Compile the Go server
	$(GO) build -trimpath -o $(BINARY) ./cmd/server

.PHONY: build-frontend
build-frontend: ## Build the dashboard
	cd frontend && $(NPM) install && $(NPM) run build

.PHONY: run
run: ## Run the server against the local database
	AC_DATABASE_URL="$(DATABASE_URL)" AC_REDIS_URL="$(REDIS_URL)" $(GO) run ./cmd/server serve

.PHONY: dev
dev: ## Run the API and the Vite dev server together
	@echo "start: make run   (API on :8080) and  cd frontend && npm run dev  (UI on :5173)"

.PHONY: migrate
migrate: build-server ## Apply pending database migrations
	AC_DATABASE_URL="$(DATABASE_URL)" $(BINARY) migrate

.PHONY: setup
setup: build-server ## Run the interactive headless installer
	AC_DATABASE_URL="$(DATABASE_URL)" AC_REDIS_URL="$(REDIS_URL)" $(BINARY) setup

.PHONY: status
status: build-server ## Report installation and dependency status
	AC_DATABASE_URL="$(DATABASE_URL)" AC_REDIS_URL="$(REDIS_URL)" $(BINARY) status

.PHONY: test
test: ## Run unit tests
	$(GO) test -race -count=1 ./internal/...

.PHONY: test-integration
test-integration: ## Run integration tests (needs PostgreSQL and Redis)
	AC_TEST_DATABASE_URL="$(TEST_DATABASE_URL)" AC_TEST_REDIS_URL="$(TEST_REDIS_URL)" \
		$(GO) test -race -count=1 ./tests/integration/...

.PHONY: test-all
test-all: test test-integration ## Run every test suite

.PHONY: lint
lint: ## Vet Go code and typecheck the frontend
	$(GO) vet ./...
	cd frontend && $(NPM) run typecheck

.PHONY: fmt
fmt: ## Format Go code
	$(GO) fmt ./...

.PHONY: up
up: ## Start the production stack
	docker compose up -d --build

.PHONY: down
down: ## Stop the stack
	docker compose down

.PHONY: logs
logs: ## Follow stack logs
	docker compose logs -f agentcollab

.PHONY: clean
clean: ## Remove build output
	rm -rf bin frontend/dist
