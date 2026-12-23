# TMD-API (tmd-api)

<!-- BEGIN TMD SHARED: identical in every TMD repository's CLAUDE.md; change it in all of them at once. -->

## TMD: shared instructions

This section is the same in the CLAUDE.md of every TMD repository: the TMD root (the deployment), `kit/`, `api/`, `frontend/`, `Tiles/`, `address-serv/`, `address-collectors/` and `unitsServe/`. The project's own notes follow it.

### Required skills

- **Go** (any Go coding, review, debugging, troubleshooting or setup task): load `golang-how-to` first, which picks the other Go skills a task needs. Also load these at the start of every Go task, whether or not the task mentions them:
  `golang-code-style`, `golang-naming`, `golang-documentation`, `golang-error-handling`, `golang-safety`, `golang-security`, `golang-testing`, `golang-modernize`, `golang-design-patterns`, `golang-data-structures`, `golang-database`, `golang-troubleshooting`, `golang-continuous-integration`.
  They come from `samber/cc-skills-golang` (`<repo>:<skill>` where a repo vendors them in `.claude/skills/`, pinned by `skills-lock.json`).
- **React / TypeScript** (the SPA in `frontend/`, and the UIs embedded in the tile server, address-serv and the units server under their `frontend/`): load `vercel-react-best-practices` for any React code, and `web-design-guidelines` when building or reviewing UI.
- **Security** (a security review or audit, or a change to auth, tokens, sessions, CORS or proxy trust): load `security-audit`, in addition to `golang-security` for Go.

### The stack

| Directory             | Repository         | What                                                                        |
| --------------------- | ------------------ | --------------------------------------------------------------------------- |
| `./` (TMD)            | TMD                | Deployment: `compose.yaml`, `.env.example`, `docs/` (reverse proxy, backup) |
| `kit/`                | TMD-Kit            | tmd-kit: the Go packages every service shares (`nilswitt.dev/tmd-kit`)      |
| `api/`                | TMD-API            | Universam's API (Go, clean architecture, PostgreSQL)                        |
| `frontend/`           | TMD-SPA            | Universam's SPA (Vite, React 19, TypeScript)                                |
| `Tiles/`              | TMD-Tiles          | tileserve-go: map tiles, geo objects, layers (Go + embedded React UI)       |
| `address-serv/`       | TMD-Address        | Addresses, geo objects, suggestions, collectors (Go + embedded React UI)    |
| `address-collectors/` | address-collectors | Collector executables for address-serv (Go standard library only)           |
| `unitsServe/`         | TMD-Units          | go-unit-mangement: units, FMS status, positions (Go + embedded React UI)    |

Each directory is its own Git repository with its own `main`. The TMD root does not track the others (they show as untracked there), so commit in the repository you changed. How the services depend on each other is in the TMD root's `docs/external/dependencies.md`.

### Working rules

- Commit messages carry no `Co-Authored-By` or other Claude/AI attribution trailers.
- Keep the docs true in the same change: this repository's `CLAUDE.md` (and any nested `CLAUDE.md`), `README.md`, `docs/` and the API spec it serves. A new or renamed environment variable, port or service URL also goes into the TMD root's `compose.yaml`, `.env.example` and `docs/`. A changed public path or header also goes into this repository's reverse-proxy guide and the TMD root's (`docs/external/reverse-proxy.md`).
- Contracts between repositories: when you change one side, check the other.
  - Service discovery (`servicebus`, RabbitMQ topic exchange `tmd.services`), OIDC back-channel logouts (`logoutbus`, fanout exchange `oidc.logout`) and user events (`userbus`, fanout exchange `tmd.users`) live in tmd-kit, whose contract tests pin their wire formats. Services that have not adopted tmd-kit yet keep their own copies of servicebus and logoutbus: those must stay compatible with tmd-kit's.
  - Static API and MCP tokens (`tmd_<service>_<kind>_…`), their tables and routes come from tmd-kit `tokens`.
  - The SPA calls the API, address-serv (`/api/suggest/*`) and the tile server directly.
  - Collectors implement address-serv's `docs/collectors/contract.md`.
- Comments explain why. Don't restate names.
- Before reporting work as done, run the repository's lint and tests (commands below). Tests that need PostgreSQL, Redis or RabbitMQ are skipped without their environment variable (in the API, without Docker, which they start containers in). Say so when they did not run.

<!-- END TMD SHARED -->

## Project notes

- Architecture: clean architecture with manual constructor injection. Wiring lives only in `cmd/api` (the API) and `cmd/api-worker` (the workflow worker, see `docs/plans/worker-inbox.md`).
- Keep `/api`, `/auth`, `/docs` route groups in `internal/delivery/http/router.go`.
- When adding or changing endpoints, update `internal/delivery/http/docs/openapi.yaml.tmpl`.
- Docs: a docsify site in `docs/`, published with GitHub Pages from `main` (`docs/index.html`, navigation in `docs/_sidebar.md`, which every new page joins). The README stays minimal (summary, link to the docs, quick start, license). The sections: `external/` (dependencies, Authentik and LDAP, the reverse proxy in `docs/external/reverse-proxy.md`), `configuration/` (environment variables, authentication, database, service discovery), `runtime/` (what admins change while it runs: permissions, catalogs, AAO, workflows, export templates, SPA settings), `user/` (using the API: conventions, tokens and MCP, missions, reports, events), `operations/` (Docker, HA, observability, backup, upgrade notes) and `development/`. Links are relative to the page; files outside `docs/` are linked by their GitHub URL. `docs/plans/` and `docs/reviews/` stay out of the sidebar. `internal/config/example_test.go` fails when `docs/configuration/environment.md` or `.env.example` miss a variable of `Config` or `WorkerConfig`, or show another default.
- Before finishing: `make lint test` (`make check` adds govulncheck). `./actions.sh` runs the CI workflow's jobs locally (never a release or image push; `-l` lists them, `./actions.sh lint` runs one). Lint uses the shared strict TMD config in `.golangci.yaml`; don't change it here alone. The pre-commit hook (`.githooks/pre-commit`, enabled via `make hooks`) runs hygiene, secret, tidy, format, lint and test checks.

## Data Entities
- Each one has an uuid v7 primary key, a `created_by`field for the username, a `updated_by` field for the username (with `created_by_id`/`updated_by_id`, foreign keys to `users`, set by the `entity_meta` trigger), a `created_at` timestamp, and an `updated_at` timestamp. The API returns them in RFC 3339 format with millisecond precision and UTC timezone.
- Each one has a `deleted_at` timestamp, which is null for active entities. The API returns 404 for deleted entities.
- Wire them to the audit-log table, where each change is recorded with the username, timestamp, and the changed fields.
- Every column that refers to a row of this database is a foreign key: lists of IDs become join tables, usernames of actors get a `<column>_id` next to them (the `actor_user_ids` trigger). IDs of other services' data (units, maps) stay plain.
- Register every new table, function and trigger in `internal/infrastructure/postgres/integrity.go`; the server verifies the schema against it on startup and refuses to start on drift.
- Decide for every new table whether the read-only caches (vehicles) may have it: tables with patient data, secrets or an instance's own state go into `localTables` in `internal/infrastructure/postgres/replica.go`, which also keeps their audit entries back; every other table is replicated. Keep the table in `docs/operations/caches.md` in step.
- Database diagram: `docs/development/database.dbml` ([DBML](https://dbml.dbdiagram.io/docs/)). Always keep it in sync with the schema: every migration in `internal/infrastructure/postgres/migrations/` that adds, changes or drops a table, column, default, index, check or foreign key updates it in the same commit, and so does a tmd-kit update that changes the token tables (`tokens`). A new table also gets a note and joins a `TableGroup`.
