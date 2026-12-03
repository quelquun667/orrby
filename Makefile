# Orrby developer commands. Run `make` or `make help` for the list.

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
GO_LDFLAGS := -s -w -X main.version=$(VERSION)
WEB_SRC := $(shell find web/src web/static web/messages -type f -not -path "web/src/lib/paraglide/*") \
	web/package.json web/package-lock.json web/vite.config.ts web/tsconfig.json \
	web/project.inlang/settings.json
WEB_BUILD := web/build/200.html

.DEFAULT_GOAL := help
.PHONY: help dev build test lint gen docker clean

help: ## Show this help
	@grep -E '^[a-z]+:.*## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*## "} {printf "  %-6s %s\n", $$1, $$2}'

web/node_modules: web/package.json web/package-lock.json
	cd web && npm ci
	@touch $@

# The Go binary embeds web/build, so the frontend is built before any Go step.
$(WEB_BUILD): web/node_modules $(WEB_SRC)
	cd web && npm run build

build: $(WEB_BUILD) ## Build the frontend and the binary (bin/orrby)
	CGO_ENABLED=0 go build -trimpath -ldflags "$(GO_LDFLAGS)" -o bin/orrby ./cmd/orrby

dev: $(WEB_BUILD) ## Run the API on :8080 and the UI with hot reload on :5173
	go build -o bin/orrby-dev ./cmd/orrby
	@ORRBY_DATA_DIR=./data ./bin/orrby-dev & api=$$!; trap 'kill $$api 2>/dev/null' EXIT INT TERM; \
	cd web && npm run dev

test: $(WEB_BUILD) ## Run Go tests (race detector) and frontend tests
	go test -race ./...
	go test -race -tags addontest ./internal/addon/... ./internal/addons/... ./internal/addonhost/... ./internal/app/...
	cd web && npm test

lint: $(WEB_BUILD) ## Run golangci-lint, Prettier, ESLint and svelte-check
	golangci-lint run --build-tags=addontest ./...
	cd web && npm run lint && npm run check

gen: ## Generate Go code from SQL queries (sqlc)
	sqlc generate

docker: ## Build the Docker image ghcr.io/quelquun667/orrby:dev
	docker build --build-arg VERSION=$(VERSION) -t ghcr.io/quelquun667/orrby:dev .

clean: ## Remove build outputs
	rm -rf bin web/build
