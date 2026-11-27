.DEFAULT_GOAL := help

WAILS ?= wails3
PACKAGE_MANAGER ?= pnpm
VITE_PORT ?= 9245
EXTRA_TAGS ?=
VERSION ?=

.PHONY: help dev dev-frontend dev-server deps bindings build build-gtk3 build-server run test test-go test-frontend test-security typecheck clean

help: ## Show available targets
	@grep -E '^[a-zA-Z0-9_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-16s\033[0m %s\n", $$1, $$2}'

dev: ## Run OpsBox desktop app in development mode (hot reload)
	PACKAGE_MANAGER=$(PACKAGE_MANAGER) $(WAILS) dev -config ./build/config.yml -port $(VITE_PORT)

dev-frontend: ## Run only the frontend Vite dev server
	cd frontend && $(PACKAGE_MANAGER) run dev

dev-server: ## Build and run headless server mode in development
	PACKAGE_MANAGER=$(PACKAGE_MANAGER) $(WAILS) task run:server

deps: ## Install frontend dependencies and fetch Go modules
	go mod download
	cd frontend && $(PACKAGE_MANAGER) install

bindings: ## Generate Wails v3 class-style TypeScript/JS bindings
	PACKAGE_MANAGER=$(PACKAGE_MANAGER) $(WAILS) task common:generate:bindings

build: ## Build desktop production binary
	PACKAGE_MANAGER=$(PACKAGE_MANAGER) $(WAILS) build$(if $(VERSION), VERSION=$(VERSION))$(if $(EXTRA_TAGS), EXTRA_TAGS=$(EXTRA_TAGS))

build-gtk3: ## Build Linux desktop binary using WebKit2GTK 4.1
	PACKAGE_MANAGER=$(PACKAGE_MANAGER) $(WAILS) build GOOS=linux EXTRA_TAGS=gtk3$(if $(VERSION), VERSION=$(VERSION))

build-server: ## Build headless server binary
	PACKAGE_MANAGER=$(PACKAGE_MANAGER) $(WAILS) task build:server

run: ## Run the built desktop application
	$(WAILS) task run

test: test-go test-frontend ## Run all Go and frontend tests

test-go: ## Run Go unit tests
	go test ./...

test-frontend: ## Run frontend Vitest suite
	cd frontend && $(PACKAGE_MANAGER) exec vitest run

test-security: ## Run security test suites (UT-01, UT-03, UT-06, UT-11)
	go test ./backend/localsrv ./backend/update ./backend/serverpolicy ./cmd/uniterm-gateway
	go test -tags server -run 'TestServer_' .
	cd frontend && $(PACKAGE_MANAGER) exec vitest run src/services/localRisk.provenance.test.ts src/services/agent.risk.test.ts src/services/agent.test.ts

typecheck: ## Run frontend TypeScript typecheck
	cd frontend && $(PACKAGE_MANAGER) run typecheck

clean: ## Remove build artifacts
	rm -rf bin frontend/dist
