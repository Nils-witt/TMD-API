# Authentication and users

How the API authenticates callers, the static API and MCP tokens, client certificates, and how users come from LDAP. Setting up the provider is in [Authentik and LDAP](../external/authentik.md), the settings in [Environment variables](environment.md).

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

Logouts are stored in `provider_logouts` for `OIDC_LOGOUT_RETENTION` (longer than the access tokens and offline passes they revoke live, which the API checks at the start), so they survive restarts, and every instance loads the ones the others stored within 5 s.

With `AMQP_URL` set, the API also shares logouts with the other TMD services over RabbitMQ. It publishes each logout it receives to the fanout exchange `AMQP_LOGOUT_EXCHANGE` (`oidc.logout`) and applies the ones the other services publish from its own durable queue `AMQP_LOGOUT_QUEUE` (`oidc.logout.api`), which its instances share. A user who signs out of any one application is then signed out of all of them. `provider_logouts` is also the outbox: a logout received while RabbitMQ is down is published once it is back, and the queue keeps the logouts published while the API is down. The message is JSON:

```json
{"schema_version": 1, "id": "<sha256(iss \0 jti)>", "issuer": "https://auth.example.com/application/o/app/", "subject": "<sub>", "sid": "<sid>", "issued_at": "2026-11-22T10:00:00Z", "origin": "api"}
```

`subject` or `sid` may be missing. New fields may be added; anything else needs a new `schema_version`, and consumers drop versions they do not know. Subjects are matched across issuers, as Authentik gives a user the same `sub` in every application.

### Static API and MCP tokens

Users issue long-lived API and MCP tokens (tmd-kit `tokens`). How they work and are managed is in [Static API and MCP tokens](../user/tokens.md). Each request with a token loads its owner from the database, so a disabled user's tokens stop working at once.

### Disabled users

When the LDAP sync disables a user, it records a `user.disabled` event in the same transaction (table `disabled_user_events`, the outbox). The instance running the sync then revokes the user's static API and MCP tokens and, with `AMQP_URL`, publishes the event on the fanout exchange `tmd.users` (tmd-kit `userbus`), where the tile server, address-serv and the units server revoke theirs. The event stays in the outbox until both are done, retried every 15 s, so a RabbitMQ outage or a restart only delays it. The message is JSON, with the user's directory ID (the `sub` the tokens belong to):

```json
{"type": "user.disabled", "sub": "<entryUUID>", "at": "2026-12-08T12:00:00Z"}
```

In the API, a disabled user's tokens stop working at once anyway, as every request checks the owner; revoking keeps them dead should the user come back. The other services don't check the owner per request, so they rely on the event. A user who comes back before the event is delivered loses the tokens issued in between, too.

### Client certificates via a reverse proxy

When `PROXY_AUTH_HEADER` is set (e.g. `X-SSL-Client-CN`), a reverse proxy that terminates mTLS can forward the verified client certificate's common name in that header: the CN alone, such as `alice`, not the subject DN (`CN=alice,O=Example,C=DE`).

- The common name is matched case-insensitively against the LDAP username or, with `PROXY_AUTH_MATCH=email`, against the email address (the first `mail` value in LDAP).
- With `email`, an address that several enabled users have signs in none of them (401). Every address must be unique, and users should not be able to change their own: whoever holds the address is who the certificate signs in.
- A request with an `Authorization` header is authenticated by that header alone: the **token wins** over the certificate, and a rejected token gets 401 without falling back to the certificate. The tile server and address-serv do the same (tmd-kit `proxyauth`).
- A browser sends the certificate by itself, so a write it sends for another site gets 401, unless the site is in the CORS origins.
- If the certificate's user is unknown or disabled (a DN is an unknown user), the request gets 401.
- On a WebSocket handshake the certificate counts only at `/api/v1/events`, which checks the `Origin`.
- The principal's profile and groups come from the stored LDAP user. `expires_at` is absent, and `/auth/me` returns empty `claims`.

> **Security:** the header is only accepted when the request's direct peer is listed in `TRUSTED_PROXIES`, and the server refuses to start when `PROXY_AUTH_HEADER` is set without `TRUSTED_PROXIES`. A header from any other peer is ignored (and logged), and so is one that arrives more than once. The proxy must still **overwrite** the header on every request so that clients cannot pass their own value through it. See [Reverse proxy](../external/reverse-proxy.md).

nginx example (`$ssl_client_cn` comes from the `map` in [Reverse proxy](../external/reverse-proxy.md#client-certificates-mtls)):

```nginx
ssl_verify_client on;
ssl_client_certificate /etc/nginx/client-ca.pem;

location / {
    proxy_set_header X-SSL-Client-CN $ssl_client_cn;  # always overwritten
    proxy_pass http://api:8080;
}
```

## Users and LDAP

Users live in the PostgreSQL table `users`. Migrations run automatically at startup. The table is filled **only from LDAP**, never from token claims:

1. **First login.** If the username (Bearer: `preferred_username`; proxy: certificate CN) is not in the DB yet, the API searches LDAP for `(&LDAP_USER_FILTER(LDAP_USERNAME_ATTR=<name>))` below `LDAP_BASE_DN` (by `mail` for a certificate with `PROXY_AUTH_MATCH=email`). A match is stored. No match → 401.
2. **Right after startup, then every `LDAP_SYNC_INTERVAL`.** Each stored user is looked up again by `LDAP_ID_ATTR` (default `entryUUID`), and its username, `mail`, `displayName` and groups are updated. A user that no longer exists in LDAP is marked **disabled** and gets 401 until it shows up in LDAP again. Their [static tokens](../user/tokens.md) are revoked for good, in the API and, over RabbitMQ, in the other services (see [Disabled users](#disabled-users)).

Usernames are always stored and compared **lowercase**: the certificate CN, `preferred_username` and the LDAP value are all lowercased first, and a DB constraint enforces this. Groups are stored as their own entity (`groups` table, linked through `user_groups`): each `memberOf` DN becomes a group whose ID is the canonical lowercase DN and whose name is its `CN`. A user's memberships are replaced on every login import and sync. Group names (not IDs) are what appears in `Principal.Groups` and what `RequireGroup` matches. Users are matched to LDAP entries by their LDAP ID (`directory_id`), and groups by their DN, so renames are picked up by the sync. If a username moves to a different LDAP entry, the newer entry takes it over.
