# Upgrading

v1.0.0 is the first tagged release of TMD-API. These notes take a deployment of `main` from before the TMD unification to v1.0.0. They are grouped by what you have to do; each item names the pull request that made the change.

## Before you start

- Deploy the API together with TMD-SPA v1.0.0 (`ghcr.io/nils-witt/tmd-spa:1.0.0`), the first SPA release with the new token pages (Settings → API tokens and MCP tokens). The SPA before it calls the removed token routes.
- Back up the database and `BLOB_DIR` (see [Backup and restore](backup.md)). Migrations run on startup and cannot be rolled back.

## Image and binaries

- The Go module is `nilswitt.dev/tmd-api` (#23). This only matters if you import its packages.
- The image is still `ghcr.io/nils-witt/tmd-api`. It holds two binaries: `/api` (the entrypoint) and `/api-worker`. Start the workflow workers with `--entrypoint /api-worker` (`entrypoint: ["/api-worker"]` in compose) (#23).
- The container health check is the `healthcheck` subcommand: `api healthcheck` probes `GET /health` on `HTTP_ADDR`, and `api-worker healthcheck` probes `WORKER_HTTP_ADDR` (#24).

## Health and status endpoints

- `GET /health` (liveness), `GET /ready` (readiness) and `GET /api/status` (build and instance) are the endpoints every TMD service serves (#24). `GET /api/version` stays.
- `GET /api/health` and `GET /api/ready` are gone (#28). Point load balancer checks, monitoring and the reverse proxy at `/ready` and `/health`.

## Configuration

- New: `LOG_FORMAT` (`json`, the default, or `text`) (#24).
- New: `OIDC_TRUSTED_ISSUERS` and `OIDC_READONLY_ISSUERS`, for tokens of other applications. Read-only callers may only make GET and HEAD requests (#27). Both are empty by default, which changes nothing.
- Changed: with `PROXY_AUTH_HEADER`, a request with both a client certificate and an `Authorization` header is authenticated by the token, not by the certificate, as in the other services. The SPA sends no token on its mTLS hosts. The header is ignored when it arrives more than once, and `TRUSTED_PROXIES` with an invalid entry is reported when the configuration is loaded.
- Removed earlier: `ADDRESS_URL`, `ADDRESS_TOKEN`, `TILESERVER_URL` and `TILESERVER_TOKEN`. The SPA calls TMD-Address and TMD-Tiles itself (Admin → Service URLs, or its `config.json`). A leftover setting only logs a warning; remove it, and revoke the `asv_` token and the tile server token the API used.

- Changed default: `REDIS_KEY_PREFIX` is `tmd-api:` instead of `universalgoapi:`. Redis holds only coordination state (leases, the instance registry, the inbox stream and the due-check time), so nothing is lost. But old and new instances on different prefixes don't see each other's leases, so during a rolling upgrade both could run the LDAP sync and the due scanner. To upgrade one instance at a time, set `REDIS_KEY_PREFIX=universalgoapi:` first and keep it; dropping it later changes the prefix again, so do that only in a restart that stops every instance and worker at once. If you stop every instance and worker before starting the new image, there is nothing to do.

The full list is in [Environment variables](../configuration/environment.md).

## Metrics

- The Prometheus metrics are named `tmd_api_*` instead of `universalgoapi_*`, for example `tmd_api_http_request_duration_seconds` and `tmd_api_worker_inbox_rows`. Labels and meanings are unchanged. Rename them in dashboards, recording rules and alerts; queries on the old names find no new samples.

## Static tokens

The static tokens now come from tmd-kit, like in every TMD service (#29).

- Tokens look like `tmd_api_api_…` (API tokens) and `tmd_api_mcp_…` (MCP tokens). The old `ugmcp_` tokens stop working, and their tables are dropped: issue new tokens and replace them in every client.
- The routes are `/api/tokens`, `/api/mcp-tokens` (with `/api/mcp-tokens/scopes`) and `/api/service-accounts/{name}/tokens`. `/api/v1/me/mcp-tokens` and `/api/v1/mcp-tokens` are gone (404). Update scripts that managed tokens.
- Only a full-access OIDC sign-in manages tokens: not a token, a client certificate or a read-only issuer. The functional permission `mcp-tokens.manage` is removed.
- Tokens belong to the token's `sub`, and token management refuses a sign-in whose `sub` is not the caller's directory ID. Set the Authentik provider's subject mode so that `sub` is the LDAP `entryUUID` (see [Authentik and LDAP](../external/authentik.md)).

## Disabled users

When the LDAP sync disables a user, the API publishes `user.disabled` on the RabbitMQ fanout exchange `tmd.users`, and the other services revoke that user's tokens (#30). The events go through an outbox table (`disabled_user_events`), so none is lost while RabbitMQ is down. Without `AMQP_URL` nothing is published, and the other services keep the tokens of disabled users.

## Foreign keys (migration 00052)

Every reference to a row of the API's database is now a foreign key. The migration converts the data on the first start of the new version:

- Entity tables get `created_by_id` and `updated_by_id`; their function and scope IDs become UUID columns (null for `all` and Global). The audit log gets `actor_id`.
- The tags of messages move to `message_tag_links`, the shared users and signatures of reports to `report_shared_users` and `report_signatures`. Tags and shared users that no longer exist are dropped.
- Sessions, dashboard layouts and user preferences refer to users by ID. Sessions of users that no longer exist are deleted, and so are layouts they owned; a preference that named such a layout falls back to none.

The API's responses don't change. Direct SQL readers of `messages.tags`, `reports.shared_users`, `reports.signatures`, `sessions.username` or `dashboard_layouts.owner` must read the new tables and columns.

## Order of the rollout

1. Deploy the new image for the API instances. The first instance migrates the database; old instances keep running but cannot restart on the new schema.
2. Start the workers with `--entrypoint /api-worker` after the API.
3. Deploy the SPA with the new token pages.
4. Issue new static tokens and remove the old `ugmcp_` tokens from clients.
5. Remove the leftover `ADDRESS_*` and `TILESERVER_*` settings and switch health checks to `/health` and `/ready`.
6. Switch dashboards and alerts to the `tmd_api_*` metrics, and keep or drop `REDIS_KEY_PREFIX=universalgoapi:` as described under [Configuration](#configuration).

## Screens (after v1.2.0)

- `KEYS_DIR` is used without `INSTANCE_ROLE` too: its key signs the tokens [screens](../user/screens.md) load map overlays with. The directory must be writable and, with several instances on one database, shared. The API does not start without it. The image sets `/data/keys`; keep it on a volume.
- Set `SCREEN_KEYS_URL` of the tile server to the API's URL, so it accepts these tokens.
- New: `SCREEN_LINK_MAX_DURATION` (default `720h`).
- Grant the functional permission `screens.control` to the user functions that may link and control screens. It takes effect only together with `missions.view`, `units.view` and `sketches.view`, which every linked screen has.

## Stricter tokens (after v1.2.0)

- **Access tokens must carry `scope` and `azp`** (or `client_id`), which tells them apart from ID tokens. **With Authentik this needs 2025.10 or later: older versions send no `scope`, and nobody could sign in.** Update Authentik first. The log names the reason once: "a token the OpenID provider signed is refused".
- Access tokens without `iat`, or valid for longer than `OIDC_MAX_TOKEN_LIFETIME` (24 hours), are refused too. Shorten the provider's access tokens rather than raising it.
- `OIDC_LOGOUT_RETENTION` is 48 hours instead of 24, and the server does not start unless it is at least 5 minutes longer than `OIDC_MAX_TOKEN_LIFETIME`. Remove a `24h` you set. With `INSTANCE_ROLE` the same holds for `OFFLINE_PASS_TTL`.
- Issuing API and MCP tokens needs a sign-in at the provider within the last 15 minutes (`TOKEN_LOGIN_MAX_AGE`); otherwise the answer is 403 (`urn:universam:problem:login-required`). Scripts that issue tokens with a renewed access token stop working. If the provider sends no `auth_time`, set it to `0`.
- New tokens are valid for a year at most (`TOKEN_MAX_LIFETIME`), also without an `expires_at`. Tokens issued before keep their expiry, also if they have none: revoke those you don't need.
- An address whose requests carry more than 60 different rejected credentials in a minute gets 429 (`RATE_LIMIT_AUTH_FAILURES_PER_MINUTE`).
- Issued and revoked tokens are in the audit log (`api_tokens`, `mcp_tokens`).
- Update the cloud before its caches: its offline passes then carry when the access token was issued, which a logout revokes them by.
