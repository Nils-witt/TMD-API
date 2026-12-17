# TMD-API

The API of Universam, built with gin and organized as clean architecture. It accepts OAuth 2.0 access tokens that an [Authentik](https://goauthentik.io) provider issued to the single-page app (SPA), static API and MCP tokens, and client certificates verified by an mTLS-terminating reverse proxy. Every caller must exist in an LDAP directory (the Authentik LDAP outpost), and those users are mirrored into PostgreSQL.

| Path | Purpose |
|---|---|
| `/api/v1/...` | The API. Every `{id}` is the entity's UUID. The routes and their permissions are in the OpenAPI spec and [docs/DOMAIN.md](docs/DOMAIN.md) |
| `/api/tokens`, `/api/mcp-tokens`, `/api/service-accounts/...` | Static API and MCP tokens (tmd-kit, the same in every TMD service), see [docs/AUTH.md](docs/AUTH.md#static-api-and-mcp-tokens) |
| `/health`, `/ready`, `/api/status` | Liveness, readiness and build info (tmd-kit), public |
| `/auth/...` | Auth helpers for the SPA: `GET /auth/config` (public OIDC client settings), `GET /auth/me` (claims of the validated token) and `POST /auth/backchannel-logout` |
| `/docs/openapi.yaml` | The OpenAPI spec (`/docs` and `/docs/` redirect to it). Open it in any OpenAPI viewer |

It is the backend of Universam ([TMD-SPA](https://github.com/Nils-witt/TMD-SPA)) and part of the TMD stack. To run it behind a reverse proxy (TLS, forwarded headers, WebSockets, body sizes, rate limiting, mTLS), see [docs/REVERSE-PROXY.md](docs/REVERSE-PROXY.md). To upgrade a deployment from before the TMD unification, see [docs/UPGRADING.md](docs/UPGRADING.md). To report a vulnerability, see [SECURITY.md](SECURITY.md).

## Features

- **Missions** with a status lifecycle, tags, types and scopes, a mission search over every field, and an immutable **logbook** with file attachments that can only be revoked ([Missions](docs/DOMAIN.md#missions)).
- **Tasks**, also created and executed by **workflows** (webhooks, run by the separate worker).
- **Patients** and **UHS** (Unfallhilfsstellen): patient stays, arrivals, check-outs and transport requests; patient data is never deleted.
- **Reports**: intermediate and final mission reports rendered from Jinja-like export templates to PDF (via Gotenberg), shared with users and groups, and signed PDFs uploaded back ([Reports](docs/DOMAIN.md#reports)).
- **AAO** (Alarm- und Ausrückeordnung): unit types, rules per mission type and substitutions; proposes the nearest free units for a mission, then assigns and alarms them ([AAO](docs/DOMAIN.md#aao)).
- **Messages**: an in-application chat between user functions, with priorities, tags, transmission ways and acknowledgements.
- **Units**: the FMS statuses, positions and status requests of the units of a [units server](https://github.com/Nils-witt/TMD-Units), and the assignment of units to missions and scopes.
- **Permissions and sessions**: personal and functional permissions, user functions picked per session and mission scope, an admin group ([Permissions and sessions](docs/DOMAIN.md#permissions-and-sessions)).
- **Users from LDAP**: every caller must exist in LDAP; users and groups are mirrored into PostgreSQL and resynced periodically ([Users and LDAP](docs/AUTH.md#users-and-ldap)).
- **Auth**: Authentik access tokens, trusted and read-only issuers of other applications, client certificates through an mTLS proxy, static API and MCP tokens (tmd-kit); OIDC back-channel logout shared with the other services over RabbitMQ, and a disabled user's tokens revoked in every service ([docs/AUTH.md](docs/AUTH.md)).
- **Audit log** of every change, **optimistic concurrency** with ETags, and **live change events** over a WebSocket (`/api/v1/events`) ([Entities and audit log](docs/DOMAIN.md#entities-and-audit-log)).
- **MCP server** (`/api/v1/mcp`) with read-only tools for AI agents.
- **High availability**: any number of equal instances on one PostgreSQL, coordinated through Redis.
- **Runtime interface** shared with the TMD services: listens on 8080, `/health`, `/ready` and `/api/status`, a `healthcheck` subcommand for the container, JSON logs, service discovery over RabbitMQ, Prometheus **metrics** and pprof.

## Dependencies

| Dependency | Required | Used for |
|---|---|---|
| PostgreSQL (with `pg_trgm`, a trusted extension) | yes | All data; change events via `LISTEN/NOTIFY` |
| Redis | yes | Cluster coordination: leases, instance registry, the worker inbox |
| OpenID Connect provider (Authentik) | yes | Access tokens of the SPA, back-channel logout |
| LDAP (the Authentik LDAP outpost) | yes | Users and their groups |
| [Gotenberg](https://gotenberg.dev) 8 or 9 | no | PDF reports; without it reports answer 503 |
| RabbitMQ | no | Shared back-channel logouts, `user.disabled` events and service discovery |
| [TMD-Units](https://github.com/Nils-witt/TMD-Units) | no | Unit FMS statuses and positions; found by service discovery or `UNITS_URL` |
| Shared storage for `BLOB_DIR` | with more than one instance | Log files and report PDFs |

The packages every TMD service shares come from [tmd-kit](https://github.com/Nils-witt/TMD-Kit) (`nilswitt.dev/tmd-kit`): build info, logging, the health endpoints, OIDC token verification, static API and MCP tokens, back-channel logouts, user events and service discovery.

The SPA ([TMD-SPA](https://github.com/Nils-witt/TMD-SPA)) calls this API. It also calls [TMD-Address](https://github.com/Nils-witt/TMD-Address) (address suggestions) and [TMD-Tiles](https://github.com/Nils-witt/TMD-Tiles) (map overlays) directly, not through the API. The admin group sets their URLs in `/api/v1/service-urls` (Admin → Service URLs), else the SPA's `config.json` does.

## Quick start

Run the API locally against PostgreSQL and Redis in containers (Go 1.27):

```sh
docker run -d --name pg -e POSTGRES_USER=app -e POSTGRES_PASSWORD=app -p 5432:5432 postgres:17-alpine
docker run -d --name redis -p 6379:6379 redis:7-alpine
cp .env.example .env   # then fill in OIDC_*, LDAP_* and ADMIN_GROUP
make run               # go run ./cmd/api
```

The API refuses to start without the provider (`OIDC_ISSUER`, `OIDC_CLIENT_ID`), the directory (`LDAP_*`), `DATABASE_URL` and `REDIS_URL`, and it reaches the provider at startup. Migrations run at startup. Users are imported from LDAP the first time their token is used; set `ADMIN_GROUP` to an LDAP group to get the first admins, who then create the user functions everyone else signs in with. `curl localhost:8080/api/status` shows the build, and `/docs/openapi.yaml` the routes.

### Setting up Authentik

1. Create an **OAuth2/OpenID Provider** with these settings:
   - **Client type:** `Public` (the SPA cannot keep a secret).
   - **Redirect URIs:** your SPA's callback URL(s).
   - **Signing Key:** select a certificate. Without one, Authentik signs with HS256 using the client secret, and this API rejects those tokens.
   - **Scopes:** `openid`, `profile`, `email`. The default `profile` mapping includes `groups`.
   - **Subject mode:** one that makes `sub` the user's LDAP `entryUUID` (`LDAP_ID_ATTR`), the user's directory ID in the API. Static tokens belong to the `sub`, and token management refuses a sign-in whose `sub` is not the caller's directory ID.
2. Create an **Application** that uses this provider.
3. Set the provider's **Back-Channel Logout URL** to `https://<api-host>/auth/backchannel-logout`.
4. Copy the provider's **OpenID Configuration Issuer** (e.g. `https://auth.example.com/application/o/<slug>/`) into `OIDC_ISSUER` and the **Client ID** into `OIDC_CLIENT_ID`.
5. Create an **LDAP Provider** plus outpost, and a service account with permission to search the directory. Its DN looks like `cn=<svc>,ou=users,dc=ldap,dc=goauthentik,dc=io`. Set `LDAP_BIND_DN`/`LDAP_BIND_PASSWORD` and `LDAP_BASE_DN` (e.g. `dc=ldap,dc=goauthentik,dc=io`), and check that the attribute defaults (`LDAP_*_ATTR`, `LDAP_USER_FILTER`) match your outpost.

How tokens are checked, and how users come from LDAP, is in [docs/AUTH.md](docs/AUTH.md).

### Docker

```sh
docker compose up --build  # 2 API instances + 2 workers + nginx + PostgreSQL + Redis + RabbitMQ + Gotenberg
curl localhost:8080/ready  # answered by api-1 or api-2
```

[`compose.yaml`](compose.yaml) reads `OIDC_*` and `LDAP_*` from `.env` and points `DATABASE_URL` and `REDIS_URL` at its own services. Released images are at `ghcr.io/nils-witt/tmd-api`. One image runs both commands: `/api` (the entrypoint) and the workflow worker, started with `--entrypoint /api-worker`. Start the workers after the API, which migrates the database. The image listens on 8080 and keeps `BLOB_DIR` at `/data/blobs`. Its `HEALTHCHECK` runs `api healthcheck`, which probes `GET /health` on `HTTP_ADDR`; `api-worker healthcheck` probes `WORKER_HTTP_ADDR`.

### Production deployment

The Quick start and `compose.yaml` are for local development: plain HTTP, a database without TLS and example passwords. For a real deployment, also take care of the following.

#### Reverse proxy and rate limiting

The API speaks plain HTTP only. Run it behind a reverse proxy that terminates TLS, sets `X-Forwarded-For` and `X-Forwarded-Proto` (with `TRUSTED_PROXIES` set to its address), routes all of `/api/`, passes WebSocket upgrades on `/api/v1/events` and allows uploads of `MAX_UPLOAD_BYTES`. The API limits writes and expensive requests per caller and instance (`RATE_LIMIT_*`); the proxy should limit by client address in front of it. The details, an nginx example and the mTLS proxy for client certificates are in [docs/REVERSE-PROXY.md](docs/REVERSE-PROXY.md).

#### Database

Migrations run on startup, under a PostgreSQL advisory lock, so instances can start at the same time. Migration `00023` creates the `pg_trgm` extension, which indexes the mission search's substring filters. It is a trusted extension, so the database owner can create it without superuser rights. An instance refuses to start on a schema that differs from the one it expects, including a database migrated by a newer version. The connection pool is configured through `DATABASE_URL` parameters:

| Parameter | pgx default | Meaning |
| --- | --- | --- |
| `pool_max_conns` | 4 or the number of CPUs, whichever is larger | Maximum open connections per instance. Keep instances × this below PostgreSQL's `max_connections` |
| `pool_min_conns` | 0 | Connections kept open when idle |
| `pool_max_conn_lifetime` | `1h` | Connections are replaced after this age (e.g. after a failover) |
| `pool_max_conn_idle_time` | `30m` | Idle connections are closed after this time |
| `pool_health_check_period` | `1m` | How often idle connections are checked |

Example: `postgres://app:secret@db:5432/app?sslmode=require&pool_max_conns=20&pool_max_conn_lifetime=30m`. The `tmd_api_db_pool_*` metrics show whether requests wait for connections.

#### High availability

Two or more instances can run side by side on the same PostgreSQL cluster. All of them are equal (master-master): each serves reads and writes, and no request needs a particular instance, so the load balancer needs no sticky sessions. [`compose.yaml`](compose.yaml) runs two instances behind nginx ([`deploy/nginx.conf`](deploy/nginx.conf)).

- **Requests** carry no server-side session: tokens are verified against the JWKS, and permissions and data are read from the database on each request. Writes use database transactions.
- **Change events** (`/api/v1/events`) reach every instance through PostgreSQL `LISTEN/NOTIFY`, fired from the audit trigger on commit. A WebSocket client connected to any instance sees every change.
- **Cluster jobs** (the LDAP sync with the disabled-user relay, and on the workers the due task scanner) must run once per cluster, not once per instance. Each one is guarded by a lease in Redis. The instance holding the lease runs the job and renews the lease. When that instance stops, it releases the lease and another instance takes the job over at once. When it dies, the takeover happens within `LEASE_TTL`. The due time handled is kept in Redis, so the next worker carries on where the last one stopped.
- **Workflows** run on the workers (`cmd/api-worker`), any number side by side. Each change that may start workflows writes a row to the worker inbox table in its own transaction, and the row's id is handed to the workers over a Redis stream after the commit. A worker claims the row, runs the workflows and deletes it; a failed row stays for `WORKER_FAILED_RETENTION`. Rows whose id was lost, or whose worker died, are picked up by the workers' scan. If Redis is down, the rows wait for the scan. The workers verify the schema the API migrates, so start them after the API.
- **Readiness:** `GET /ready` answers 200 while the database answers and the instance listens for changes. On SIGTERM it answers 503 for `SHUTDOWN_DRAIN_DELAY` while still serving. Point the load balancer's active health check at it. `GET /health` is liveness only, and `GET /api/status` reports the build and the instance. Redis is not checked: if it is down, requests are still served and the cluster jobs pause until it is back.
- **Status:** `GET /api/v1/cluster` (admin group) lists the instances alive and the lease holders.

Requirements:

- `BLOB_DIR` must be **shared storage** mounted by every instance (NFS, CephFS, …). Otherwise a file uploaded through one instance is missing on the others. Blobs are written to a temp file and renamed, so concurrent writes are safe.
- `DATABASE_URL` must reach the **primary** directly, or through a session-mode pooler. `LISTEN` does not work through PgBouncer transaction mode or on replicas.
- The load balancer must pass WebSocket upgrades for `/api/v1/events` and allow long idle times. Set `TRUSTED_PROXIES` to its address.

Upgrades: roll out by starting the new version's instances first, then stopping the old ones. Old instances keep running until they are replaced, but cannot be restarted on the newer schema.

#### Observability

Logs go to stdout, one JSON object per line by default (`LOG_FORMAT`). Every line written while handling a request carries its `request_id` (the `X-Request-ID` header, generated if missing), so a request can be followed across the access log and the use case logs.

With `METRICS_ADDR` set, a separate internal listener serves Prometheus metrics at `/metrics` and Go profiles at `/debug/pprof/`:

- `tmd_api_http_request_duration_seconds{method,route,status}`: rate, errors and latency per route template. `tmd_api_http_requests_in_flight` is the number of requests being served.
- `tmd_api_db_pool_*`: connections by state, acquires, waits for a connection.
- `tmd_api_change_listener_connected`, `tmd_api_cluster_lease_held{lease}`: whether this instance follows the change feed and which cluster jobs it runs.
- The Go runtime and process metrics.

The workers serve, with their own `METRICS_ADDR`, the pool and runtime metrics and:

- `tmd_api_worker_inbox_rows{status}` and `tmd_api_worker_inbox_oldest_seconds`: the rows waiting, being run and failed, and how long the oldest unhandled one has waited. They read the shared table, so every worker reports the same values; alert on failed rows and on a growing age. `tmd_api_worker_inbox_scrape_error` is 1 if the table could not be read.
- `tmd_api_worker_inbox_handled_total{result}` (`completed`, `failed`, `claim_lost`) and `tmd_api_workflow_runs_total{result}` (`succeeded`, `failed`): what this worker did since it started.

#### Backup and restore

All state is in PostgreSQL and `BLOB_DIR`; Redis holds only coordination state and can be lost. Back up both together: dump the database first, then copy `BLOB_DIR`. Blobs are content-addressed and only ever added, so the later copy holds every file the dump refers to. The TMD root's `Backup.md` covers the whole stack.

## Configuration

The API reads its configuration from environment variables only. The `Config` struct in [`internal/config`](internal/config) defines them (`WorkerConfig` for the worker), and the API refuses to start when a value is missing or invalid, naming the variable. A `.env` file in the working directory is loaded if it exists, and real environment variables take precedence over it. [`.env.example`](.env.example) lists every variable. The settings a reverse proxy has to match (`TRUSTED_PROXIES`, `PROXY_AUTH_HEADER`, `MAX_UPLOAD_BYTES`, the `HTTP_*_TIMEOUT`s and the rate limits) are explained in [docs/REVERSE-PROXY.md](docs/REVERSE-PROXY.md).

| Variable | Default | Description |
|---|---|---|
| `HTTP_ADDR` | `:8080` | Listen address |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `LOG_FORMAT` | `json` | `json` (one object per line, for log collectors) or `text` |
| `OIDC_ISSUER` | required | Authentik provider issuer URL |
| `OIDC_CLIENT_ID` | required | SPA client ID |
| `OIDC_AUDIENCE` | the value of `OIDC_CLIENT_ID` | Required `aud` value |
| `OIDC_SCOPES` | `openid profile email` | Space-separated scopes for the OpenAPI spec and `/auth/config` |
| `OIDC_GROUPS_CLAIM` | `groups` | Claim mapped to `Principal.Groups` |
| `OIDC_TRUSTED_ISSUERS` | – | Comma-separated issuers of other applications whose tokens (for `OIDC_AUDIENCE`) get full access (see [How auth works](docs/AUTH.md#how-auth-works)) |
| `OIDC_READONLY_ISSUERS` | – | Comma-separated issuers whose tokens (any audience) may only make GET requests |
| `OIDC_DISCOVERY_TIMEOUT` | `15s` | Deadline for fetching the discovery documents of the provider and the extra issuers at startup |
| `CORS_ALLOWED_ORIGINS` | – | Comma-separated SPA origins; empty turns CORS off. Credentials are allowed for them, so a browser can present a client certificate cross-origin |
| `DATABASE_URL` | required | PostgreSQL connection string; pool settings go into it (see [Database](#database)) |
| `PROXY_AUTH_HEADER` | – | Header carrying the client certificate subject DN from the reverse proxy; empty turns it off. Only accepted from `TRUSTED_PROXIES`, which is then required (see [Client certificates](docs/AUTH.md#client-certificates-via-a-reverse-proxy)) |
| `LDAP_URL` | required | `ldap://host:389` or `ldaps://host:636` |
| `LDAP_STARTTLS` | off | Upgrade an `ldap://` connection with StartTLS |
| `LDAP_TLS_INSECURE_SKIP_VERIFY` | off | Accept untrusted/self-signed LDAP server certificates (`ldaps://` and StartTLS). Insecure; test setups only |
| `LDAP_CA_CERT_FILE` | – | PEM file with CA certificate(s) trusted for the LDAP server in addition to the system roots (e.g. a private CA). Mount it into the container |
| `LDAP_BIND_DN` | required | Service account DN |
| `LDAP_BIND_PASSWORD` | required | Service account password |
| `LDAP_BASE_DN` | required | Search base |
| `LDAP_USER_FILTER` | `(objectClass=user)` | Filter that selects user entries |
| `LDAP_ID_ATTR` | `entryUUID` | Stable unique user ID attribute |
| `LDAP_USERNAME_ATTR` | `cn` | Username attribute (matched against `preferred_username` and the certificate CN) |
| `LDAP_SYNC_INTERVAL` | `15m` | How often stored users are refreshed from LDAP |
| `ADMIN_GROUP` | – | Group name whose members manage user functions and grant permissions, hold every personal permission, may work as the All permissions function, see every group and every report. Matched against `Principal.Groups` (token `groups` claim, or LDAP groups for certificate callers). Empty: 403 for everyone |
| `SESSION_IDLE_TIMEOUT` | `30m` | A session not used for this long ends; an open event stream counts as use |
| `BLOB_DIR` | `./data/blobs` | Directory for log file contents and report PDFs (`/data/blobs` in the image). Created if missing |
| `MAX_UPLOAD_BYTES` | `52428800` | Maximum request body (50 MiB) when creating a log entry with files or uploading a signed report |
| `UNITS_URL` | – | Units server whose units' FMS statuses `GET /api/v1/units` and `GET /api/v1/units/status-changes` serve, with their last known `position` (`https://…`, or `http://…` on a trusted network such as the compose stack's, where the token travels in the clear). Every instance follows its event stream and keeps the units and the latest 500 status changes in memory. The units server records FMS 0, 5 and 9 as requests that leave the status alone; they are listed as each unit's `requests`, recorded as changes with `request: true`, and acknowledged through `POST /api/v1/units/{id}/requests/{code}/acknowledge` (recorded under the token's account). Unset, and not found by service discovery: both lists are empty |
| `UNITS_TOKEN` | – | API token of the units server (its Users page → API tokens) for `UNITS_URL`; required with it, never sent to the browser. Its account acknowledges the requests users acknowledge here |
| `UNITS_ALLOW_HTTP` | off | Accepts a units server that [service discovery](#service-discovery) announces at an `http://` URL (on a trusted network only) |
| `SERVICE_DISCOVERY_SECRET` | – | Secret shared by the TMD services, at least 32 bytes; empty turns discovery off. With `AMQP_URL`, the API announces itself and, without `UNITS_URL`, finds the units server over [service discovery](#service-discovery) |
| `SERVICE_URL` | – | URL the other services reach the API at, e.g. `http://api:8080`; required with `SERVICE_DISCOVERY_SECRET` |
| `SERVICE_ANNOUNCE_INTERVAL` | `1m` | How often the API announces itself |
| `MCP_ENABLED` | `false` | Serves the [Model Context Protocol](https://modelcontextprotocol.io) at `POST /api/v1/mcp` (Streamable HTTP, stateless) with read-only tools: `search_missions`, `get_mission`, `list_log_entries`, `list_tasks`, `list_mission_units`, `aao_proposal` and, with a units server, `list_units`. Callers authenticate like the API, or with a [static MCP token](docs/AUTH.md#static-api-and-mcp-tokens), and see what the API shows them; requests count against `RATE_LIMIT_EXPENSIVE_PER_MINUTE` |
| `TASK_WEBHOOK_TIMEOUT` | `10s` | Bounds a webhook sent by executing an action task |
| `TASK_WEBHOOK_ALLOW_PRIVATE` | `false` | Lets action task webhooks reach loopback, private and link-local addresses (internal services). Off, they are refused whatever a host name resolves to; redirects are never followed |
| `TASK_WEBHOOK_ALLOWED_HOSTS` | – | Comma-separated hosts action task webhooks may reach (`.example.com` for subdomains). Unset: any host |
| `GOTENBERG_URL` | – | [Gotenberg](https://gotenberg.dev) 8 or 9 server (`http(s)://host[:port]`) that converts mission exports to PDF. Unset: intermediate and final reports answer 503 |
| `REPORT_TIME_ZONE` | `Europe/Berlin` | IANA time zone the times of intermediate and final reports are shown in |
| `AMQP_URL` | – | RabbitMQ `amqp://user:pass@host:5672/vhost` (or `amqps://`) sharing [back-channel logouts](docs/AUTH.md#back-channel-logout) and [disabled users](docs/AUTH.md#disabled-users) with the other services, and carrying service discovery. Empty: logouts this service receives apply here only, and the other services keep the tokens of disabled users |
| `AMQP_LOGOUT_EXCHANGE` | `oidc.logout` | Fanout exchange all services publish their logouts to; the same everywhere |
| `AMQP_LOGOUT_QUEUE` | `oidc.logout.api` | This service's durable queue on the exchange, shared by its instances |
| `OIDC_LOGOUT_RETENTION` | `24h` | How long a logout is remembered; longer than the access tokens live |
| `REDIS_URL` | required | `redis://[user:pass@]host:port[/db]` or `rediss://…`. Coordinates the instances, see [High availability](#high-availability) |
| `REDIS_KEY_PREFIX` | `tmd-api:` | Prefix of every Redis key, so clusters can share one Redis |
| `INSTANCE_ID` | host name + random suffix | Name of this instance in the cluster (logs, `GET /api/v1/cluster`) |
| `LEASE_TTL` | `15s` | Time until another instance takes over a cluster job (LDAP sync; the due task scanner on the workers) from an instance that died. At least `3s` |
| `SHUTDOWN_DRAIN_DELAY` | `5s` | How long a stopping instance answers `GET /ready` with 503 while still serving, before it closes its listener |
| `TRUSTED_PROXIES` | – | Comma-separated IPs/CIDRs of load balancers whose `X-Forwarded-For` sets the client address and whose `PROXY_AUTH_HEADER` is accepted; empty trusts none |
| `METRICS_ADDR` | – | Internal address (e.g. `:9090`) serving Prometheus `/metrics` and `/debug/pprof/`; empty turns it off. Never expose it publicly |
| `RATE_LIMIT_WRITES_PER_MINUTE` | `300` | Requests changing state per caller (principal, or client address) and instance, bursts of a fifth. `0` disables |
| `RATE_LIMIT_EXPENSIVE_PER_MINUTE` | `30` | Additional limit for uploads, PDF exports and downloads and the mission search, bursts of a third. `0` disables |
| `MAX_EVENT_STREAMS_PER_USER` | `10` | Open `/api/v1/events` streams per principal and instance; more are closed with code 4429. `0` disables |
| `HTTP_REQUEST_TIMEOUT` | `30s` | Deadline for reading the body and writing the response of the JSON routes |
| `HTTP_TRANSFER_TIMEOUT` | `10m` | Deadline for routes uploading or downloading files (log entries with files, log file contents, signed reports, report PDFs) |
| `HTTP_EXPORT_TIMEOUT` | `2m` | Deadline for routes rendering a PDF with Gotenberg (intermediate reports, template previews, creating reports) |
| `HTTP_SHUTDOWN_TIMEOUT` | `15s` | How long the graceful shutdown waits for in-flight requests after draining |

### Worker

The workflow worker (`cmd/api-worker`) reads `DATABASE_URL`, `REDIS_URL`, `REDIS_KEY_PREFIX`, `INSTANCE_ID`, `LEASE_TTL`, `METRICS_ADDR`, `LOG_LEVEL`, `LOG_FORMAT`, `UNITS_URL`/`UNITS_TOKEN`/`UNITS_ALLOW_HTTP` and the `TASK_WEBHOOK_*` settings like the API, and:

| Variable | Default | Description |
|---|---|---|
| `WORKER_HTTP_ADDR` | `:8081` | Address serving `GET /health` (200 while the database answers); `api-worker healthcheck` probes it |
| `WORKER_CONCURRENCY` | `4` | Inbox rows one worker handles at the same time |
| `WORKER_CLAIM_TTL` | `60s` | How long a claim of a row outlives a worker that stopped renewing it: the time until another worker takes the row over. At least `3s` |
| `WORKER_STALE_INTERVAL` | `30s` | How often a worker scans for rows not handed to it |
| `WORKER_STALE_AGE` | `30s` | How old a row must be before the scan takes it, so rows just handed over are left to their worker |
| `WORKER_FAILED_RETENTION` | `168h` | How long a failed row is kept for inspection |

### Service discovery

With `SERVICE_DISCOVERY_SECRET` and `AMQP_URL` set, the API announces itself on the RabbitMQ topic exchange `tmd.services`, like the other TMD services. Without `UNITS_URL` and `UNITS_TOKEN`, it also finds the units server there: the units server announces its URL, and the API asks it for an API token for this instance (the request and the encrypted reply are signed with the secret). The token acts as the units server's account `service:api`, is renewed at half its lifetime, and again after a 401 (e.g. when an administrator deleted the account). Until the units server is found, the units lists are empty and the units connection shows as disconnected. The protocol comes from tmd-kit's `servicebus` package, which pins its wire format.

## Development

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

The tests that need PostgreSQL, Redis or RabbitMQ start containers with testcontainers (`internal/infrastructure/postgres/pgtest`); without Docker they are skipped. `internal/config` checks that this README's configuration tables and `.env.example` list every variable `Config` and `WorkerConfig` read, with their defaults. When adding or changing endpoints, update the OpenAPI template `internal/delivery/http/docs/openapi.yaml.tmpl`.

### Pre-commit hook

`make hooks` points git at the versioned hooks in [`.githooks/`](.githooks/pre-commit). On every commit the hook checks the staged files:

| Check | What it does |
|---|---|
| Hygiene | trailing whitespace and conflict markers, missing final newline, files over 1 MiB, YAML syntax (`tools/yamlcheck`) |
| Secrets | rejects `.env*` (except `.env.example`) and key files. Uses [gitleaks](https://github.com/gitleaks/gitleaks) if installed, otherwise built-in patterns (private keys, AWS/GitHub/Slack tokens, JWTs) |
| Go (only when Go files changed) | `go mod tidy -diff`, `golangci-lint fmt --diff`, `golangci-lint run`, `go test -short ./...` |

Run the checks without committing via `./.githooks/pre-commit`, and skip them once with `git commit --no-verify`. The Go checks run against the working tree, so unstaged edits in partially staged files are included.

### CI

CI runs `go mod tidy -diff`, the tests (including the Docker-backed ones), golangci-lint and govulncheck. CodeQL runs on pushes, pull requests and weekly, and the Docker workflow scans the image with Trivy before pushing it. CI also compares the shared section of `CLAUDE.md` with the TMD root's copy. The TMD repository is private, so the check reads it with the Actions secret `TMD_ROOT_TOKEN`, a fine-grained token that can only read Nils-witt/TMD's contents. Dependabot runs get no Actions secrets and skip the comparison.

### Layout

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

## Releasing

Push a `v*` tag (for example `v1.4.0`). The Docker workflow builds the image, scans it with Trivy (fixable HIGH and CRITICAL findings stop it) and pushes it to `ghcr.io/nils-witt/tmd-api` with the semver tags. The Release workflow runs GoReleaser, which attaches the `api` and `api-worker` binaries for Linux, macOS and Windows to a GitHub release. The first release after the TMD unification needs the notes in [docs/UPGRADING.md](docs/UPGRADING.md), and ships together with the SPA's token pages.

## License

Copyright (C) 2026 Nils Witt

This program is free software: you can redistribute it and/or modify it under the terms of the GNU General Public License as published by the Free Software Foundation, version 3 of the License.

This program is distributed in the hope that it will be useful, but WITHOUT ANY WARRANTY; without even the implied warranty of MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the GNU General Public License for more details.

You should have received a copy of the GNU General Public License along with this program. If not, see <https://www.gnu.org/licenses/>. The full text is in [LICENSE](LICENSE) and [COPYING](COPYING).
