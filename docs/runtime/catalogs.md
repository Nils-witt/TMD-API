# Catalogs and scopes

The lists the SPA offers while handling missions. They are readable by every caller and changed at runtime, in the SPA's admin pages or through the API.

| Catalog | Routes | Changed with |
|---|---|---|
| Mission type groups, mission types, logbook types, file types, medical categories, text blocks | `GET/POST /api/v1/{mission-type-groups,mission-types,logbook-types,file-types,medical-categories,text-blocks}`, `GET/PUT/PATCH/DELETE …/{id}` | `catalogs.manage` |
| Mission scopes | `GET/POST /api/v1/scopes`, `GET/PUT/PATCH/DELETE …/{id}` | `scopes.manage` |
| Unit scopes | `GET /api/v1/unit-scopes` (`all=true`), `PUT /api/v1/unit-scopes/{unit_id}` | `units.manage` (functional) |
| UHS | `/api/v1/uhs` | `uhs.manage` |
| Transmission ways | `/api/v1/transmission-ways` | admin group |
| Message tags | `/api/v1/message-tags` | global ones: admin group; a scope's: its sessions |
| Mission settings (required fields) | `GET/PUT /api/v1/mission-settings` | admin group |
| Message settings (chat on or off, priority labels) | `GET/PUT /api/v1/message-settings` | admin group |

The rules:

- **Catalog** names are unique among active entries, ignoring case (mission types: unique within their group). Deleting an entry is a soft delete. Existing references to it are kept, but new references to deleted entries are rejected with 422.
- A mission type with `transport_request` set is offered to the UHS for [transport requests](../user/missions.md#patients-and-uhs).
- A medical category has an optional `parent_id`; there are no cycles, and one with subcategories cannot be deleted.
- A text block has a `text` and an optional `logbook_type_id`: the texts the SPA's logbook `/block` command inserts.
- A mission scope has a `type` (`testing`, `training` or `production`, the default) set on create, which cannot change afterwards. Missions move only between scopes of the same type.
- A mission scope may sit below another one (`parent_id`): sub scopes nest at most 5 levels deep, share their parent's type (a new one takes it by default), and form no cycles. Moving a scope moves its sub scopes with it; a scope with sub scopes cannot be deleted (409). A session in a scope also sees the missions, patients, UHS and units of its sub scopes and may create missions there; the chat and its tags stay each scope's own, and the sketch too: a session reads its sub scopes' sketches (`sub_scopes=true`, see [Tactical sketch](../user/sketches.md)) but draws only in its own. Global is no scope's parent.
- The mission settings' `required_fields` name the fields that must be filled in when a mission is created, besides `occurred_event`: `mission_type`, `callee`, `callee_phone` and the `address_*` and `destination_*` fields. `POST /api/v1/missions` answers 400 naming the missing ones, for every client (static tokens and MCP included). Existing missions, changes of them and the missions of [transport requests](../user/missions.md#patients-and-uhs) are not held to it.
- The chat is off until the admin turns it on: `chat_enabled` of a scope, `global_chat_enabled` of the message settings for Global.
- Unit scopes put units of the units server into mission scopes, see [Missions](../user/missions.md#missions).

The AAO's catalogs are on their own page: [AAO](aao.md).
