# Development

```sh
make help              # list the targets
make run               # go run ./cmd/api
make build             # bin/api and bin/api-worker, with the build info
make test              # tests with -race -shuffle=on (PostgreSQL/Redis/RabbitMQ tests need Docker, skipped otherwise)
make cover             # coverage profile across packages (-coverpkg), report only
make lint              # golangci-lint v2 (.golangci.yaml, the shared TMD config)
make fmt               # format; make fmt-check fails on unformatted code
make vuln              # govulncheck
make check             # lint, vuln and test: what CI runs
./actions.sh           # the CI workflow's jobs, locally, without release or deploy (-l lists them)
make docker            # build the container image
make hooks             # enable the git pre-commit hook (once per clone)
```

The tests that need PostgreSQL, Redis or RabbitMQ start containers with testcontainers (`internal/infrastructure/postgres/pgtest`); without Docker they are skipped. `internal/config` checks that [Environment variables](../configuration/environment.md) and `.env.example` list every variable `Config` and `WorkerConfig` read, with their defaults. When adding or changing endpoints, update the OpenAPI template `internal/delivery/http/docs/openapi.yaml.tmpl`.

## Pre-commit hook

`make hooks` points git at the versioned hooks in [`.githooks/`](https://github.com/Nils-witt/TMD-API/blob/main/.githooks/pre-commit). On every commit the hook checks the staged files:

| Check | What it does |
|---|---|
| Hygiene | trailing whitespace and conflict markers, missing final newline, files over 1 MiB, YAML syntax (`tools/yamlcheck`) |
| Secrets | rejects `.env*` (except `.env.example`) and key files. Uses [gitleaks](https://github.com/gitleaks/gitleaks) if installed, otherwise built-in patterns (private keys, AWS/GitHub/Slack tokens, JWTs) |
| Go (only when Go files changed) | `go mod tidy -diff`, `golangci-lint fmt --diff`, `golangci-lint run`, `go test -short ./...` |

Run the checks without committing via `./.githooks/pre-commit`, and skip them once with `git commit --no-verify`. The Go checks run against the working tree, so unstaged edits in partially staged files are included.

## Database diagram

[`docs/development/database.dbml`](https://github.com/Nils-witt/TMD-API/blob/main/docs/development/database.dbml) describes the tables and their relationships in [DBML](https://dbml.dbdiagram.io/docs/). Paste it into [dbdiagram.io](https://dbdiagram.io/d) to see the diagram. It shows the schema after the last migration; a new migration changes it in the same commit.

## CI

CI runs `go mod tidy -diff`, the tests (including the Docker-backed ones), golangci-lint and govulncheck. CodeQL runs on pushes, pull requests and weekly, and the Docker workflow scans the image with Trivy before pushing it. CI also compares the shared section of `CLAUDE.md` with the TMD root's copy. The TMD repository is private, so the check reads it with the Actions secret `TMD_ROOT_TOKEN`, a fine-grained token that can only read Nils-witt/TMD's contents. Dependabot runs get no Actions secrets and skip the comparison.

## Layout

```
cmd/api/                        entrypoint: config, manual wiring, graceful shutdown, healthcheck
cmd/api-worker/                 the workflow worker
internal/config/                env + .env loading
internal/domain/                Principal, User, Mission, LogEntry, Task, catalogs, domain errors (no dependencies)
internal/dn/                    RFC 4514 DN parsing (first CN)
internal/usecase/               use cases (AuthService, UserSync, AuditService, MissionService, LogbookService, TaskService, CatalogService, …) + ports
internal/infrastructure/oidc/   TokenVerifier implementation (maps tmd-kit oidcauth principals)
internal/infrastructure/kittokens/ static API and MCP tokens (tmd-kit tokens), mapped onto domain.Principal
internal/infrastructure/ldap/   UserDirectory implementation (go-ldap)
internal/infrastructure/postgres/ repositories (pgx) + goose migrations; pgtest/ starts test containers
internal/infrastructure/blobfs/ BlobStore implementation (content-addressed files)
internal/infrastructure/rediscluster/ cluster coordination in Redis (leases, instance registry, worker inbox stream, due scan state)
internal/infrastructure/unitserver/ client of the units server
internal/delivery/http/         gin router, middleware, handlers, problem details
internal/delivery/http/docs/    OpenAPI template, served at /docs/openapi.yaml
```

Build info, logging, `/health`, `/ready` and `/api/status`, OIDC verification, static tokens (`tokens`), back-channel logouts (`logout`, `logoutbus`), user events (`userbus`) and service discovery (`servicebus`) come from tmd-kit; the API only wires them up.

Dependencies point inward: `delivery → usecase → domain`, and `infrastructure` implements the `usecase` ports. Everything is wired in `cmd/api` (the API) and `cmd/api-worker` (the workflow worker). To require a group on a route, use `middleware.RequireGroup("name")` after `middleware.Authenticate`.

## Documentation

These docs are a [docsify](https://docsify.js.org) site in `docs/`, published with GitHub Pages from `main`. Preview them locally with `npx docsify-cli serve docs` (or any static file server in `docs/`). New pages go into `docs/_sidebar.md`. Links are relative to the page, so they work on GitHub too; files outside `docs/` are linked by their GitHub URL, as GitHub Pages serves only `docs/`. `docs/plans/` and `docs/reviews/` are working notes and stay out of the sidebar.
