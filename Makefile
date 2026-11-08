BINARY        := bin/server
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

.PHONY: all build run test cover lint vuln fmt tidy hooks precommit swagger-ui docker clean

all: lint test build

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY) ./cmd/server

run:
	go run ./cmd/server

test:
	go test -race -count=1 $(PKG)

cover:
	go test -race -coverprofile=coverage.out $(PKG)
	go tool cover -func=coverage.out

lint:
	golangci-lint run

vuln:
	go run golang.org/x/vuln/cmd/govulncheck@latest $(PKG)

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
