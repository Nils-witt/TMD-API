BINARY        := bin/server
WORKER        := bin/worker
PKG           := ./...
SWAGGER_UI_VERSION := 5.33.3
SWAGGER_UI_DIR     := internal/delivery/http/docs/swaggerui
SWAGGER_UI_FILES   := swagger-ui.css swagger-ui-bundle.js swagger-ui-standalone-preset.js oauth2-redirect.html oauth2-redirect.js favicon-32x32.png favicon-16x16.png LICENSE
IMAGE         ?= universal-go-api:dev
BUILDINFO     := github.com/nils-witt/universal-go-api/internal/buildinfo
VERSION       ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT        ?= $(shell git rev-parse HEAD 2>/dev/null)
BUILD_TIME    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS       := -s -w -X $(BUILDINFO).version=$(VERSION) -X $(BUILDINFO).commit=$(COMMIT) -X $(BUILDINFO).buildTime=$(BUILD_TIME)

.PHONY: all build run test cover cover-check lint vuln fmt tidy hooks precommit swagger-ui docker clean

all: lint test build

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY) ./cmd/server
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o $(WORKER) ./cmd/worker

run:
	go run ./cmd/server

test:
	go test -race -count=1 $(PKG)

# Coverage counts code exercised by any package's tests (-coverpkg), so the
# handlers covered by the router tests count too.
COVERPKG     := ./internal/...
# Minimum total coverage in percent, enforced by cover-check and CI. Raise it
# when coverage grows; never lower it.
COVERAGE_MIN := 85.0

cover:
	go test -race -count=1 -coverpkg=$(COVERPKG) -coverprofile=coverage.out $(PKG)
	go tool cover -func=coverage.out | tail -1

# Fails when the total coverage in coverage.out (from make cover) is below
# COVERAGE_MIN.
cover-check:
	./scripts/coverage-check.sh coverage.out $(COVERAGE_MIN)

# Tool versions, pinned so local runs and CI agree. GOLANGCI_LINT_VERSION
# must match .github/workflows/ci.yml.
GOLANGCI_LINT_VERSION := 2.15.0
GOVULNCHECK_VERSION   := v1.9.0

lint:
	@golangci-lint --version | grep -q "version $(GOLANGCI_LINT_VERSION) " || \
		echo "warning: golangci-lint is not v$(GOLANGCI_LINT_VERSION) (the version CI uses)" >&2
	golangci-lint run

vuln:
	go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) $(PKG)

fmt:
	golangci-lint fmt

tidy:
	go mod tidy

# Enables the versioned git hooks in .githooks/ for this clone.
hooks:
	git config core.hooksPath .githooks
	@echo "git hooks enabled (.githooks)"

# Runs the pre-commit checks against the currently staged files.
precommit:
	./.githooks/pre-commit

# Downloads the pinned swagger-ui-dist release into $(SWAGGER_UI_DIR).
# The files are committed so the build needs no network access.
swagger-ui:
	@tmp=$$(mktemp -d) && \
	curl -fsSL https://registry.npmjs.org/swagger-ui-dist/-/swagger-ui-dist-$(SWAGGER_UI_VERSION).tgz | tar -xz -C $$tmp && \
	mkdir -p $(SWAGGER_UI_DIR) && \
	for f in $(SWAGGER_UI_FILES); do cp $$tmp/package/$$f $(SWAGGER_UI_DIR)/; done && \
	echo $(SWAGGER_UI_VERSION) > $(SWAGGER_UI_DIR)/VERSION && \
	rm -rf $$tmp && echo "swagger-ui $(SWAGGER_UI_VERSION) -> $(SWAGGER_UI_DIR)"

docker:
	docker build --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg BUILD_TIME=$(BUILD_TIME) -t $(IMAGE) .

clean:
	rm -rf bin coverage.out
