IMAGE         ?= tmd-api:dev
BUILDINFO     := github.com/nils-witt/universal-go-api/internal/buildinfo
VERSION       ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT        ?= $(shell git rev-parse HEAD 2>/dev/null)
BUILD_TIME    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS       := -s -w -X $(BUILDINFO).version=$(VERSION) -X $(BUILDINFO).commit=$(COMMIT) -X $(BUILDINFO).buildTime=$(BUILD_TIME)

# Tool versions, pinned so local runs and CI agree. GOLANGCI_LINT_VERSION
# must match .github/workflows/ci.yaml.
GOLANGCI_LINT_VERSION := 2.15.0
GOVULNCHECK_VERSION   := v1.9.0

.DEFAULT_GOAL := help

.PHONY: help build run test cover lint fmt fmt-check vuln tidy check hooks docker clean

help: ## List the targets
	@awk 'BEGIN {FS = ":.*## "} /^[a-z-]+:.*## / {printf "  %-10s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Build the API and the worker into bin/
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o bin/ ./cmd/server ./cmd/worker

run: ## Run the API locally
	go run ./cmd/server

test: ## Run the tests (PostgreSQL/Redis/RabbitMQ tests need Docker)
	go test -race -shuffle=on ./...

# -coverpkg counts code exercised by any package's tests, so the handlers
# covered by the router tests count too.
cover: ## Write a coverage profile to coverage.out and print the total
	go test -race -shuffle=on -coverpkg=./internal/... -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -1

lint: ## Run golangci-lint
	@golangci-lint --version | grep -q "version $(GOLANGCI_LINT_VERSION) " || \
		echo "warning: golangci-lint is not v$(GOLANGCI_LINT_VERSION) (the version CI uses)" >&2
	golangci-lint run

fmt: ## Format the Go code
	golangci-lint fmt

fmt-check: ## Fail on unformatted Go code
	golangci-lint fmt --diff

vuln: ## Check for known vulnerabilities
	go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

tidy: ## Tidy go.mod and go.sum
	go mod tidy

check: lint vuln test ## What CI and the pre-commit hook check

hooks: ## Enable the versioned git hooks in .githooks/ for this clone
	git config core.hooksPath .githooks
	@echo "git hooks enabled (.githooks)"

docker: ## Build the container image
	docker build --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg BUILD_TIME=$(BUILD_TIME) -t $(IMAGE) .

clean: ## Remove build output and coverage
	rm -rf bin dist coverage.out
