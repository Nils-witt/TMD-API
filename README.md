# Universal Go API

A small Go API built with gin and organized as clean architecture. It accepts OAuth 2.0 access tokens that an [Authentik](https://goauthentik.io) provider issued to a single-page app (SPA). It also accepts client certificates verified by an mTLS-terminating reverse proxy. Every caller must exist in an LDAP directory (the Authentik LDAP outpost), and those users are mirrored into PostgreSQL.

| Path | Purpose |
|---|---|
| `/api/...` | API endpoints (`GET /api/health` is public; `GET /api/v1/whoami` needs a token; the admin endpoints `GET /api/v1/users`, `/api/v1/users/{id}`, `/api/v1/groups`, `/api/v1/groups/{id}/members` and `/api/v1/audit-log` also need membership in `ADMIN_GROUP`. Every `{id}` is the entity's UUID) |
| `/auth/...` | Auth helpers for the SPA: `GET /auth/config` (public OIDC client settings) and `GET /auth/me` (claims of the validated token) |
| `/docs/` | Swagger UI, with the spec at `/docs/openapi.yaml`. "Authorize" logs in through Authentik using PKCE |

## How auth works

The SPA runs the authorization code + PKCE flow against Authentik itself. It can read the settings it needs from `/auth/config`, then sends `Authorization: Bearer <access_token>` to the API.

The API validates each token locally and never stores tokens or sessions. On startup it fetches the provider's OIDC discovery document. The JWKS signing keys are cached and rotated automatically. A token is accepted only if:

- its signature uses an asymmetric algorithm (RS*/ES*/PS*/EdDSA); HS* and `none` are rejected,
- `iss` equals `OIDC_ISSUER`,
- `aud` contains `OIDC_AUDIENCE` (defaults to `OIDC_CLIENT_ID`),
- `exp` and `nbf` are valid.

The token's `preferred_username` must also belong to a known, enabled LDAP user (see [Users and LDAP](#users-and-ldap)). Otherwise the request gets 401.

Errors are returned as RFC 9457 `application/problem+json`. A 401 for a bad token also sets `WWW-Authenticate: Bearer error="invalid_token"`. If the database or LDAP cannot be reached, the API answers 503.

### Client certificates via a reverse proxy

When `PROXY_AUTH_HEADER` is set (e.g. `X-SSL-Client-DN`), a reverse proxy that terminates mTLS can forward the verified client certificate's subject DN in that header, in RFC 4514 form such as `CN=alice,O=Example,C=DE`.

- The first `CN` of the DN is the username. It is matched case-insensitively against the LDAP username.
- When the header is present it **takes precedence** over `Authorization`. If the DN is invalid or the user is unknown or disabled, the request gets 401, and the Bearer token is **not** tried as a fallback.
- The principal's profile and groups come from the stored LDAP user. `expires_at` is absent, and `/auth/me` returns empty `claims`.

> **Security:** the API does not check where the header came from. It must be reachable **only** through the proxy, and the proxy must **overwrite** the header on every request so that clients cannot set it themselves.

nginx example:

```nginx
ssl_verify_client on;
ssl_client_certificate /etc/nginx/client-ca.pem;

location / {
    proxy_set_header X-SSL-Client-DN $ssl_client_s_dn;  # always overwritten
    proxy_pass http://api:8080;
}
```

## Users and LDAP

Users live in the PostgreSQL table `users`. Migrations run automatically at startup. The table is filled **only from LDAP**, never from token claims:

1. **First login.** If the username (Bearer: `preferred_username`; proxy: certificate CN) is not in the DB yet, the API searches LDAP for `(&LDAP_USER_FILTER(LDAP_USERNAME_ATTR=<name>))` below `LDAP_BASE_DN`. A match is stored. No match → 401.
2. **Right after startup, then every `LDAP_SYNC_INTERVAL`.** Each stored user is looked up again by `LDAP_ID_ATTR` (default `entryUUID`), and its username, `mail`, `displayName` and groups are updated. A user that no longer exists in LDAP is marked **disabled** and gets 401 until it shows up in LDAP again.

Usernames are always stored and compared **lowercase**: the certificate CN, `preferred_username` and the LDAP value are all lowercased first, and a DB constraint enforces this. Groups are stored as their own entity (`groups` table, linked through `user_groups`): each `memberOf` DN becomes a group whose ID is the canonical lowercase DN and whose name is its `CN`. A user's memberships are replaced on every login import and sync. Group names (not IDs) are what appears in `Principal.Groups` and what `RequireGroup` matches. Users are matched to LDAP entries by their LDAP ID (`directory_id`), and groups by their DN, so renames are picked up by the sync. If a username moves to a different LDAP entry, the newer entry takes it over.

## Entities and audit log

Every entity table (currently `users` and `groups`) has a UUIDv7 primary key, `created_by`/`updated_by` (usernames), `created_at`/`updated_at` and a soft-delete `deleted_at`. Deleted rows are hidden from every lookup, so the API answers 404 for them. The API renders timestamps as RFC 3339 in UTC with milliseconds.

Database triggers (migration `00003`) maintain the metadata columns and write every change to `audit_log`: the actor, the time, the entity, the action (`create`/`update`/`delete`, where setting `deleted_at` counts as `delete`) and the old and new value of each changed field. Writes that change nothing leave no trace, so the periodic sync does not flood the log. Every write transaction must name its actor with `SELECT set_config('app.actor', '<username>', true)`. Otherwise the database rejects the write. In Go, repositories do this through `writeTx`, which takes the actor from `domain.WithActor`. The auth middleware sets the actor to the caller's username, a login import uses the user logging in, and the LDAP sync uses `system`. To audit a new table, add `CREATE TRIGGER <t>_meta BEFORE INSERT OR UPDATE … EXECUTE FUNCTION entity_meta()` and `CREATE TRIGGER <t>_audit AFTER INSERT OR UPDATE OR DELETE … EXECUTE FUNCTION audit_row_change()`.

`GET /api/v1/audit-log` lists entries newest first. It filters on `entity_type`, `entity_id` and `actor`, and pages with `before` (the `next_before` of the previous page) and `limit` (default 50, max 200).

Authentik setup: create an **LDAP Provider** plus outpost, and a service account with permission to search the directory. Its DN looks like `cn=<svc>,ou=users,dc=ldap,dc=goauthentik,dc=io`. Then set `LDAP_BIND_DN`/`LDAP_BIND_PASSWORD` and `LDAP_BASE_DN` (e.g. `dc=ldap,dc=goauthentik,dc=io`). Check that the attribute defaults match your outpost.

## Authentik setup

1. Create an **OAuth2/OpenID Provider** with these settings:
   - **Client type:** `Public` (the SPA cannot keep a secret).
   - **Redirect URIs:** your SPA's callback URL(s), plus `http(s)://<api-host>/docs/oauth2-redirect.html` for Swagger UI.
   - **Signing Key:** select a certificate. Without one, Authentik signs with HS256 using the client secret, and this API rejects those tokens.
   - **Scopes:** `openid`, `profile`, `email`. The default `profile` mapping includes `groups`.
2. Create an **Application** that uses this provider.
3. Copy the provider's **OpenID Configuration Issuer** (e.g. `https://auth.example.com/application/o/<slug>/`) into `OIDC_ISSUER` and the **Client ID** into `OIDC_CLIENT_ID`.

## Configuration

Values come from environment variables. A `.env` file in the working directory is loaded if it exists, and real environment variables take precedence over it. See [`.env.example`](.env.example).

| Variable | Default | Description |
|---|---|---|
| `HTTP_ADDR` | `:8080` | Listen address |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `OIDC_ISSUER` | — (required) | Authentik provider issuer URL |
| `OIDC_CLIENT_ID` | — (required) | SPA client ID |
| `OIDC_AUDIENCE` | `OIDC_CLIENT_ID` | Required `aud` value |
| `OIDC_SCOPES` | `openid profile email` | Space-separated scopes for Swagger UI and `/auth/config` |
| `OIDC_GROUPS_CLAIM` | `groups` | Claim mapped to `Principal.Groups` |
| `CORS_ALLOWED_ORIGINS` | empty (CORS off) | Comma-separated SPA origins. Credentials are allowed for them, so a browser can present a client certificate cross-origin |
| `DATABASE_URL` | — (required) | PostgreSQL connection string |
| `PROXY_AUTH_HEADER` | empty (off) | Header carrying the client certificate subject DN from the reverse proxy |
| `LDAP_URL` | — (required) | `ldap://host:389` or `ldaps://host:636` |
| `LDAP_STARTTLS` | `false` | Upgrade an `ldap://` connection with StartTLS |
| `LDAP_TLS_INSECURE_SKIP_VERIFY` | `false` | Accept untrusted/self-signed LDAP server certificates (`ldaps://` and StartTLS). Insecure; test setups only |
| `LDAP_CA_CERT_FILE` | — | PEM file with CA certificate(s) trusted for the LDAP server in addition to the system roots (e.g. a private CA). Mount it into the container |
| `LDAP_BIND_DN` | — (required) | Service account DN |
| `LDAP_BIND_PASSWORD` | — (required) | Service account password |
| `LDAP_BASE_DN` | — (required) | Search base |
| `LDAP_USER_FILTER` | `(objectClass=user)` | Filter that selects user entries |
| `LDAP_ID_ATTR` | `entryUUID` | Stable unique user ID attribute |
| `LDAP_USERNAME_ATTR` | `cn` | Username attribute (matched against `preferred_username` and the certificate CN) |
| `LDAP_SYNC_INTERVAL` | `15m` | How often stored users are refreshed from LDAP |
| `ADMIN_GROUP` | empty (admin endpoints closed) | Group name whose members may use `/api/v1/users`, `/api/v1/groups` and `/api/v1/audit-log`. Matched against `Principal.Groups` (token `groups` claim, or LDAP groups for certificate callers). Empty = 403 for everyone |

## Development

```sh
cp .env.example .env   # then fill in OIDC_*, DATABASE_URL and LDAP_*
docker run -d --name pg -e POSTGRES_USER=app -e POSTGRES_PASSWORD=app -p 5432:5432 postgres:17-alpine
make run               # go run ./cmd/server
make test              # tests with -race (PostgreSQL tests need Docker, skipped otherwise)
make lint              # golangci-lint v2
make vuln              # govulncheck
make docker            # build container image
docker compose up --build  # API + PostgreSQL (reads OIDC_*/LDAP_* from .env)
make swagger-ui        # re-vendor the pinned swagger-ui-dist release
make hooks             # enable the git pre-commit hook (once per clone)
```

### Pre-commit hook

`make hooks` points git at the versioned hooks in [`.githooks/`](.githooks/pre-commit). On every commit the hook checks the staged files:

| Check | What it does |
|---|---|
| Hygiene | trailing whitespace and conflict markers, missing final newline, files over 1 MiB (the vendored Swagger UI is exempt), YAML syntax (`tools/yamlcheck`) |
| Secrets | rejects `.env*` (except `.env.example`) and key files. Uses [gitleaks](https://github.com/gitleaks/gitleaks) if installed, otherwise built-in patterns (private keys, AWS/GitHub/Slack tokens, JWTs) |
| Go (only when Go files changed) | `go mod tidy -diff`, `golangci-lint fmt --diff`, `golangci-lint run`, `go test -short ./...` |

Run the checks without committing via `make precommit`, and skip them once with `git commit --no-verify`. The Go checks run against the working tree, so unstaged edits in partially staged files are included.

## Layout

```
cmd/server/                     entrypoint: config, manual wiring, graceful shutdown
internal/config/                env + .env loading
internal/domain/                Principal, User, domain errors (no dependencies)
internal/dn/                    RFC 4514 DN parsing (first CN)
internal/usecase/               use cases (AuthService, UserSync, AuditService) + ports
internal/infrastructure/oidc/   TokenVerifier implementation (go-oidc, JWKS)
internal/infrastructure/ldap/   UserDirectory implementation (go-ldap)
internal/infrastructure/postgres/ UserRepository (pgx) + goose migrations
internal/delivery/http/         gin router, middleware, handlers, problem details
internal/delivery/http/docs/    OpenAPI template + embedded Swagger UI
```

Dependencies point inward: `delivery → usecase → domain`, and `infrastructure` implements the `usecase` ports. Everything is wired in `cmd/server/main.go`.

To require a group on a route, use `middleware.RequireGroup("name")` after `middleware.Authenticate`.
