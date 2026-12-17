# Dependencies

What the API needs next to it, and what each component is used for. How to set up the identity provider is in [Authentik and LDAP](authentik.md), what the reverse proxy must do in [Reverse proxy](reverse-proxy.md).

| Dependency | Required | Used for |
|---|---|---|
| PostgreSQL (with `pg_trgm`, a trusted extension) | yes | All data; change events via `LISTEN/NOTIFY` ([Database](../configuration/database.md)) |
| Redis | yes | Cluster coordination: leases, instance registry, the worker inbox ([High availability](../operations/high-availability.md)) |
| OpenID Connect provider (Authentik) | yes | Access tokens of the SPA, back-channel logout |
| LDAP (the Authentik LDAP outpost) | yes | Users and their groups |
| [Gotenberg](https://gotenberg.dev) 8 or 9 | no | PDF reports; without it reports answer 503 |
| RabbitMQ | no | Shared back-channel logouts, `user.disabled` events and service discovery |
| [TMD-Units](https://github.com/Nils-witt/TMD-Units) | no | Unit FMS statuses and positions; found by [service discovery](../configuration/service-discovery.md) or `UNITS_URL` |
| go-backup-tool instances | no | Backup job states shown in the SPA's menu bar ([SPA settings](../runtime/spa-settings.md#backup-instances)) |
| Shared storage for `BLOB_DIR` | with more than one instance | Log files and report PDFs |

## Other TMD components

The packages every TMD service shares come from [tmd-kit](https://github.com/Nils-witt/TMD-Kit) (`nilswitt.dev/tmd-kit`): build info, logging, the health endpoints, OIDC token verification, static API and MCP tokens, back-channel logouts, user events and service discovery.

The SPA ([TMD-SPA](https://github.com/Nils-witt/TMD-SPA)) calls this API. It also calls [TMD-Address](https://github.com/Nils-witt/TMD-Address) (address suggestions) and [TMD-Tiles](https://github.com/Nils-witt/TMD-Tiles) (map overlays) directly, not through the API. The admin group sets their URLs in `/api/v1/service-urls` (Admin → Service URLs, see [SPA settings](../runtime/spa-settings.md#service-urls)), else the SPA's `config.json` does.

## RabbitMQ exchanges

With `AMQP_URL` set, the API uses these exchanges, which it shares with the other TMD services. Their wire formats are pinned by tmd-kit's contract tests.

| Exchange | Type | Used for |
|---|---|---|
| `oidc.logout` (`AMQP_LOGOUT_EXCHANGE`) | fanout | [Back-channel logouts](../configuration/authentication.md#back-channel-logout), consumed from the queue `AMQP_LOGOUT_QUEUE` |
| `tmd.users` | fanout | [`user.disabled` events](../configuration/authentication.md#disabled-users) |
| `tmd.services` | topic | [Service discovery](../configuration/service-discovery.md) |
