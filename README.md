# Universal Go API

A small Go API built with gin and organized as clean architecture. It accepts OAuth 2.0 access tokens that an [Authentik](https://goauthentik.io) provider issued to a single-page app (SPA). It also accepts client certificates verified by an mTLS-terminating reverse proxy. Every caller must exist in an LDAP directory (the Authentik LDAP outpost), and those users are mirrored into PostgreSQL.

| Path | Purpose |
|---|---|
| `/api/...` | API endpoints (`GET /health`, `GET /ready` and `GET /api/status` are public; `GET /api/v1/whoami` needs a token; `GET /api/v1/users` and `/api/v1/users/{id}` need only a token; `/api/v1/groups` and `/api/v1/groups/{id}/members` show callers only the groups they are a member of (others answer 404), the admin group every group; the audit log needs `audit.view`; managing user functions and granting permissions need membership in `ADMIN_GROUP`. See [Permissions and sessions](#permissions-and-sessions). The mission endpoints are described under [Missions](#missions), intermediate and final reports under [Reports](#reports). Every `{id}` is the entity's UUID) |
| `/auth/...` | Auth helpers for the SPA: `GET /auth/config` (public OIDC client settings) and `GET /auth/me` (claims of the validated token) |
| `/docs/openapi.yaml` | The OpenAPI spec (`/docs` and `/docs/` redirect to it). Open it in any OpenAPI viewer |

It is the backend of Universam ([TMD-SPA](https://github.com/Nils-witt/TMD-SPA)) and part of the TMD stack. To run it behind a reverse proxy (TLS, forwarded headers, WebSockets, body sizes, rate limiting, mTLS), see [docs/REVERSE-PROXY.md](docs/REVERSE-PROXY.md).

## Features

- **Missions** with a status lifecycle, tags, types and scopes, a [mission search](#missions) over every field, and an immutable **logbook** with file attachments that can only be revoked.
- **Tasks**, also created and executed by **workflows** (webhooks, run by the separate worker).
- **Patients** and **UHS** (Unfallhilfsstellen): patient stays, arrivals, check-outs and transport requests; patient data is never deleted.
- **Reports**: intermediate and final mission reports rendered from Jinja-like export templates to PDF (via Gotenberg), shared with users and groups, and signed PDFs uploaded back.
- **Messages**: an in-application chat between user functions, with priorities, tags, transmission ways and acknowledgements.
- **Units**: the FMS statuses, positions and status requests of the units of a [units server](https://github.com/Nils-witt/TMD-Units), and the assignment of units to missions and scopes.
- **Permissions and sessions**: personal and functional permissions, user functions picked per session and mission scope, an admin group.
- **Users from LDAP**: every caller must exist in LDAP; users and groups are mirrored into PostgreSQL and resynced periodically.
- **Auth**: Authentik access tokens, client certificates through an mTLS proxy, static API and MCP tokens (tmd-kit); OIDC back-channel logout shared with the other services over RabbitMQ.
- **Audit log** of every change, **optimistic concurrency** with ETags, and **live change events** over a WebSocket (`/api/v1/events`).
- **MCP server** (`/api/v1/mcp`) with read-only tools for AI agents.
- **High availability**: any number of equal instances on one PostgreSQL, coordinated through Redis.
- **Service discovery** over RabbitMQ, Prometheus **metrics** and pprof.

## Dependencies

| Dependency | Required | Used for |
|---|---|---|
| PostgreSQL (with `pg_trgm`, a trusted extension) | yes | All data; change events via `LISTEN/NOTIFY` |
| Redis | yes | Cluster coordination: leases, instance registry, the worker inbox |
| OpenID Connect provider (Authentik) | yes | Access tokens of the SPA, back-channel logout |
| LDAP (the Authentik LDAP outpost) | yes | Users and their groups |
| [Gotenberg](https://gotenberg.dev) 8 or 9 | no | PDF reports; without it reports answer 503 |
| RabbitMQ | no | Shared back-channel logouts and service discovery |
| [TMD-Units](https://github.com/Nils-witt/TMD-Units) | no | Unit FMS statuses and positions; found by service discovery or `UNITS_URL` |
| Shared storage for `BLOB_DIR` | with more than one instance | Log files and report PDFs |

The packages every TMD service shares come from [tmd-kit](https://github.com/Nils-witt/TMD-Kit) (`nilswitt.dev/tmd-kit`): build info, logging, the health endpoints, OIDC token verification, back-channel logouts and service discovery.

The SPA ([TMD-SPA](https://github.com/Nils-witt/TMD-SPA)) calls this API. It also calls [TMD-Address](https://github.com/Nils-witt/TMD-Address) and [TMD-Tiles](https://github.com/Nils-witt/TMD-Tiles) directly, not through the API (see [Address suggestions](#address-suggestions)).


## How auth works

The SPA runs the authorization code + PKCE flow against Authentik itself. It can read the settings it needs from `/auth/config`, then sends `Authorization: Bearer <access_token>` to the API.

The API validates each token locally and never stores tokens or sessions. On startup it fetches the provider's OIDC discovery document. The JWKS signing keys are cached and rotated automatically. A token is accepted only if:

- its signature uses an asymmetric algorithm (RS*/ES*/PS*/EdDSA); HS* and `none` are rejected,
- `iss` equals `OIDC_ISSUER` or one of the extra issuers below, and the signature checks out against that issuer's own keys,
- `aud` contains `OIDC_AUDIENCE` (defaults to `OIDC_CLIENT_ID`), except for read-only issuers,
- `exp` and `nbf` are valid.

The token's `preferred_username` must also belong to a known, enabled LDAP user (see [Users and LDAP](#users-and-ldap)). Otherwise the request gets 401.

Authentik gives every application its own issuer, so other applications' tokens are told apart by issuer (tmd-kit `oidcauth`, as in every TMD service):

- **Trusted issuers** (`OIDC_TRUSTED_ISSUERS`): their tokens, issued for `OIDC_AUDIENCE`, get full access, like the SPA's.
- **Read-only issuers** (`OIDC_READONLY_ISSUERS`): their tokens are accepted whatever their audience, but only for GET requests. Every other request, including starting or ending a session, and the token routes answer 403. Such a caller reads with its user's personal permissions only: a session (`X-Session-ID`, the event stream's `session`) is ignored, so it never gets a user function's permissions. `/api/v1/whoami` marks it `"read_only": true`.

An issuer listed twice, or as both trusted and read-only, stops the API at startup.

### Back-channel logout

When a user signs out at Authentik, Authentik calls `POST /auth/backchannel-logout` with a signed logout token ([OpenID Connect Back-Channel Logout 1.0](https://openid.net/specs/openid-connect-backchannel-1_0.html)). The API then:

- refuses the user's access tokens issued before the logout with 401 (by `sub`; a logout naming a provider session `sid` only that session's tokens, and tokens without a `sid`),
- ends the user's sessions started before it (`session-ended`, reason `logout`),
- closes their open event streams with 4401 at the next ping (within 30 s).

Logouts are stored in `provider_logouts` for `OIDC_LOGOUT_RETENTION`, so they survive restarts, and every instance loads the ones the others stored within 5 s.

With `AMQP_URL` set, the API also shares logouts with the tile server and address-serv over RabbitMQ. It publishes each logout it receives to the fanout exchange `AMQP_LOGOUT_EXCHANGE` (`oidc.logout`) and applies the ones the other services publish from its own durable queue `AMQP_LOGOUT_QUEUE` (`oidc.logout.api`), which its instances share. A user who signs out of any one application is then signed out of all of them. `provider_logouts` is also the outbox: a logout received while RabbitMQ is down is published once it is back, and the queue keeps the logouts published while the API is down. The message is JSON:

```json
{"schema_version": 1, "id": "<sha256(iss \0 jti)>", "issuer": "https://auth.example.com/application/o/app/", "subject": "<sub>", "sid": "<sid>", "issued_at": "2026-11-22T10:00:00Z", "origin": "api"}
```

`subject` or `sid` may be missing. New fields may be added; anything else needs a new `schema_version`, and consumers drop versions they do not know. Subjects are matched across issuers, as Authentik gives a user the same `sub` in every application.

Errors are returned as RFC 9457 `application/problem+json`. A 401 for a bad token also sets `WWW-Authenticate: Bearer error="invalid_token"`. If the database or LDAP cannot be reached, the API answers 503.

### Static API and MCP tokens

Users issue long-lived tokens for scripts and for MCP clients such as Claude Desktop, which cannot run the Authentik login themselves. They are tmd-kit's `tokens`, the same in every TMD service; only the API's prefix differs.

- **API tokens** (`Authorization: Bearer tmd_api_api_…`) act as their owner on every route except `POST /api/v1/mcp` and the token routes, exactly as a client certificate login of that user would: personal permissions, and a user function through a session (`X-Session-ID`).
- **MCP tokens** (`Authorization: Bearer tmd_api_mcp_…`, only with `MCP_ENABLED=true`) are accepted on `POST /api/v1/mcp` **only**; every other route answers 401. A token's scopes are grantable permissions (such as `missions.history.search`) and at most one user function it works as, `function:{id}@{scope}` with a mission scope's ID or `global` (never the admin's All permissions). On every request it gets the owner's *current* permissions intersected with its scopes, so losing a group grant takes the permission away from the token as well, and a function the owner may no longer choose ends its requests with 403 (`session-ended`, reason `function_revoked`).
- **Other prefixes**: any other `tmd_…` token, such as another service's, answers 401. The old `ugmcp_` tokens stopped working with the move to tmd-kit, and their tables were dropped: issue new ones.
- **Identity**: a token's owner is the user's directory ID (the LDAP `entryUUID`). Each request loads that user from the database: they must still be a known, enabled user, and their groups come from the stored LDAP user.
- **Managing tokens**: `GET/POST /api/tokens`, `DELETE /api/tokens/{id}`, `GET/POST /api/mcp-tokens`, `DELETE /api/mcp-tokens/{id}` and `GET /api/mcp-tokens/scopes`, for the caller's own tokens. They need a sign-in with Authentik with full access, not a token, a read-only issuer or a client certificate, so a leaked token can't mint more. Authentik must send the LDAP `entryUUID` as `sub` (the API's users are keyed by it): a sign-in whose `sub` is not the caller's directory ID gets 403, as its tokens would act as nobody. The API has no service accounts, so `/api/service-accounts/{name}/tokens` answers 404, and nobody manages other users' tokens.
- **Secret**: returned once, by POST. Only its SHA-256 hash is stored, in tmd-kit's `api_tokens` and `mcp_tokens` (migrated by the API at startup, with goose version table `tmd_kit_tokens_goose_db_version`). Tokens are not in the audit log.
- **Changes**: tokens are immutable. To change one, revoke it and issue a new one. An optional `expires_at` (null = never) ends it on its own.

Example Claude Desktop / Claude Code config:

```json
{ "mcpServers": { "tmd-api": {
    "type": "http", "url": "https://api.example.com/api/v1/mcp",
    "headers": { "Authorization": "Bearer tmd_api_mcp_…" } } } }
```

### Disabled users

When the LDAP sync disables a user, it records a `user.disabled` event in the same transaction (table `disabled_user_events`, the outbox). The instance running the sync then revokes the user's static API and MCP tokens and, with `AMQP_URL`, publishes the event on the fanout exchange `tmd.users` (tmd-kit `userbus`), where the tile server, address-serv and the units server revoke theirs. The event stays in the outbox until both are done, retried every 15 s, so a RabbitMQ outage or a restart only delays it. The message is JSON, with the user's directory ID (the `sub` the tokens belong to):

```json
{"type": "user.disabled", "sub": "<entryUUID>", "at": "2026-12-08T12:00:00Z"}
```

In the API, a disabled user's tokens stop working at once anyway, as every request checks the owner; revoking keeps them dead should the user come back. The other services don't check the owner per request, so they rely on the event. A user who comes back before the event is delivered loses the tokens issued in between, too.

### Client certificates via a reverse proxy

When `PROXY_AUTH_HEADER` is set (e.g. `X-SSL-Client-DN`), a reverse proxy that terminates mTLS can forward the verified client certificate's subject DN in that header, in RFC 4514 form such as `CN=alice,O=Example,C=DE`.

- The first `CN` of the DN is the username. It is matched case-insensitively against the LDAP username.
- When the header is present it **takes precedence** over `Authorization`. If the DN is invalid or the user is unknown or disabled, the request gets 401, and the Bearer token is **not** tried as a fallback.
- The principal's profile and groups come from the stored LDAP user. `expires_at` is absent, and `/auth/me` returns empty `claims`.

> **Security:** the header is only accepted when the request's direct peer is listed in `TRUSTED_PROXIES`, and the server refuses to start when `PROXY_AUTH_HEADER` is set without `TRUSTED_PROXIES`. A header from any other peer is ignored (and logged), so the Bearer token is used instead. The proxy must still **overwrite** the header on every request so that clients cannot pass their own value through it. See [docs/REVERSE-PROXY.md](docs/REVERSE-PROXY.md).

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
2. **Right after startup, then every `LDAP_SYNC_INTERVAL`.** Each stored user is looked up again by `LDAP_ID_ATTR` (default `entryUUID`), and its username, `mail`, `displayName` and groups are updated. A user that no longer exists in LDAP is marked **disabled** and gets 401 until it shows up in LDAP again. Their [static tokens](#static-api-and-mcp-tokens) are revoked for good, in the API and, over RabbitMQ, in the other services (see [Disabled users](#disabled-users)).

Usernames are always stored and compared **lowercase**: the certificate CN, `preferred_username` and the LDAP value are all lowercased first, and a DB constraint enforces this. Groups are stored as their own entity (`groups` table, linked through `user_groups`): each `memberOf` DN becomes a group whose ID is the canonical lowercase DN and whose name is its `CN`. A user's memberships are replaced on every login import and sync. Group names (not IDs) are what appears in `Principal.Groups` and what `RequireGroup` matches. Users are matched to LDAP entries by their LDAP ID (`directory_id`), and groups by their DN, so renames are picked up by the sync. If a username moves to a different LDAP entry, the newer entry takes it over.

## Entities and audit log

Every entity table (`users`, `groups` and the [mission](#missions) tables) has a UUIDv7 primary key, `created_by`/`updated_by` (usernames), `created_at`/`updated_at` and a soft-delete `deleted_at`. Deleted rows are hidden from every lookup, so the API answers 404 for them. The API renders timestamps as RFC 3339 in UTC with milliseconds.

Database triggers (migration `00003`) maintain the metadata columns and write every change to `audit_log`: the actor, the time, the entity, the action (`create`/`update`/`delete`, where setting `deleted_at` counts as `delete`; Go code adds `intermediate_report` entries of missions, see [Reports](#reports)) and the old and new value of each changed field. Writes that change nothing leave no trace, so the periodic sync does not flood the log. Every write transaction must name its actor with `SELECT set_config('app.actor', '<username>', true)`. Otherwise the database rejects the write. In Go, repositories do this through `writeTx`, which takes the actor from `domain.WithActor`. The auth middleware sets the actor to the caller's username, a login import uses the user logging in, and the LDAP sync uses `system`. To audit a new table, add `CREATE TRIGGER <t>_meta BEFORE INSERT OR UPDATE … EXECUTE FUNCTION entity_meta()` and `CREATE TRIGGER <t>_audit AFTER INSERT OR UPDATE OR DELETE … EXECUTE FUNCTION audit_row_change()`.

**Optimistic concurrency.** Responses carrying one entity send its version as a strong `ETag` (its `updated_at`, quoted). `PUT`, `PATCH` and `DELETE` on an entity accept it back in `If-Match`. If the entity was changed in the meantime, the request fails with `412 Precondition Failed` instead of overwriting the other change. Without `If-Match` (or with `*`) writes stay unconditional. The check runs in the `entity_meta` trigger (migration `00022`): `writeTx` hands the precondition from `domain.WithPrecondition` to it as `app.if_match`.

`GET /api/v1/audit-log` lists entries newest first. It filters on `entity_type`, `entity_id` and `actor`, and pages with `before` (the `next_before` of the previous page) and `limit` (default 50, max 200).

Authentik setup: create an **LDAP Provider** plus outpost, and a service account with permission to search the directory. Its DN looks like `cn=<svc>,ou=users,dc=ldap,dc=goauthentik,dc=io`. Then set `LDAP_BIND_DN`/`LDAP_BIND_PASSWORD` and `LDAP_BASE_DN` (e.g. `dc=ldap,dc=goauthentik,dc=io`). Check that the attribute defaults match your outpost.


## Permissions and sessions

Permissions are **personal** or **functional** (catalog: `GET /api/v1/permissions`, with each one's `kind`, `implies` and `requires`):

- Personal permissions (workflows, catalogs, scopes, maps, export templates, layouts, audit log, backups, cluster, sessions, UHS (`uhs.manage`), and the historic `missions.history.*` / `patients.history.view`) are granted to users (`PUT /api/v1/users/{id}/permissions`) or groups (`PUT /api/v1/groups/{id}/permissions`) and always apply. The historic ones take effect only while the session's function grants the area's view permission.
- Functional permissions (`missions.*` with the logbook, tasks, mission units and reports, `patients.*`, `units.*`, `messages.*`) are held only through a **user function** (`/api/v1/user-functions`), which groups may choose. A function also names the frontend views its sessions may use (desktop, responsive) and the pages of the responsive view (missions, archive, map, reports, messages; `PUT /api/v1/user-functions/{id}/views`), reported by whoami as `views`; they only steer the frontend.
- UHS (Unfallhilfsstellen, `/api/v1/uhs`) are places patients are cared for, each in one mission scope, changed with `uhs.manage`. A patient is in at most one UHS at a time (`PUT`/`DELETE /api/v1/patients/{id}/uhs`); every stay is kept (`GET …/uhs-history`). A patient assigned there is inbound (`uhs.arrived_at` null) until the UHS marks its arrival (`POST …/uhs/arrival`, kept as the stay's `arrived_at` / `arrived_by`); a walk-in arrives with its stay. An arrived patient that leaves is checked out (`POST …/uhs/checkout`, kept as the stay's `checked_out_by`); removing (`DELETE …/uhs` with a reason) is for one assigned in error or that never came. A patient needs a mission or a stay (a walk-in). Every UHS has its own user function, created, renamed and deleted with it: `patients.view`/`patients.edit` and `messages.view`/`messages.send` only, the responsive view with the page `uhs`, and its sessions work in the UHS's scope and see only the patients currently in it (they may create walk-ins there, edit them, check them out and remove them from the UHS). Deactivating an UHS ends its function's sessions.
- Transport requests: an UHS function's session asks for an arrived patient in its UHS to be transported (`POST /api/v1/patients/{id}/transport` with a `mission_type` whose `transport_request` is set). This creates an open mission of the type (`occurred_event` its name, tags `transport` and the UHS's name, at the UHS's address (`address_*` of the UHS) and in its scope), links the patient, logs "Transport requested by UHS <name>" and records the request (`transport_requests`). A patient has at most one open request (its mission neither done nor closed). The UHS sees the newest request (`GET …/transport`, a reduced view of the mission) and fills in the destination (`PATCH /api/v1/missions/{id}/destination`, If-Match the mission's `updated_at`), while the patient is in its UHS; it needs no mission permissions.
- Messages (`/api/v1/messages`, migration `00037`): the in-application chat of the session's scope, off until the admin turns it on (`chat_enabled` of a scope, `global_chat_enabled` of `/api/v1/message-settings` for Global; sending elsewhere answers 403 with the problem type `urn:universam:problem:chat-disabled`). A message goes from the session's function to one or more To and any CC functions that have `can_receive_messages` (`GET /api/v1/message-receivers`), never `all`; functions with `always_cc` are added as CC. It has a priority 1-4 (labels in the settings), a text, tags (`/api/v1/message-tags`: global ones by the admin group, the scope's by its sessions) and optionally a transmission way (`/api/v1/transmission-ways`, migration `00039`: a catalog changed by the admin group, seeded with Tetra, Email and Melder) and an origin (free text, ≤ 200, migration `00040`). Only the tags change (`PATCH`); each To function acknowledges once (`POST …/{id}/acknowledge`). `messages.view` reads what the function sent or receives (`box=inbox|sent`), `messages.send` writes (needs view), `messages.view_all` reads the scope's (`box=all`). The event stream announces the types only.
- Patients, their mission links and their UHS stays are never deleted from the database (a trigger refuses `DELETE`): `DELETE /api/v1/patients/{id}`, `DELETE …/missions/{mission}` and `DELETE …/uhs` take a required `{"reason"}` body (at most 500 characters) and soft-delete the patient or link (`deleted_reason`) or end the stay (`release_reason`, shown in `uhs-history`).

After signing in, a user starts a **session** (`POST /api/v1/sessions` with a function from `GET /api/v1/me/functions` and a mission scope, null for Global) and sends its ID in `X-Session-ID`. Functional permissions apply only to the data of the session's scope; other data answers 404. A user without a function cannot sign in. Sessions end at Log Out, after `SESSION_IDLE_TIMEOUT`, when switched (`PATCH /api/v1/sessions/current`), when ended by someone with `sessions.manage`, or when the user may no longer choose the function. Every change records the session's function and scope next to the user (entity columns `created_function*`, `updated_function*`, … and the audit log). Members of `ADMIN_GROUP` hold every personal permission and may work as the implicit All permissions function (`all`).

## Missions

The entities of `entities.md` live in migration `00004`. Each table is named after its entity in plural form (`missions`, `mission_type_groups`, `mission_types`, `logbook_types`, `file_types`, `scopes` (migration `00020`), `log_entries`, `log_files`, `tasks`). Using them needs the functional `missions.*` permissions of a session and is limited to the session's scope. Changes to the catalogs need `catalogs.manage` (`scopes.manage` for the mission scopes).

| Resource | Routes |
|---|---|
| Missions | `GET/POST /api/v1/missions` (filters `status`, repeatable `tag`; closed more than 24 h ago only with `historic=true`), `GET /api/v1/missions/search` (every status and age; case-insensitive substring filters `q` (any field), `event`, `street`, `city`, `district`, `object`, `callee` (name or phone), `tag`, `unit` (name, call sign or ID of any unit ever assigned); exact `status`, `type`, `type_group`; `created_from`/`created_to` RFC 3339, to exclusive; `sort` (`created`, `event`, `type`, `location`, `city`, `status`) and `order` (`asc`/`desc`); numbered pages `page`/`page_size` with `total` in the response), `GET/PUT/PATCH/DELETE /api/v1/missions/{id}` |
| Log entries | `GET /api/v1/log-entries?mission=` (`include_revoked`), `POST /api/v1/log-entries`, `GET /api/v1/log-entries/{id}`, `POST /api/v1/log-entries/{id}/revoke` |
| Log files | `GET /api/v1/log-files?mission=` (`entry`, `include_revoked`), `GET /api/v1/log-files/{id}`, `GET /api/v1/log-files/{id}/content`, `POST /api/v1/log-files/{id}/revoke`, `PUT`/`DELETE /api/v1/log-files/{id}/pin` (pin to the mission for every user) |
| Tasks | `GET /api/v1/tasks?mission=`, `POST /api/v1/tasks`, `GET/PUT/PATCH /api/v1/tasks/{id}`, `POST/DELETE /api/v1/tasks/{id}/done`, `POST/DELETE /api/v1/tasks/{id}/archive` |
| Unit scopes | `GET /api/v1/unit-scopes`, `PUT /api/v1/unit-scopes/{unit_id}` (`{"scope": id}`, or `null` for Global: 204) |
| Catalogs | `GET/POST /api/v1/{mission-type-groups,mission-types,logbook-types,file-types,scopes,medical-categories}`, `GET/PUT/PATCH/DELETE …/{id}` (a medical category has an optional `parent_id`; no cycles, and one with subcategories cannot be deleted) |

The rules:

- **Missions** start as `draft`. Once a mission has left `draft` it cannot go back, and only drafts can be deleted. Deleting a mission hides its log entries, files and tasks too. `closed` is final: after that the mission, its log entries and files, and its tasks reject every write with 409. `PATCH` changes tags through `tags_add`/`tags_remove`. A tag in both lists is kept (add wins), so concurrent edits merge. `PUT` replaces the whole tag set.
- **Log entries and files** are immutable, and a database trigger enforces this. They can only be revoked (`{"reason": …}`): that records the reason and the caller, then soft-deletes them. Revoking an entry also revokes its files. Files are attached only when the entry is created, with a `multipart/form-data` body that has an `entry` JSON part and one `files` part per file, matched in order to `entry.files`. Contents are stored once under `BLOB_DIR`, addressed by SHA-256. Revoked items answer 404 but show up in lists with `include_revoked=true`.
- **Unit scopes** (`unit_scopes`, migration `00021`) put the units of the units server into mission scopes, at most one per unit; every caller may change them. A unit without a row, or whose scope was deleted, is in the Global scope and is not listed. With a units server, setting a scope needs a unit it knows (else 404); moving a unit to Global always works.
- **Tasks** are never deleted. Archiving hides them in a client and can be undone. Lists include archived tasks.
- **Catalog** names are unique among active entries, ignoring case (mission types: unique within their group). Deleting an entry is a soft delete. Existing references to it are kept, but new references to deleted entries are rejected with 422.

Lists are newest first and page with `before`/`limit` like the audit log. `PATCH` takes a JSON merge patch. `PUT` needs every writable field and ignores read-only fields, so a `GET` response can be sent back.

## Reports

Migration `00008` adds `export_templates` and `reports` (see `entities.md`), `00009` their shares, `00011` the `intermediate_report` audit action.

| Resource | Routes |
|---|---|
| Export templates | `GET /api/v1/export-templates`, `GET /api/v1/export-templates/{id}`; with `export-templates.manage`: `POST`, `PUT/PATCH/DELETE …/{id}`, `POST /api/v1/export-templates/preview` |
| Intermediate reports | `POST /api/v1/missions/{id}/intermediate-report` (`{"template"}`) |
| Reports | `GET/POST /api/v1/reports` (filters `mission`, `signed`), `GET /api/v1/reports/{id}`, `POST /api/v1/reports/{id}/signed`, `PUT /api/v1/reports/{id}/shares`, `GET /api/v1/reports/{id}/pdf`, `GET /api/v1/reports/{id}/signed-pdf` |

The rules:

- **Export templates** are [pongo2](https://github.com/flosch/pongo2) (Jinja-like) sources for the body of an HTML page; a source must compile to be saved. They cannot load other templates or files, and the page they render into loads nothing but inline styles and `data:` images, so the PDF converter fetches nothing. The migration seeds a "Mission report" template. The variables are listed in `entities.md`; times are shown in `REPORT_TIME_ZONE`.
- **Intermediate reports** render a mission in any status with a template and convert it to PDF with [Gotenberg](https://gotenberg.dev) (`GOTENBERG_URL`). The template sees `is_intermediate` as true, and every page carries a diagonal "INTERMEDIATE REPORT" watermark with the creation time and user. The PDF is not stored; an `intermediate_report` audit entry of the mission (changes `template` and `status`) records that it was made, and a PDF whose entry could not be written is not returned. Without `GOTENBERG_URL`, intermediate and final reports answer 503; a failing conversion answers 502, a template that fails to render 422.
- **Reports** store the PDF of a `done` or `closed` mission (409 otherwise) and the data it was rendered from (without image content). They are never deleted. The admin group sees every report; anyone else only the reports they created, sign as a user, or that are shared with them or one of their groups (others answer 404). The creator or the admin group shares a report with users and groups (`PUT /api/v1/reports/{id}/shares` with `{"users": [user IDs], "groups": [group names]}`), who may read it and its PDFs but not sign it. The report's creator or the admin group uploads the signed PDF once (409 after that), as `multipart/form-data` with a `signing` JSON part (`signatures`: each a `user_id` of an enabled user or an external `name`, and `signed_at`; `note`) and a `file` part. PDFs are stored under `BLOB_DIR`.

## Authentik setup

1. Create an **OAuth2/OpenID Provider** with these settings:
   - **Client type:** `Public` (the SPA cannot keep a secret).
   - **Redirect URIs:** your SPA's callback URL(s).
   - **Signing Key:** select a certificate. Without one, Authentik signs with HS256 using the client secret, and this API rejects those tokens.
   - **Scopes:** `openid`, `profile`, `email`. The default `profile` mapping includes `groups`.
2. Create an **Application** that uses this provider.
3. Set the provider's **Back-Channel Logout URL** to `https://<api-host>/auth/backchannel-logout`.
4. Copy the provider's **OpenID Configuration Issuer** (e.g. `https://auth.example.com/application/o/<slug>/`) into `OIDC_ISSUER` and the **Client ID** into `OIDC_CLIENT_ID`.

## Configuration

Values come from environment variables. A `.env` file in the working directory is loaded if it exists, and real environment variables take precedence over it. See [`.env.example`](.env.example). The settings a reverse proxy has to match (`TRUSTED_PROXIES`, `PROXY_AUTH_HEADER`, `MAX_UPLOAD_BYTES`, the `HTTP_*_TIMEOUT`s and the rate limits) are explained in [docs/REVERSE-PROXY.md](docs/REVERSE-PROXY.md).

| Variable | Default | Description |
|---|---|---|
| `HTTP_ADDR` | `:8080` | Listen address |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `LOG_FORMAT` | `json` | `json` (one object per line, for log collectors) or `text` |
| `OIDC_ISSUER` | — (required) | Authentik provider issuer URL |
| `OIDC_CLIENT_ID` | — (required) | SPA client ID |
| `OIDC_AUDIENCE` | `OIDC_CLIENT_ID` | Required `aud` value |
| `OIDC_SCOPES` | `openid profile email` | Space-separated scopes for the OpenAPI spec and `/auth/config` |
| `OIDC_GROUPS_CLAIM` | `groups` | Claim mapped to `Principal.Groups` |
| `OIDC_TRUSTED_ISSUERS` | — | Comma-separated issuers of other applications whose tokens (for `OIDC_AUDIENCE`) get full access (see [How auth works](#how-auth-works)) |
| `OIDC_READONLY_ISSUERS` | — | Comma-separated issuers whose tokens (any audience) may only make GET requests |
| `OIDC_DISCOVERY_TIMEOUT` | `15s` | Deadline for fetching the discovery documents of the provider and the extra issuers at startup |
| `CORS_ALLOWED_ORIGINS` | empty (CORS off) | Comma-separated SPA origins. Credentials are allowed for them, so a browser can present a client certificate cross-origin |
| `DATABASE_URL` | — (required) | PostgreSQL connection string |
| `PROXY_AUTH_HEADER` | empty (off) | Header carrying the client certificate subject DN from the reverse proxy. Only accepted from `TRUSTED_PROXIES`, which is then required |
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
| `ADMIN_GROUP` | empty (access management closed) | Group name whose members manage user functions and grant permissions, hold every personal permission, may work as the All permissions function, see every group and every report. Matched against `Principal.Groups` (token `groups` claim, or LDAP groups for certificate callers). Empty = 403 for everyone |
| `SESSION_IDLE_TIMEOUT` | `30m` | A session not used for this long ends; an open event stream counts as use |
| `BLOB_DIR` | `./data/blobs` (image: `/data/blobs`) | Directory for log file contents. Created if missing |
| `MAX_UPLOAD_BYTES` | `52428800` (50 MiB) | Maximum request body when creating a log entry with files or uploading a signed report |
| `UNITS_URL` | — | Units server (go-unit-mangement) whose units' FMS statuses `GET /api/v1/units` and `GET /api/v1/units/status-changes` serve, with their last known `position` (`https://…`, or `http://…` on a trusted network such as the compose stack's, where the token travels in the clear). Every instance follows its event stream and keeps the units and the latest 500 status changes in memory. The units server records FMS 0, 5 and 9 as requests that leave the status alone; they are listed as each unit's `requests`, recorded as changes with `request: true`, and acknowledged through `POST /api/v1/units/{id}/requests/{code}/acknowledge` (recorded under the token's account). Unset: both lists are empty |
| `UNITS_TOKEN` | — | API token of the units server (its Users page → API tokens) for `UNITS_URL`; required with it, never sent to the browser. Its account acknowledges the requests users acknowledge here |
| `UNITS_ALLOW_HTTP` | `false` | Accepts a units server that [service discovery](#service-discovery) announces at an `http://` URL (on a trusted network only) |
| `SERVICE_DISCOVERY_SECRET` | empty (off) | Secret shared by the TMD services, at least 32 bytes. With `AMQP_URL`, the API announces itself and, without `UNITS_URL`, finds the units server over [service discovery](#service-discovery) |
| `SERVICE_URL` | — | URL the other services reach the API at, e.g. `http://api:8080`; required with `SERVICE_DISCOVERY_SECRET` |
| `SERVICE_ANNOUNCE_INTERVAL` | `1m` | How often the API announces itself |
| `MCP_ENABLED` | `false` | Serves the [Model Context Protocol](https://modelcontextprotocol.io) at `POST /api/v1/mcp` (Streamable HTTP, stateless) with read-only tools: `search_missions`, `get_mission`, `list_log_entries`, `list_tasks`, `list_mission_units` and, with `UNITS_URL`, `list_units`. Callers authenticate like the API, or with a [static MCP token](#static-api-and-mcp-tokens), and see what the API shows them; requests count against `RATE_LIMIT_EXPENSIVE_PER_MINUTE` |
| `TASK_WEBHOOK_TIMEOUT` | `10s` | Bounds a webhook sent by executing an action task |
| `TASK_WEBHOOK_ALLOW_PRIVATE` | `false` | Lets action task webhooks reach loopback, private and link-local addresses (internal services). Off, they are refused whatever a host name resolves to; redirects are never followed |
| `TASK_WEBHOOK_ALLOWED_HOSTS` | — | Comma-separated hosts action task webhooks may reach (`.example.com` for subdomains). Unset: any host |
| `GOTENBERG_URL` | — | [Gotenberg](https://gotenberg.dev) 8 or 9 server (`http(s)://host[:port]`) that converts mission exports to PDF. Unset: intermediate and final reports answer 503 |
| `REPORT_TIME_ZONE` | `Europe/Berlin` | IANA time zone the times of intermediate and final reports are shown in |
| `AMQP_URL` | empty (off) | RabbitMQ `amqp://user:pass@host:5672/vhost` (or `amqps://`) sharing [back-channel logouts](#back-channel-logout) and [disabled users](#disabled-users) with the other services. Empty: logouts this service receives apply here only, and the other services keep the tokens of disabled users |
| `AMQP_LOGOUT_EXCHANGE` | `oidc.logout` | Fanout exchange all services publish their logouts to; the same everywhere |
| `AMQP_LOGOUT_QUEUE` | `oidc.logout.api` | This service's durable queue on the exchange, shared by its instances |
| `OIDC_LOGOUT_RETENTION` | `24h` | How long a logout is remembered; longer than the access tokens live |
| `REDIS_URL` | — (required) | `redis://[user:pass@]host:port[/db]` or `rediss://…`. Coordinates the instances, see [High availability](#high-availability) |
| `REDIS_KEY_PREFIX` | `universalgoapi:` | Prefix of every Redis key, so clusters can share one Redis |
| `INSTANCE_ID` | host name + random suffix | Name of this instance in the cluster (logs, `GET /api/v1/cluster`) |
| `LEASE_TTL` | `15s` | Time until another instance takes over a cluster job (LDAP sync; the due task scanner on the workers) from an instance that died. At least `3s` |
| `SHUTDOWN_DRAIN_DELAY` | `5s` | How long a stopping instance answers `GET /ready` with 503 while still serving, before it closes its listener |
| `TRUSTED_PROXIES` | empty (none) | Comma-separated IPs/CIDRs of load balancers whose `X-Forwarded-For` sets the client address and whose `PROXY_AUTH_HEADER` is accepted |
| `METRICS_ADDR` | empty (off) | Internal address (e.g. `:9090`) serving Prometheus `/metrics` and `/debug/pprof/`. Never expose it publicly |
| `RATE_LIMIT_WRITES_PER_MINUTE` | `300` | Requests changing state per caller (principal, or client address) and instance, bursts of a fifth. `0` disables |
| `RATE_LIMIT_EXPENSIVE_PER_MINUTE` | `30` | Additional limit for uploads, PDF exports and downloads and the mission search, bursts of a third. `0` disables |
| `MAX_EVENT_STREAMS_PER_USER` | `10` | Open `/api/v1/events` streams per principal and instance; more are closed with code 4429. `0` disables |
| `HTTP_REQUEST_TIMEOUT` | `30s` | Deadline for reading the body and writing the response of the JSON routes |
| `HTTP_TRANSFER_TIMEOUT` | `10m` | Deadline for routes uploading or downloading files (log entries with files, log file contents, signed reports, report PDFs) |
| `HTTP_EXPORT_TIMEOUT` | `2m` | Deadline for routes rendering a PDF with Gotenberg (intermediate reports, template previews, creating reports) |
| `HTTP_SHUTDOWN_TIMEOUT` | `15s` | How long the graceful shutdown waits for in-flight requests after draining |

### Worker

The workflow worker (`/api-worker` in the image, `cmd/api-worker`) reads `DATABASE_URL`, `REDIS_URL`, `REDIS_KEY_PREFIX`, `INSTANCE_ID`, `LEASE_TTL`, `METRICS_ADDR`, `LOG_LEVEL`, `LOG_FORMAT`, `UNITS_URL`/`UNITS_TOKEN` and the `TASK_WEBHOOK_*` settings like the API, and:

| Variable | Default | Meaning |
|---|---|---|
| `WORKER_HTTP_ADDR` | `:8081` | Address serving `GET /health` (200 while the database answers); `api-worker healthcheck` probes it |
| `WORKER_CONCURRENCY` | `4` | Inbox rows one worker handles at the same time |
| `WORKER_CLAIM_TTL` | `60s` | How long a claim of a row outlives a worker that stopped renewing it: the time until another worker takes the row over |
| `WORKER_STALE_INTERVAL` | `30s` | How often a worker scans for rows not handed to it |
| `WORKER_STALE_AGE` | `30s` | How old a row must be before the scan takes it, so rows just handed over are left to their worker |
| `WORKER_FAILED_RETENTION` | `168h` | How long a failed row is kept for inspection |

### Address suggestions

The API no longer proxies the address directory: `ADDRESS_URL`, `ADDRESS_TOKEN` and `/api/v1/address/*` are gone, and a leftover `ADDRESS_URL` or `ADDRESS_TOKEN` only logs a warning at startup. The SPA asks [address-serv](https://address.nilswitt.dev/docs) itself (its `/api/suggest/*`), configured by the admin group in `/api/v1/service-urls` (Admin → Service URLs), else by `addressBaseUrl` and `mtlsAddressBaseUrl` in the SPA's `config.json`. address-serv accepts the SPA's tokens read-only when its `OIDC_READONLY_ISSUER_URLS` lists the SPA's issuer (`OIDC_ISSUER`), and the SPA origin must be in its `CORS_ALLOWED_ORIGIN`. Client certificate users reach it through the mTLS proxy, which names the client in address-serv's `PROXY_AUTH_HEADER` (trusted from its `TRUSTED_PROXIES` only), like the API's. After upgrading, revoke the `asv_` token the API used. The Connections view shows the browser's own connection to address-serv.

The API no longer proxies the map overlays either: `TILESERVER_URL`, `TILESERVER_TOKEN`, `/api/v1/overlays`, `/api/v1/overlay-access` and the `overlays.manage` permission are gone (migration 42 drops the grants), and a leftover `TILESERVER_URL` or `TILESERVER_TOKEN` only logs a warning at startup. The SPA loads the map list, bounds and tiles from [TMD-Tiles](https://github.com/Nils-witt/TMD-Tiles) itself, configured by the admin group in `/api/v1/service-urls` (Admin → Service URLs), else by `tilesBaseUrl` and `mtlsTilesBaseUrl` in the SPA's `config.json`. The tile server decides who sees which map, so give the users read access to the overlay maps there. It must accept the SPA's OIDC access tokens (`-oidc-access-token-audience` / `-oidc-access-token-issuers`) and list the SPA origin in `-cors-allowed-origins`. Client certificate users reach it through an mTLS proxy that authenticates them to the tile server. After upgrading, revoke the token the API used. The Connections view shows the browser's own connection to the tile server.

### Database

Migrations run on startup. Migration `00023` creates the `pg_trgm` extension, which indexes the mission search's substring filters. It is a trusted extension, so the database owner can create it without superuser rights. The connection pool is configured through `DATABASE_URL` parameters:

| Parameter | pgx default | Meaning |
| --- | --- | --- |
| `pool_max_conns` | 4 or the number of CPUs, whichever is larger | Maximum open connections per instance. Keep instances × this below PostgreSQL's `max_connections` |
| `pool_min_conns` | 0 | Connections kept open when idle |
| `pool_max_conn_lifetime` | `1h` | Connections are replaced after this age (e.g. after a failover) |
| `pool_max_conn_idle_time` | `30m` | Idle connections are closed after this time |
| `pool_health_check_period` | `1m` | How often idle connections are checked |

Example: `postgres://app:secret@db:5432/app?sslmode=require&pool_max_conns=20&pool_max_conn_lifetime=30m`. The `universalgoapi_db_pool_*` metrics show whether requests wait for connections.

## Observability

Logs are JSON lines on stdout. Every line written while handling a request carries its `request_id` (the `X-Request-ID` header, generated if missing), so a request can be followed across the access log and the use case logs.

With `METRICS_ADDR` set, a separate internal listener serves Prometheus metrics at `/metrics` and Go profiles at `/debug/pprof/`:

- `universalgoapi_http_request_duration_seconds{method,route,status}`: rate, errors and latency per route template. `universalgoapi_http_requests_in_flight` is the number of requests being served.
- `universalgoapi_db_pool_*`: connections by state, acquires, waits for a connection.
- `universalgoapi_change_listener_connected`, `universalgoapi_cluster_lease_held{lease}`: whether this instance follows the change feed and which cluster jobs it runs.
- The Go runtime and process metrics.

The workers serve, with their own `METRICS_ADDR`, the pool and runtime metrics and:

- `universalgoapi_worker_inbox_rows{status}` and `universalgoapi_worker_inbox_oldest_seconds`: the rows waiting, being run and failed, and how long the oldest unhandled one has waited. They read the shared table, so every worker reports the same values; alert on failed rows and on a growing age. `universalgoapi_worker_inbox_scrape_error` is 1 if the table could not be read.
- `universalgoapi_worker_inbox_handled_total{result}` (`completed`, `failed`, `claim_lost`) and `universalgoapi_workflow_runs_total{result}` (`succeeded`, `failed`): what this worker did since it started.

## Service discovery

With `SERVICE_DISCOVERY_SECRET` and `AMQP_URL` set, the API announces itself on the RabbitMQ topic exchange `tmd.services`, like the other TMD services. Without `UNITS_URL` and `UNITS_TOKEN`, it also finds the units server there: the units server announces its URL, and the API asks it for an API token for this instance (the request and the encrypted reply are signed with the secret). The token acts as the units server's account `service:api`, is renewed at half its lifetime, and again after a 401 (e.g. when an administrator deleted the account). Until the units server is found, the units lists are empty and the units connection shows as disconnected. The protocol comes from tmd-kit's `servicebus` package, which pins its wire format.

## High availability

Two or more instances can run side by side on the same PostgreSQL cluster. All of them are equal (master-master): each serves reads and writes, and no request needs a particular instance, so the load balancer needs no sticky sessions. [`compose.yaml`](compose.yaml) runs two instances behind nginx ([`deploy/nginx.conf`](deploy/nginx.conf)).

- **Requests** carry no server-side session: tokens are verified against the JWKS, and permissions and data are read from the database on each request. Writes use database transactions.
- **Change events** (`/api/v1/events`) reach every instance through PostgreSQL `LISTEN/NOTIFY`, fired from the audit trigger on commit. A WebSocket client connected to any instance sees every change.
- **Cluster jobs** (the LDAP sync, and on the workers the due task scanner) must run once per cluster, not once per instance. Each one is guarded by a lease in Redis. The instance holding the lease runs the job and renews the lease. When that instance stops, it releases the lease and another instance takes the job over at once. When it dies, the takeover happens within `LEASE_TTL`. The due time handled is kept in Redis, so the next worker carries on where the last one stopped.
- **Workflows** run on the workers (`cmd/api-worker`, the same image with `--entrypoint /api-worker`), any number side by side. Each change that may start workflows writes a row to the worker inbox table in its own transaction, and the row's id is handed to the workers over a Redis stream after the commit. A worker claims the row, runs the workflows and deletes it; a failed row stays for `WORKER_FAILED_RETENTION`. Rows whose id was lost, or whose worker died, are picked up by the workers' scan. If Redis is down, the rows wait for the scan. The workers verify the schema the API migrates, so start them after the API.
- **Migrations** run under a PostgreSQL advisory lock, so instances can start at the same time.
- **Readiness:** `GET /ready` answers 200 while the database answers and the instance listens for changes. On SIGTERM it answers 503 for `SHUTDOWN_DRAIN_DELAY` while still serving. Point the load balancer's active health check at it. `GET /health` is liveness only, and `GET /api/status` reports the build and the instance. `GET /api/ready` and `GET /api/health` answer the same until they are removed. Redis is not checked: if it is down, requests are still served and the cluster jobs pause until it is back.
- **Status:** `GET /api/v1/cluster` (admin group) lists the instances alive and the lease holders.

Requirements:

- `BLOB_DIR` must be **shared storage** mounted by every instance (NFS, CephFS, …). Otherwise a file uploaded through one instance is missing on the others. Blobs are written to a temp file and renamed, so concurrent writes are safe.
- `DATABASE_URL` must reach the **primary** directly, or through a session-mode pooler. `LISTEN` does not work through PgBouncer transaction mode or on replicas.
- The load balancer must pass WebSocket upgrades for `/api/v1/events` and allow long idle times. Set `TRUSTED_PROXIES` to its address. See [docs/REVERSE-PROXY.md](docs/REVERSE-PROXY.md).

Upgrades: an instance refuses to start on a database migrated by a newer version. Roll out by starting the new version's instances first, then stopping the old ones. Old instances keep running until they are replaced, but cannot be restarted.

## Development

```sh
cp .env.example .env   # then fill in OIDC_*, DATABASE_URL and LDAP_*
docker run -d --name pg -e POSTGRES_USER=app -e POSTGRES_PASSWORD=app -p 5432:5432 postgres:17-alpine
make help              # list the targets
make run               # go run ./cmd/api
make test              # tests with -race -shuffle=on (PostgreSQL/Redis/RabbitMQ tests need Docker, skipped otherwise)
make cover             # coverage profile across packages (-coverpkg), report only
make lint              # golangci-lint v2 (.golangci.yaml, the shared TMD config)
make fmt               # format; make fmt-check fails on unformatted code
make vuln              # govulncheck
make check             # lint, vuln and test: what CI runs
make docker            # build container image
docker run -d --name redis -p 6379:6379 redis:7-alpine
docker compose up --build  # 2 API instances + nginx + PostgreSQL + Redis (reads OIDC_*/LDAP_* from .env)
make hooks             # enable the git pre-commit hook (once per clone)
```

### Pre-commit hook

`make hooks` points git at the versioned hooks in [`.githooks/`](.githooks/pre-commit). On every commit the hook checks the staged files:

| Check | What it does |
|---|---|
| Hygiene | trailing whitespace and conflict markers, missing final newline, files over 1 MiB, YAML syntax (`tools/yamlcheck`) |
| Secrets | rejects `.env*` (except `.env.example`) and key files. Uses [gitleaks](https://github.com/gitleaks/gitleaks) if installed, otherwise built-in patterns (private keys, AWS/GitHub/Slack tokens, JWTs) |
| Go (only when Go files changed) | `go mod tidy -diff`, `golangci-lint fmt --diff`, `golangci-lint run`, `go test -short ./...` |

Run the checks without committing via `./.githooks/pre-commit`, and skip them once with `git commit --no-verify`. The Go checks run against the working tree, so unstaged edits in partially staged files are included.

### CI

CI also compares the shared section of `CLAUDE.md` with the TMD root's copy. The TMD repository is private, so the check reads it with the Actions secret `TMD_ROOT_TOKEN`, a fine-grained token that can only read Nils-witt/TMD's contents. Dependabot runs get no Actions secrets and skip the comparison.

## Layout

```
cmd/api/                        entrypoint: config, manual wiring, graceful shutdown
internal/config/                env + .env loading
internal/domain/                Principal, User, Mission, LogEntry, Task, catalogs, domain errors (no dependencies)
internal/dn/                    RFC 4514 DN parsing (first CN)
internal/usecase/               use cases (AuthService, UserSync, AuditService, MissionService, LogbookService, TaskService, CatalogService) + ports
internal/infrastructure/oidc/   TokenVerifier implementation (maps tmd-kit oidcauth principals)
internal/infrastructure/ldap/   UserDirectory implementation (go-ldap)
internal/infrastructure/postgres/ repositories (pgx) + goose migrations; pgtest/ starts test containers
internal/infrastructure/blobfs/ BlobStore implementation (content-addressed files)
internal/infrastructure/rediscluster/ cluster coordination in Redis (leases, instance registry, worker inbox stream, due scan state)
internal/delivery/http/         gin router, middleware, handlers, problem details
internal/delivery/http/docs/    OpenAPI template, served at /docs/openapi.yaml
```

Build info, logging, `/health`, `/ready` and `/api/status`, OIDC verification, back-channel logouts (`logout`, `logoutbus`) and service discovery (`servicebus`) come from tmd-kit; the API only wires them up.

Dependencies point inward: `delivery → usecase → domain`, and `infrastructure` implements the `usecase` ports. Everything is wired in `cmd/api` (the API) and `cmd/api-worker` (the workflow worker).

To require a group on a route, use `middleware.RequireGroup("name")` after `middleware.Authenticate`.

## Releasing

Push a `v*` tag (for example `v1.4.0`). The Docker workflow builds the image, scans it with Trivy (fixable HIGH and CRITICAL findings stop it) and pushes it to `ghcr.io/nils-witt/tmd-api` with the semver tags. The Release workflow runs GoReleaser, which attaches the `api` and `api-worker` binaries for Linux, macOS and Windows to a GitHub release.

## License

Copyright (C) 2026 Nils Witt

This program is free software: you can redistribute it and/or modify it under the terms of the GNU General Public License as published by the Free Software Foundation, version 3 of the License.

This program is distributed in the hope that it will be useful, but WITHOUT ANY WARRANTY; without even the implied warranty of MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the GNU General Public License for more details.

You should have received a copy of the GNU General Public License along with this program. If not, see <https://www.gnu.org/licenses/>. The full text is in [LICENSE](LICENSE) and [COPYING](COPYING).
