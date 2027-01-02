# Static API and MCP tokens

Users issue long-lived tokens for scripts and for MCP clients such as Claude Desktop, which cannot run the Authentik login themselves. They are tmd-kit's `tokens`, the same in every TMD service; only the API's prefix differs.

- **API tokens** (`Authorization: Bearer tmd_api_api_…`) act as their owner on every route except `POST /api/v1/mcp` and the token routes, exactly as a client certificate login of that user would: personal permissions, and a user function through a session (`X-Session-ID`).
- **MCP tokens** (`Authorization: Bearer tmd_api_mcp_…`, only with `MCP_ENABLED=true`) are accepted on `POST /api/v1/mcp` **only**; every other route answers 401. A token's scopes are grantable permissions (such as `missions.history.search`) and at most one user function it works as, `function:{id}@{scope}` with a mission scope's ID or `global` (never the admin's All permissions). On every request it gets the owner's *current* permissions intersected with its scopes, so losing a group grant takes the permission away from the token as well, and a function the owner may no longer choose ends its requests with 403 (`session-ended`, reason `function_revoked`).
- **Other prefixes**: any other `tmd_…` token, such as another service's, answers 401, and so does an old `ugmcp_` token (see [Upgrading](../operations/upgrading.md#static-tokens)).
- **Identity**: a token's owner is the user's directory ID (the LDAP `entryUUID`). Each request loads that user from the database: they must still be a known, enabled user, and their groups come from the stored LDAP user.
- **Managing tokens**: `GET/POST /api/tokens`, `DELETE /api/tokens/{id}`, `GET/POST /api/mcp-tokens`, `DELETE /api/mcp-tokens/{id}` and `GET /api/mcp-tokens/scopes`, for the caller's own tokens. They need a sign-in with Authentik with full access, not a token, a read-only issuer or a client certificate, so a leaked token can't mint more. Authentik must send the LDAP `entryUUID` as `sub` (the API's users are keyed by it): a sign-in whose `sub` is not the caller's directory ID gets 403, as its tokens would act as nobody. The API has no service accounts, so `/api/service-accounts/{name}/tokens` answers 404, and nobody manages other users' tokens.
- **Secret**: returned once, by POST. Only its SHA-256 hash is stored, in tmd-kit's `api_tokens` and `mcp_tokens` (migrated by the API at startup, with goose version table `tmd_kit_tokens_goose_db_version`). Issuing and revoking are in the audit log (entity types `api_tokens` and `mcp_tokens`), without the secret.
- **Changes**: tokens are immutable. To change one, revoke it and issue a new one. An optional `expires_at` ends it on its own.
- **Limits**: Issuing one needs a sign-in at the provider within `TOKEN_LOGIN_MAX_AGE` (15 minutes), so a stolen access token is not enough: otherwise the answer is 403 with the type `urn:universam:problem:login-required`, and the client signs in again with `prompt=login`. A token is valid for `TOKEN_MAX_LIFETIME` (a year) at most, which is also what one without an `expires_at` gets; a later one is a 400. The lists say what applies in `max_lifetime_seconds` (null: no limit) and `login_required`.

Example Claude Desktop / Claude Code config:

```json
{ "mcpServers": { "tmd-api": {
    "type": "http", "url": "https://api.example.com/api/v1/mcp",
    "headers": { "Authorization": "Bearer tmd_api_mcp_…" } } } }
```

## MCP server

With `MCP_ENABLED=true` the API serves the [Model Context Protocol](https://modelcontextprotocol.io) at `POST /api/v1/mcp` (Streamable HTTP, stateless) with read-only tools: `search_missions`, `get_mission`, `list_log_entries`, `list_tasks`, `list_mission_units`, `aao_proposal` and, with a units server, `list_units`. Callers authenticate like the API, or with an MCP token, and see what the API shows them; requests count against `RATE_LIMIT_EXPENSIVE_PER_MINUTE`.

How the API checks tokens, and what happens to them when their user signs out or is disabled, is in [Authentication and users](../configuration/authentication.md).
