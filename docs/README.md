# TMD-API

The API of Universam, built with gin and organized as clean architecture. It accepts OAuth 2.0 access tokens that an [Authentik](https://goauthentik.io) provider issued to the single-page app (SPA), static API and MCP tokens, and client certificates verified by an mTLS-terminating reverse proxy. Every caller must exist in an LDAP directory (the Authentik LDAP outpost), and those users are mirrored into PostgreSQL.

It is the backend of Universam ([TMD-SPA](https://github.com/Nils-witt/TMD-SPA)) and part of the TMD stack. To report a vulnerability, see [SECURITY.md](https://github.com/Nils-witt/TMD-API/blob/main/SECURITY.md).

| Path | Purpose |
|---|---|
| `/api/v1/...` | The API. Every `{id}` is the entity's UUID. The routes and their permissions are in the OpenAPI spec and the [Using the API](user/README.md) pages |
| `/api/tokens`, `/api/mcp-tokens`, `/api/service-accounts/...` | Static API and MCP tokens (tmd-kit, the same in every TMD service), see [Static API and MCP tokens](user/tokens.md) |
| `/health`, `/ready`, `/api/status` | Liveness, readiness and build info (tmd-kit), public |
| `/auth/...` | Auth helpers for the SPA: `GET /auth/config` (public OIDC client settings), `GET /auth/me` (claims of the validated token) and `POST /auth/backchannel-logout` |
| `/docs/openapi.yaml` | The OpenAPI spec (`/docs` and `/docs/` redirect to it). Open it in any OpenAPI viewer |

## Features

- **Missions** with a status lifecycle, tags, types and scopes, a mission search over every field, and an immutable **logbook** with file attachments that can only be revoked ([Missions](user/missions.md)).
- **Tasks**, also created and executed by **workflows** (no-code rules, run by the separate worker; [Workflows](runtime/workflows.md)).
- **Patients** and **UHS** (Unfallhilfsstellen): patient stays, arrivals, check-outs and transport requests; patient data is never deleted ([Patients and UHS](user/missions.md#patients-and-uhs)).
- **Reports**: intermediate and final mission reports rendered from Jinja-like export templates to PDF (via Gotenberg), shared with users and groups, and signed PDFs uploaded back ([Reports](user/reports.md)).
- **AAO** (Alarm- und Ausrückeordnung): unit types, rules per mission type and substitutions; proposes the nearest free units for a mission, then assigns and alarms them ([AAO](runtime/aao.md)).
- **Messages**: an in-application chat between user functions, with priorities, tags, transmission ways and acknowledgements ([Messages](user/missions.md#messages)).
- **Units**: the FMS statuses, positions and status requests of the units of a [units server](https://github.com/Nils-witt/TMD-Units), and the assignment of units to missions and scopes.
- **Permissions and sessions**: personal and functional permissions, user functions picked per session and mission scope, an admin group ([Permissions and user functions](runtime/permissions.md)).
- **Users from LDAP**: every caller must exist in LDAP; users and groups are mirrored into PostgreSQL and resynced periodically ([Users and LDAP](configuration/authentication.md#users-and-ldap)).
- **Auth**: Authentik access tokens, trusted and read-only issuers of other applications, client certificates through an mTLS proxy, static API and MCP tokens (tmd-kit); OIDC back-channel logout shared with the other services over RabbitMQ, and a disabled user's tokens revoked in every service ([Authentication and users](configuration/authentication.md)).
- **Audit log** of every change, **optimistic concurrency** with ETags, and **live change events** over a WebSocket (`/api/v1/events`) ([Basics](user/README.md), [Live events](user/events.md)).
- **MCP server** (`/api/v1/mcp`) with read-only tools for AI agents ([MCP](user/tokens.md#mcp-server)).
- **High availability**: any number of equal instances on one PostgreSQL, coordinated through Redis ([High availability](operations/high-availability.md)).
- **Runtime interface** shared with the TMD services: listens on 8080, `/health`, `/ready` and `/api/status`, a `healthcheck` subcommand for the container, JSON logs, service discovery over RabbitMQ, Prometheus **metrics** and pprof ([Observability](operations/observability.md)).

## How these docs are organized

| Section | What it covers |
|---|---|
| **External components** | What runs next to the API and has to be set up for it: PostgreSQL, Redis, RabbitMQ, Gotenberg, Authentik and its LDAP outpost, the reverse proxy |
| **Configuration** | What is set when the API starts: environment variables, authentication, the database connection, service discovery |
| **Runtime configuration** | What administrators change while the API runs, in the SPA's admin pages or through the API: permissions, user functions, catalogs, the AAO, workflows, export templates, SPA settings |
| **Using the API** | For clients and their authors: authentication, sessions, conventions, tokens, MCP, the domain's rules and live events |
| **Operations** | Running it: Docker, high availability, metrics and logs, backups, upgrades |
| **Development** | Working on the code: make targets, layout, checks, releasing |

## Quick start

Run the API locally against PostgreSQL and Redis in containers (Go 1.27):

```sh
docker run -d --name pg -e POSTGRES_USER=app -e POSTGRES_PASSWORD=app -p 5432:5432 postgres:17-alpine
docker run -d --name redis -p 6379:6379 redis:7-alpine
cp .env.example .env   # then fill in OIDC_*, LDAP_* and ADMIN_GROUP
make run               # go run ./cmd/api
```

The API refuses to start without the provider (`OIDC_ISSUER`, `OIDC_CLIENT_ID`), the directory (`LDAP_*`), `DATABASE_URL` and `REDIS_URL`, and it reaches the provider at startup. Migrations run at startup. Users are imported from LDAP the first time their token is used; set `ADMIN_GROUP` to an LDAP group to get the first admins, who then create the user functions everyone else signs in with. `curl localhost:8080/api/status` shows the build, and `/docs/openapi.yaml` the routes.

Next: [set up Authentik](external/authentik.md), then read the [environment variables](configuration/environment.md). For a whole stack in containers, see [Docker](operations/docker.md).
