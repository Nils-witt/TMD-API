# Environment variables

This page is the reference of every variable; `internal/config` tests fail when it misses one or shows another default.

The API reads its configuration from environment variables only. The `Config` struct in [`internal/config`](https://github.com/Nils-witt/TMD-API/tree/main/internal/config) defines them (`WorkerConfig` for the worker), and the API refuses to start when a value is missing or invalid, naming the variable. A `.env` file in the working directory is loaded if it exists, and real environment variables take precedence over it. [`.env.example`](https://github.com/Nils-witt/TMD-API/blob/main/.env.example) lists every variable. The settings a reverse proxy has to match (`TRUSTED_PROXIES`, `PROXY_AUTH_HEADER`, `MAX_UPLOAD_BYTES`, the `HTTP_*_TIMEOUT`s and the rate limits) are explained in [Reverse proxy](../external/reverse-proxy.md).

At startup the API (and the worker) logs every variable it reads, one `config` record each at level `info`, with its value or the default that applies. Secrets are masked: passwords in URLs, and variables named `*_SECRET`, `*_TOKEN`, `*_PASSWORD` or `*_KEY`, show at most their last five characters.

| Variable | Default | Description |
|---|---|---|
| `HTTP_ADDR` | `:8080` | Listen address |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `LOG_FORMAT` | `json` | `json` (one object per line, for log collectors) or `text` |
| `OIDC_ISSUER` | required | Authentik provider issuer URL |
| `OIDC_CLIENT_ID` | required | SPA client ID |
| `OIDC_AUDIENCE` | the value of `OIDC_CLIENT_ID` | Required `aud` value |
| `OIDC_SCOPES` | `openid profile email offline_access` | Space-separated scopes for the OpenAPI spec and `/auth/config`; `offline_access` gets the refresh token the SPA renews its tokens with |
| `OIDC_GROUPS_CLAIM` | `groups` | Claim mapped to `Principal.Groups` |
| `OIDC_TRUSTED_ISSUERS` | – | Comma-separated issuers of other applications whose tokens (for `OIDC_AUDIENCE`) get full access (see [How auth works](authentication.md#how-auth-works)) |
| `OIDC_READONLY_ISSUERS` | – | Comma-separated issuers whose tokens (any audience) may only make GET requests |
| `OIDC_DISCOVERY_TIMEOUT` | `15s` | Deadline for fetching the discovery documents of the provider and the extra issuers at startup |
| `OIDC_MAX_TOKEN_LIFETIME` | `24h` | Access tokens valid for longer are refused, as a logout that revokes them would be forgotten too early |
| `OIDC_CACHE_DIR` | – | Directory that keeps the discovery documents and signing keys, so the API starts and checks tokens while the provider cannot be reached. Whoever can write there can forge tokens. Empty keeps nothing, except on a cache, which then uses `KEYS_DIR`/oidc |
| `CORS_ALLOWED_ORIGINS` | – | Comma-separated SPA origins; empty turns CORS off. Credentials are allowed for them, so a browser can present a client certificate cross-origin |
| `DATABASE_URL` | required | PostgreSQL connection string; pool settings go into it (see [Database](database.md)) |
| `PROXY_AUTH_HEADER` | – | Header carrying the client certificate's common name (the CN alone, not the subject DN) from the reverse proxy; empty turns it off. Only accepted from `TRUSTED_PROXIES`, which is then required (see [Client certificates](authentication.md#client-certificates-via-a-reverse-proxy)) |
| `PROXY_AUTH_MATCH` | `username` | What that common name is compared with, ignoring case: the LDAP `username` or the `email` address |
| `LDAP_URL` | required | `ldap://host:389` or `ldaps://host:636`. A [cache](../operations/caches.md) needs none of the `LDAP_*` variables |
| `LDAP_STARTTLS` | off | Upgrade an `ldap://` connection with StartTLS |
| `LDAP_TLS_INSECURE_SKIP_VERIFY` | off | Accept untrusted/self-signed LDAP server certificates (`ldaps://` and StartTLS). Insecure; test setups only |
| `LDAP_CA_CERT_FILE` | – | PEM file with CA certificate(s) trusted for the LDAP server in addition to the system roots (e.g. a private CA). Mount it into the container |
| `LDAP_BIND_DN` | required | Service account DN |
| `LDAP_BIND_PASSWORD` | required | Service account password |
| `LDAP_BASE_DN` | required | Search base |
| `LDAP_USER_FILTER` | `(objectClass=user)` | Filter that selects user entries |
| `LDAP_ID_ATTR` | `entryUUID` | Stable unique user ID attribute |
| `LDAP_USERNAME_ATTR` | `cn` | Username attribute (matched against `preferred_username` and, unless `PROXY_AUTH_MATCH=email`, the certificate CN) |
| `LDAP_SYNC_INTERVAL` | `15m` | How often stored users are refreshed from LDAP |
| `ADMIN_GROUP` | – | Group name whose members manage user functions and grant permissions, hold every personal permission, may work as the All permissions function, see every group and every report. Matched against `Principal.Groups` (token `groups` claim, or LDAP groups for certificate callers). Empty: 403 for everyone |
| `TOKEN_MAX_LIFETIME` | `8760h` | How long an API or MCP token may be valid (a year), and is without an expiry. `0` allows tokens that never expire |
| `TOKEN_LOGIN_MAX_AGE` | `15m` | How recently a user must have signed in at the provider (`auth_time`) to issue an API or MCP token. `0` does not ask, for a provider that does not say |
| `SESSION_IDLE_TIMEOUT` | `30m` | A session not used for this long ends; an open event stream counts as use |
| `BLOB_DIR` | `./data/blobs` | Directory for log file contents and report PDFs (`/data/blobs` in the image). Created if missing |
| `INSTANCE_ROLE` | – | `cloud` records every change for read-only [caches](../operations/caches.md) and issues offline passes. `cache` runs the API as such a cache: read-only, without LDAP and Redis. Empty: an instance without caches |
| `CLOUD_URL` | – | Origin of the cloud's API, e.g. https://api.example.com. Required for a cache, like the next two |
| `CLOUD_SERVER_ID` | – | The `server_id` the cloud's API logs at startup |
| `CLOUD_PUBLIC_KEY_FILE` | – | PEM file with the `public_key` the cloud's API logs at startup. The cache trusts what is signed with it |
| `REPLICA_ALLOW_HTTP` | `false` | Lets a cache use http:// URLs of the cloud and other caches. For development: the data crosses the network readable |
| `KEYS_DIR` | `./data/keys` | Directory with the key pair that signs the overlay tokens of [screens](../user/screens.md), and with `INSTANCE_ROLE` the server UUID; the instances of the stack know each other by both (`/data/keys` in the image). Created if missing. Several instances on one database must share it. Keep it: with a new key every cache must be set up again |
| `SCREEN_LINK_MAX_DURATION` | `720h` | The longest an operator may link a [screen](../user/screens.md) to a scope before renewing the link |
| `OFFLINE_PASS_TTL` | `24h` | How long an offline pass lets a user work at a cache without the OpenID provider |
| `MAX_UPLOAD_BYTES` | `52428800` | Maximum request body (50 MiB) when creating a log entry with files or uploading a signed report |
| `UNITS_URL` | – | Units server whose units' FMS statuses `GET /api/v1/units` and `GET /api/v1/units/status-changes` serve, with their last known `position` (and, from its position history, where they were at a past time: `GET /api/v1/units/positions?at=`, which needs a TMD-Units with `GET /api/units/positions`) (`https://…`, or `http://…` on a trusted network such as the compose stack's, where the token travels in the clear). Every instance follows its event stream and keeps the units and the latest 500 status changes in memory. The units server records FMS 0, 5 and 9 as requests that leave the status alone; they are listed as each unit's `requests`, recorded as changes with `request: true`, and acknowledged through `POST /api/v1/units/{id}/requests/{code}/acknowledge` (recorded under the token's account). Unset, and not found by service discovery: both lists are empty |
| `UNITS_TOKEN` | – | API token of the units server (its Users page → API tokens) for `UNITS_URL`; required with it, never sent to the browser. Its account acknowledges the requests users acknowledge here |
| `UNITS_ALLOW_HTTP` | off | Accepts a units server that [service discovery](service-discovery.md) announces at an `http://` URL (on a trusted network only) |
| `SERVICE_DISCOVERY_SECRET` | – | Secret shared by the TMD services, at least 32 bytes; empty turns discovery off. With `AMQP_URL`, the API announces itself and, without `UNITS_URL`, finds the units server over [service discovery](service-discovery.md) |
| `SERVICE_URL` | – | URL the other services reach the API at, e.g. `http://api:8080`; required with `SERVICE_DISCOVERY_SECRET` |
| `SERVICE_ANNOUNCE_INTERVAL` | `1m` | How often the API announces itself |
| `MCP_ENABLED` | `false` | Serves the [Model Context Protocol](https://modelcontextprotocol.io) at `POST /api/v1/mcp` (Streamable HTTP, stateless) with read-only tools: `search_missions`, `get_mission`, `list_log_entries`, `list_tasks`, `list_mission_units`, `aao_proposal` and, with a units server, `list_units`. Callers authenticate like the API, or with a [static MCP token](../user/tokens.md), and see what the API shows them; requests count against `RATE_LIMIT_EXPENSIVE_PER_MINUTE` |
| `TASK_WEBHOOK_TIMEOUT` | `10s` | Bounds a webhook sent by executing an action task |
| `TASK_WEBHOOK_ALLOW_PRIVATE` | `false` | Lets action task webhooks reach loopback, private and link-local addresses (internal services). Off, they are refused whatever a host name resolves to; redirects are never followed |
| `TASK_WEBHOOK_ALLOWED_HOSTS` | – | Comma-separated hosts action task webhooks may reach (`.example.com` for subdomains). Unset: any host |
| `GOTENBERG_URL` | – | [Gotenberg](https://gotenberg.dev) 8 or 9 server (`http(s)://host[:port]`) that converts mission exports to PDF. Unset: intermediate and final reports answer 503 |
| `REPORT_TIME_ZONE` | `Europe/Berlin` | IANA time zone the times of intermediate and final reports are shown in |
| `AMQP_URL` | – | RabbitMQ `amqp://user:pass@host:5672/vhost` (or `amqps://`) sharing [back-channel logouts](authentication.md#back-channel-logout) and [disabled users](authentication.md#disabled-users) with the other services, and carrying service discovery. Empty: logouts this service receives apply here only, and the other services keep the tokens of disabled users |
| `AMQP_LOGOUT_EXCHANGE` | `oidc.logout` | Fanout exchange all services publish their logouts to; the same everywhere |
| `AMQP_LOGOUT_QUEUE` | `oidc.logout.api` | This service's durable queue on the exchange, shared by its instances |
| `OIDC_LOGOUT_RETENTION` | `48h` | How long a logout is remembered; at least 5 minutes longer than `OIDC_MAX_TOKEN_LIFETIME` and the API's `OFFLINE_PASS_TTL`, which the server checks |
| `REDIS_URL` | required | `redis://[user:pass@]host:port[/db]` or `rediss://…`. Coordinates the instances, see [High availability](../operations/high-availability.md). Not used by a [cache](../operations/caches.md) |
| `REDIS_KEY_PREFIX` | `tmd-api:` | Prefix of every Redis key, so clusters can share one Redis |
| `INSTANCE_ID` | host name + random suffix | Name of this instance in the cluster (logs, `GET /api/v1/cluster`) |
| `LEASE_TTL` | `15s` | Time until another instance takes over a cluster job (LDAP sync; the due task scanner on the workers) from an instance that died. At least `3s` |
| `SHUTDOWN_DRAIN_DELAY` | `5s` | How long a stopping instance answers `GET /ready` with 503 while still serving, before it closes its listener |
| `TRUSTED_PROXIES` | – | Comma-separated IPs/CIDRs of load balancers whose `X-Forwarded-For` sets the client address and whose `PROXY_AUTH_HEADER` is accepted; empty trusts none |
| `METRICS_ADDR` | – | Internal address (e.g. `:9090`) serving Prometheus `/metrics` and `/debug/pprof/`; empty turns it off. Never expose it publicly |
| `RATE_LIMIT_WRITES_PER_MINUTE` | `300` | Requests changing state per caller (principal, or client address) and instance, bursts of a fifth. `0` disables |
| `RATE_LIMIT_EXPENSIVE_PER_MINUTE` | `30` | Additional limit for uploads, PDF exports and downloads and the mission search, bursts of a third. `0` disables |
| `RATE_LIMIT_AUTH_FAILURES_PER_MINUTE` | `60` | Different credentials of one client address (an IPv6 /64) that may be rejected in a minute, per instance, before it gets 429. Credentials accepted within the last hour still work. Behind a reverse proxy it needs `TRUSTED_PROXIES`. `0` disables |
| `MAX_EVENT_STREAMS_PER_USER` | `10` | Open `/api/v1/events` streams per principal and instance; more are closed with code 4429. `0` disables |
| `HTTP_REQUEST_TIMEOUT` | `30s` | Deadline for reading the body and writing the response of the JSON routes |
| `HTTP_TRANSFER_TIMEOUT` | `10m` | Deadline for routes uploading or downloading files (log entries with files, log file contents, signed reports, report PDFs) |
| `HTTP_EXPORT_TIMEOUT` | `2m` | Deadline for routes rendering a PDF with Gotenberg (intermediate reports, template previews, creating reports) |
| `HTTP_SHUTDOWN_TIMEOUT` | `15s` | How long the graceful shutdown waits for in-flight requests after draining |

## Worker

The workflow worker (`cmd/api-worker`) reads `DATABASE_URL`, `REDIS_URL`, `REDIS_KEY_PREFIX`, `INSTANCE_ID`, `LEASE_TTL`, `METRICS_ADDR`, `LOG_LEVEL`, `LOG_FORMAT`, `UNITS_URL`/`UNITS_TOKEN`/`UNITS_ALLOW_HTTP` and the `TASK_WEBHOOK_*` settings like the API, and:

| Variable | Default | Description |
|---|---|---|
| `WORKER_HTTP_ADDR` | `:8081` | Address serving `GET /health` (200 while the database answers); `api-worker healthcheck` probes it |
| `WORKER_CONCURRENCY` | `4` | Inbox rows one worker handles at the same time |
| `WORKER_CLAIM_TTL` | `60s` | How long a claim of a row outlives a worker that stopped renewing it: the time until another worker takes the row over. At least `3s` |
| `WORKER_STALE_INTERVAL` | `30s` | How often a worker scans for rows not handed to it |
| `WORKER_STALE_AGE` | `30s` | How old a row must be before the scan takes it, so rows just handed over are left to their worker |
| `WORKER_FAILED_RETENTION` | `168h` | How long a failed row is kept for inspection |
