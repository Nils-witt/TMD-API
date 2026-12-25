# Using the API

For clients of the API and their authors. Every route, with its parameters, responses and the permission it needs, is in the OpenAPI spec at `/docs/openapi.yaml` of a running instance; these pages explain what the spec cannot.

## Signing in

A user authenticates in one of three ways (details in [Authentication and users](../configuration/authentication.md)):

- **Access token** of the Authentik provider: `Authorization: Bearer <access_token>`. The SPA runs the authorization code + PKCE flow itself and reads the settings it needs from `GET /auth/config`.
- **Client certificate**, through the mTLS reverse proxy, which names the user in a header.
- **Static API or MCP token**: `Authorization: Bearer tmd_api_api_…` or `tmd_api_mcp_…`, see [Static API and MCP tokens](tokens.md).

Every caller must be a known, enabled LDAP user. The one exception is a [screen](screens.md), which has a credential of its own and may read little. `GET /api/v1/whoami` shows who the API takes the caller for.

## Sessions

The functional permissions (missions, patients, units, messages) apply only in a **session**: the user picks a user function and a mission scope from `GET /api/v1/me/functions`, starts it with `POST /api/v1/sessions`, and sends its ID in `X-Session-ID` on every request. Data outside the session's scope answers 404. How sessions end, and what the permissions are, is in [Permissions and user functions](../runtime/permissions.md).

## Conventions

- **IDs** are UUIDs (v7). **Timestamps** are RFC 3339 in UTC with milliseconds.
- **Errors** are RFC 9457 `application/problem+json`. A 401 for a bad token also sets `WWW-Authenticate: Bearer error="invalid_token"`. If the database or LDAP cannot be reached, the API answers 503.
- **Deleted** entities answer 404.
- **Lists** are newest first and page with `before` (the `next_before` of the previous page) and `limit`. The mission search pages by number instead (`page`, `page_size`, with `total`).
- **`PATCH`** takes a JSON merge patch. **`PUT`** needs every writable field and ignores read-only fields, so a `GET` response can be sent back.
- **Optimistic concurrency**: responses carrying one entity send its version as a strong `ETag`. Send it back in `If-Match` on `PUT`, `PATCH` and `DELETE`; if the entity changed in the meantime, the request fails with `412 Precondition Failed` instead of overwriting the other change. Without `If-Match` (or with `*`) writes are unconditional.
- **Rate limits**: writes, and uploads, PDF exports, downloads and the mission search, are limited per caller and instance (`RATE_LIMIT_*` in [Environment variables](../configuration/environment.md)).
- **Request IDs**: send `X-Request-ID` (or let the proxy set one) to find a request in the logs; the API returns it.
- **Uploads** (log entries with files, signed reports) are `multipart/form-data` up to `MAX_UPLOAD_BYTES`.

## Audit log

Every change is recorded with the actor, the user function and scope of their session, and the old and new value of each field. `GET /api/v1/audit-log` (personal permission `audit.view`) lists entries newest first. It filters on `entity_type`, `entity_id` and `actor`, and pages with `before` and `limit` (default 50, max 200).

## More

- [Missions, patients and messages](missions.md): the rules of the data handled during a mission.
- [Reports](reports.md): intermediate and final reports, sharing and signing.
- [Live events](events.md): the WebSocket that announces changes.
- [Screens](screens.md): browsers without a user that show a dashboard an operator controls.
- [Static API and MCP tokens](tokens.md): tokens for scripts and AI agents, and the MCP server.
