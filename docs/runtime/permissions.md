# Permissions and user functions

Who may do what is set at runtime by the admin group (`ADMIN_GROUP`), in the SPA's admin pages or through the API. The routes that change permissions and user functions answer 403 to everyone else.

Permissions are **personal** or **functional** (catalog: `GET /api/v1/permissions`, with each one's `kind`, `implies` and `requires`):

- Personal permissions (workflows, catalogs, scopes, maps, the AAO (`aao.manage`), export templates, layouts, audit log, backups, cluster, sessions, UHS (`uhs.manage`), and the historic `missions.history.*` / `patients.history.view`) are granted to users (`PUT /api/v1/users/{id}/permissions`) or groups (`PUT /api/v1/groups/{id}/permissions`) and always apply. The historic ones take effect only while the session's function grants the area's view permission.
- Functional permissions (`missions.*` with the logbook, tasks, mission units and reports, `patients.*`, `units.*`, `messages.*`, `sketches.*` for the [tactical sketch](../user/sketches.md), `maps.scope_overlays` for the [default overlays and start view of the scope](spa-settings.md#maps), `screens.control` for the [screens](../user/screens.md) of the scope) are held only through a **user function** (`/api/v1/user-functions`), which groups may choose. A function also names the frontend views its sessions may use (desktop, responsive) and the pages of the responsive view (missions, archive, map, reports, messages; `PUT /api/v1/user-functions/{id}/views`), reported by whoami as `views`; they only steer the frontend.

## Sessions

After signing in, a user starts a **session** (`POST /api/v1/sessions` with a function from `GET /api/v1/me/functions` and a mission scope (listed there with its type), null for Global) and sends its ID in `X-Session-ID`. Functional permissions apply only to the data of the session's scope and its [sub scopes](catalogs.md) (the chat: of the session's scope alone; the sketch: drawn in the session's scope alone, read in its sub scopes too); other data answers 404. A user without a function cannot sign in. Sessions end at Log Out, after `SESSION_IDLE_TIMEOUT`, when switched (`PATCH /api/v1/sessions/current`), when ended by someone with `sessions.manage`, or when the user may no longer choose the function. Every change records the session's function and scope next to the user (entity columns `created_function*`, `updated_function*`, … and the audit log). Members of `ADMIN_GROUP` hold every personal permission and may work as the implicit All permissions function (`all`).

## Managing them

| What | Routes | Who |
|---|---|---|
| Permission catalog | `GET /api/v1/permissions` | everyone |
| Permissions of a group | `GET/PUT /api/v1/groups/{id}/permissions` | admin group |
| Permissions of a user | `GET/PUT /api/v1/users/{id}/permissions` | admin group |
| User functions | `GET/POST /api/v1/user-functions`, `GET/PATCH/DELETE …/{id}`, `PUT …/{id}/permissions`, `PUT …/{id}/groups` (the groups that may choose it), `PUT …/{id}/views` | admin group |
| Sessions | `GET /api/v1/sessions` (`sessions.view`), `DELETE /api/v1/sessions/{id}` (own, or any with `sessions.manage`) | |

The UHS create their own user functions, see [Patients and UHS](../user/missions.md#patients-and-uhs).
