# Runtime configuration

What administrators set while the API runs: in the SPA's admin pages, or through the API with the same routes. Nothing here needs a restart, and everything is stored in PostgreSQL, so it is in the [backups](../operations/backup.md) and recorded in the audit log.

What is set at startup, through environment variables, is in [Configuration](../configuration/environment.md).

## Who configures what

The admin group (`ADMIN_GROUP`) holds every personal permission and grants them to other users and groups. A fresh installation therefore starts with the admin group creating user functions and granting permissions, as nobody else can sign in before.

| Area | Page | Needs |
|---|---|---|
| Permissions of users and groups, user functions | [Permissions and user functions](permissions.md) | admin group |
| Mission types, logbook and file types, medical categories, text blocks | [Catalogs and scopes](catalogs.md) | `catalogs.manage` |
| Mission scopes | [Catalogs and scopes](catalogs.md) | `scopes.manage` |
| UHS | [Catalogs and scopes](catalogs.md) | `uhs.manage` |
| Transmission ways, message settings, global message tags | [Catalogs and scopes](catalogs.md) | admin group |
| Unit types, AAO rules, substitutions, settings | [AAO](aao.md) | `aao.manage` |
| Workflows and the worker inbox | [Workflows](workflows.md) | `workflows.view`, `.edit`, `.manage` |
| Export templates | [Export templates](export-templates.md) | `export-templates.manage` |
| Service URLs | [SPA settings](spa-settings.md#service-urls) | admin group |
| Map styles, WMTS layers and map settings | [SPA settings](spa-settings.md#maps) | `maps.manage` |
| Dashboard layouts | [SPA settings](spa-settings.md#dashboard-layouts) | `layouts.manage` for global and group layouts |
| Backup instances | [SPA settings](spa-settings.md#backup-instances) | `backups.view`, `backups.manage` |
| Sessions of other users | [Permissions and user functions](permissions.md#sessions) | `sessions.view`, `sessions.manage` |

Status pages that change nothing: `GET /api/v1/cluster` (`cluster.view`, the instances and lease holders) and `GET /api/v1/connections` (the state of the external services).
