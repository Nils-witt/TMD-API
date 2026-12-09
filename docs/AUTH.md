# Authentication and users

How the API authenticates callers, the static API and MCP tokens, client certificates, and how users come from LDAP. Setting up the provider is in the README's [Setting up Authentik](../README.md#setting-up-authentik), the settings in its [Configuration](../README.md#configuration).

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

Errors are returned as RFC 9457 `application/problem+json`. A 401 for a bad token also sets `WWW-Authenticate: Bearer error="invalid_token"`. If the database or LDAP cannot be reached, the API answers 503.

### Back-channel logout

When a user signs out at Authentik, Authentik calls `POST /auth/backchannel-logout` with a signed logout token ([OpenID Connect Back-Channel Logout 1.0](https://openid.net/specs/openid-connect-backchannel-1_0.html)). The API then:

- refuses the user's access tokens issued before the logout with 401 (by `sub`; a logout naming a provider session `sid` only that session's tokens, and tokens without a `sid`),
- ends the user's sessions started before it (`session-ended`, reason `logout`),
- closes their open event streams with 4401 at the next ping (within 30 s).

Logouts are stored in `provider_logouts` for `OIDC_LOGOUT_RETENTION`, so they survive restarts, and every instance loads the ones the others stored within 5 s.

With `AMQP_URL` set, the API also shares logouts with the other TMD services over RabbitMQ. It publishes each logout it receives to the fanout exchange `AMQP_LOGOUT_EXCHANGE` (`oidc.logout`) and applies the ones the other services publish from its own durable queue `AMQP_LOGOUT_QUEUE` (`oidc.logout.api`), which its instances share. A user who signs out of any one application is then signed out of all of them. `provider_logouts` is also the outbox: a logout received while RabbitMQ is down is published once it is back, and the queue keeps the logouts published while the API is down. The message is JSON:

```json
{"schema_version": 1, "id": "<sha256(iss \0 jti)>", "issuer": "https://auth.example.com/application/o/app/", "subject": "<sub>", "sid": "<sid>", "issued_at": "2026-11-22T10:00:00Z", "origin": "api"}
```

`subject` or `sid` may be missing. New fields may be added; anything else needs a new `schema_version`, and consumers drop versions they do not know. Subjects are matched across issuers, as Authentik gives a user the same `sub` in every application.

### Static API and MCP tokens

Users issue long-lived tokens for scripts and for MCP clients such as Claude Desktop, which cannot run the Authentik login themselves. They are tmd-kit's `tokens`, the same in every TMD service; only the API's prefix differs.

- **API tokens** (`Authorization: Bearer tmd_api_api_…`) act as their owner on every route except `POST /api/v1/mcp` and the token routes, exactly as a client certificate login of that user would: personal permissions, and a user function through a session (`X-Session-ID`).
- **MCP tokens** (`Authorization: Bearer tmd_api_mcp_…`, only with `MCP_ENABLED=true`) are accepted on `POST /api/v1/mcp` **only**; every other route answers 401. A token's scopes are grantable permissions (such as `missions.history.search`) and at most one user function it works as, `function:{id}@{scope}` with a mission scope's ID or `global` (never the admin's All permissions). On every request it gets the owner's *current* permissions intersected with its scopes, so losing a group grant takes the permission away from the token as well, and a function the owner may no longer choose ends its requests with 403 (`session-ended`, reason `function_revoked`).
- **Other prefixes**: any other `tmd_…` token, such as another service's, answers 401, and so does an old `ugmcp_` token (see [UPGRADING.md](UPGRADING.md#static-tokens)).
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

> **Security:** the header is only accepted when the request's direct peer is listed in `TRUSTED_PROXIES`, and the server refuses to start when `PROXY_AUTH_HEADER` is set without `TRUSTED_PROXIES`. A header from any other peer is ignored (and logged), so the Bearer token is used instead. The proxy must still **overwrite** the header on every request so that clients cannot pass their own value through it. See [docs/REVERSE-PROXY.md](REVERSE-PROXY.md).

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
