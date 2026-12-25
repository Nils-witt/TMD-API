
## Missions

### Mission (`missions`, `mission.go`)

An incident that is being handled. Any node can write it.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| OccurredEvent | `occurred_event` | string | What happened, e.g. "Fire on 3rd floor". Never blank. |
| Status | `status` | MissionStatus | `draft` (initial), `open`, `in-progress`, `done`, `closed`. |
| Tags | `tags` | set of string | Sorted. Concurrent add/remove resolve as add-wins. |
| Type | `mission_type` | MissionTypeRef \| null | The type and sub-type, synced as one value. |
| Address.Street / HouseNumber / City / District / ObjectName | `address_street`, `address_house_number`, `address_city`, `address_district`, `address_object_name` | string | All optional. `ObjectName` is a building or site name. |
| Address.Coordinates | `address_coordinates` | `{"lat","lon"}` \| null | WGS 84, synced as one value. |
| Destination.Street / HouseNumber / City / District / ObjectName / Coordinates | `destination_street`, `destination_house_number`, `destination_city`, `destination_district`, `destination_object_name`, `destination_coordinates` | as Address | Where the mission leads to, e.g. a patient's hospital. All optional. |
| Callee / CalleePhone | `callee`, `callee_phone` | string | The person who called the mission in. |
| ScopeID | `scope` | UUID \| null | → Scope. Null is the implicit Global scope. The SPA sets it on creation from the scope the user selected. |

Rules:
- Any status other than `closed` can be set from any other status.
  `closed` locks the mission, once it is changed from draft to any other status it cannot be changed back to draft.

**Relations:**
- → MissionType and MissionSubType, optional (via `Type`).
- → Scope, optional (via `ScopeID`).
- ← LogEntry, LogFile, Task, MissionUnit (via their mission field).

### MissionTypeGroup (`mission_type_groups`, `catalog.go`)
A group of mission types, e.g. "Fire", "Rescue"
| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| Name | `name` | string | The name of the mission type group. unique. |

### Scope (`scopes`, `catalog.go`)
A mission scope, e.g. a site or an event that missions are handled for. A
mission without one is in the implicit Global scope, which has no row. Not
to be confused with the `scope` of a DashboardLayout. Table `scopes`, changed
by the admin group.
| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| Name | `name` | string | Unique case-insensitively among active scopes. |
| ChatEnabled | `chat_enabled` | bool | The chat is on in the scope (default false; Global's flag is in MessageSettings). |
| Type | `type` | enum | What the scope is used for: `testing`, `training` or `production` (default the parent's type, `production` at the top level; migration `00050`). Set on create; it cannot change afterwards. |
| ParentID | `parent` | UUID \| null | → Scope it sits below (migration `00057`); null at the top level. The parent is an active scope of the same type, no cycles, at most 5 levels (`MaxScopeDepth`). A scope with active sub scopes cannot be deleted. |

A session in a scope also sees the missions, patients, UHS and units of its
sub scopes (SQL function `scope_subtree`); messages, message tags and the
sketch stay each scope's own. Global is no scope's parent.

**Relations:**
- → Scope, optional (via `ParentID`); ← Scope (sub scopes).
- ← Mission (via `ScopeID`).
- ← Message, MessageTag (via `ScopeID`).

### MissionType (`mission_types`, `catalog.go`)
A type of mission, e.g. "Fire", "Rescue", "Traffic Accident".

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| Name | `name` | string | The name of the mission type. |
| GroupID | `group_id` | UUID | → MissionTypeGroup. |
| Description | `description` | string | When to pick the type; empty if none. |
| TransportRequest | `transport_request` | bool | Offered to UHS functions for transport requests. Default false. |

**Relations:**
- ← Mission (via `Type`).
- → MissionTypeGroup (via `GroupID`).

### LogEntry (`log_entries`, `logbook.go`)

An immutable entry in a mission's logbook. Because entries never change,
concurrent writes never conflict. An entry can only be *revoked*: the
revoke reason is written, then the entry is deleted.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| MissionID | `mission` | UUID | → Mission (mission field). |
| TypeID | `type_id` | UUID | → LogbookType. Zero means a free-text type. |
| Text | `text` | string | Required. |
| CreatedBy | `created_by` | string | Optional. |
| Sender / Receiver | `sender`, `receiver` | string | Optional, e.g. the parties to a radio message. |
| CreatedAt / DeletedAt | — | time | `DeletedAt` is the revocation time. |
| RevokeReason | `revoke_reason` | string | Written just before the delete. |
| RevokedBy | `revoked_by` | string | Written with `RevokeReason`. |

Entry text can mention units as `@{uuid}` (the `/unit` command). In
exports these mentions resolve through `MissionReport.UnitNames`.

**Relations:**
- → Mission
- → LogbookType
- ← LogFile

### LogbookType (`logbook_types`, `catalog.go`)
A type of logbook entry, e.g. "Radio", "Dispatch", "Status Update"
| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| Name | `name` | string | The name of the logbook type. unique.

### TextBlock (`text_blocks`, `textblock.go`)
An admin defined text the logbook's `/block` command inserts into an entry,
e.g. "Arrived on scene" (migration `00051`).

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| Name | `name` | string | Shown in the picker; unique (case-insensitive), at most 200 characters. |
| Text | `text` | string | Inserted as is; may span lines; at most 10000 characters. |
| LogbookTypeID | `logbook_type` | UUID | Optional → LogbookType the entry form selects with the block. |

**Relations:**
- → LogbookType (via `LogbookTypeID`).

### LogFile (`log_files`, `logbook.go`)

A file attached to a log entry. It is written together with its entry, it
is immutable, and it can only be revoked or pinned to its mission. The file content is a **blob**
addressed by `Digest` (the lowercase hex SHA-256), synced separately from
the fields.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| MissionID | `mission` | UUID | → Mission (mission field). |
| EntryID | `entry` | UUID | → LogEntry. |
| Name | `name` | string | File name without a directory. |
| ContentText | `content_text` | string | Optional text rendering, e.g. a transcript. |
| TypeID | `type` | string / UUID | → FileType (key snapshot plus ID). |
| MediaType | `media_type` | string | MIME type. |
| Size | `size` | int64 | |
| Digest | `digest` | Digest | → blob. |
| Pinned | `pinned_at`, `pinned_by` | time, string | Optional. Pinned to the mission for every user (migration `00016`). |
| CreatedBy | `created_by` | string | Optional. |
| CreatedAt / DeletedAt | — | time | `DeletedAt` is the revocation time. |

### FileType (`file_types`, `catalog.go`)
A type of file, e.g. "Image", "Video", "Transcript".

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| Name | `name` | string | The name of the file type. unique. |


### Task (`tasks`, `task.go`)

Something to be done within a mission, either at a scheduled time or
without one. Any node can write tasks. Tasks are **never deleted**.
Archiving hides a task and can be undone.

An **action task** carries an action (`taskaction.go`), set only by a workflow
(`create_task` with `webhook_url`) and never changed. `POST /tasks/{id}/execute`
runs it once: a successful run marks the task done for good (no undo, no
re-run, no manual done); a failed run keeps it open for another try. Each run
is logged in the mission's logbook. The only kind so far is `webhook`; secret
header values live in `task_action_secrets` (no audit, never returned).

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| MissionID | `mission` | UUID | → Mission (mission field). |
| Name | `name` | string | Required, ≤ 200 characters. |
| Description | `description` | string | ≤ 5000 characters. |
| ScheduledAt | `scheduled_at` | RFC 3339 \| null | |
| CreatedBy | `created_by` | string | |
| DoneAt / DoneBy | `done_at`, `done_by` | time / string | Toggled. `null`/`""` while the task is not done. |
| ArchivedAt / ArchivedBy | `archived_at`, `archived_by` | time / string | Reversible. |
| Action | `action` | `{kind, params}` \| null | Workflow-set, immutable (trigger `task_action_final`). |
| ActionRun | `action_run` | `{status, at, by, finished_at, http_status, error}` \| null | The last run: `running`, `succeeded` (final) or `failed`. |
| CreatedAt / UpdatedAt | — | time | |

## Reports


### MissionUnit (`mission_units`, `missionunit.go`)

A unit of the units server assigned to a mission. A unit is on **at most one
mission at a time** (a partial unique index on `unit_id` of the current
assignments). Assignments are **never deleted**: releasing one keeps it as
history. Closing a mission releases its units (trigger
`missions_release_units`).

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| MissionID | `mission` | UUID | → Mission. |
| UnitID | `unit_id` | string | The unit's ID on the units server. |
| UnitName / UnitCallSign / UnitFunction | `unit_name`, `unit_call_sign`, `unit_function` | string | Snapshot from the assignment; the function is the tactical name's function code. |
| ReleasedAt / ReleasedBy | `released_at`, `released_by` | timestamp \| null, string | Null and empty while assigned. |
| AaoAssigned | `aao_assigned` | bool | Assigned through the AAO (`POST /api/v1/missions/{id}/aao-assign`). Default false. |
| AaoSubstitutes | `aao_substitutes` | UUID \| null | → UnitType the unit stood in for when the AAO assigned it as a substitute; the proposal counts the unit for that type. |

### UnitScope (`unit_scopes`, `unitscope.go`)

The mission scope a unit of the units server belongs to. A unit has **at most
one** (a partial unique index on `unit_id`). Without a row, it is in the
implicit Global scope: moving it there soft-deletes the row. Rows whose scope
was deleted are not listed, so those units count as Global.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| UnitID | `unit_id` | string | The unit's ID on the units server; ≤ 200 characters. |
| ScopeID | `scope` | UUID | → Scope; must be active when set. |

### ExportTemplate (`export_templates`, `report.go`)
A template the admin group writes to render a mission as PDF: the pongo2
(Jinja-like) source of the body of an HTML page. The migration seeds
"Mission report". Every caller reads the templates and prints missions with
them.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| Name | `name` | string | Not blank, ≤ 200 characters. Not unique. |
| Source | `source` | string | Must compile; ≤ 512 KiB. It cannot load other templates or files. |
| Embeds.Logbook / Tasks / Files / RevokedFiles | `embed_logbook`, `embed_tasks`, `embed_files`, `embed_revoked_files` | bool | Attach `logbook.json`, `tasks.json`, the logbook's files, revoked files too. |
| Embeds.FileTypes | `export_template_file_types` | UUID[] | ≤ 100 active file types (→ FileType) of the files attached; empty: every type. |
| Embeds.MediaTypes | `embed_media_types` | string[] | ≤ 50 lowercase media types or `type/*`; empty: every media type. |
| SignatureFields | `export_template_signature_fields` | `[{"name","label","user_id","required"}]` | ≤ 20, in order; `name` unique, 1–64 of `A–Z a–z 0–9 - _`; `label` 1–200 characters; `user_id` → User or null for anyone. |

The template variables (`MissionReport.Context`, `missionreport.go`); times
are shown in `REPORT_TIME_ZONE`, users by their display name:

- `mission`: `id`, `event`, `status`, `status_label`, `tags`, `type` and
  `type_group` (`id`, `name`; null for none), `scope` (`id`, `name`; null
  for the Global scope), `address` (`street`,
  `house_number`, `city`, `district`, `object_name`, `latitude`,
  `longitude`, `text`), `callee`, `callee_phone`, `created_by`,
  `created_at`, `updated_by`, `updated_at`;
- `entries`, oldest first, revoked ones included: `id`, `number`,
  `created_at`, `type` (null for free text), `text`, `created_by`, `sender`,
  `receiver`, `revoked`, `revoked_at`, `revoke_reason`, `revoked_by`,
  `files`;
- `files`, the files of every entry: `id`, `entry_id`, `name`, `type`,
  `media_type`, `size`, `content_text`, `created_by`, `created_at`,
  `revoked`, `revoked_at`, `revoke_reason`, `revoked_by`, `is_image`,
  `data_uri` (the content of an active image, else empty);
- `tasks`, not archived, scheduled ones first by time: `id`, `name`,
  `description`, `scheduled_at`, `done`, `done_at`, `done_by`, `created_by`,
  `created_at`;
- `exported_at`, `exported_by`;
- `is_intermediate`: true for an intermediate report, false for a final
  one, so a template can leave out what belongs only in a final report;
- `embeds`: the files the PDF attaches (`name`, `media_type`, `size`), so a
  page can list them.

The function `signature("name")` places the box of a signature field, once;
the fields it does not place follow the page in a "Signatures" section. In a
final report's PDF each box carries an empty digital signature field (the
page links the box to `https://signature.tmd.invalid/<name>`, and the link
is replaced by the field); an intermediate report shows the boxes only.

Embedded files (at most 64 MiB in all) are named `<entry number>-<file
name>`, with every character but letters, digits, `.`, `-` and `_` replaced.

### Report (`reports`, `report.go`)
A PDF an export template rendered of a done or closed mission, stored with the
data it was rendered from. Reports are **never deleted**. The admin group sees
every report; anyone else the reports they created, sign as a user, or that
are shared with them or one of their groups (others get 404). The creator or
the admin group uploads the signed PDF once and changes the shares.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| MissionID | `mission` | UUID | → Mission; done or closed when made. |
| TemplateID | `template` | UUID | → ExportTemplate. |
| PDFDigest / PDFSize | `pdf_digest`, `pdf_size` | Digest / int64 | → blob (`BLOB_DIR`). |
| Data | `data` | JSON | The template variables, without image content. |
| Embedded | `embeds` | `[{"name","media_type","size","digest"}]` | The files the PDF attaches, as the template selected them. |
| SignatureFields | `report_signature_fields` | `[{"name","label","user_id","required","signed","signer_name","signed_at"}]` | The template's fields when the report was made; `signed`, `signer_name` (≤ 255 characters) and `signed_at` as the signed PDF records them. |
| Signed.Digest / Size | `signed_digest`, `signed_size` | Digest / int64 \| null | → blob of the signed PDF. |
| Signed.Signatures | `report_signatures` | `[{"user_id","name","signed_at"}]` \| null | 1–32, taken from the signed fields if none are given; each names a user (`users.id`, enabled) or an external signer (`name`, ≤ 255 characters), signed between the report's creation and now. |
| Signed.Note | `signed_note` | string \| null | ≤ 4000 characters. |
| Signed.UploadedBy / UploadedAt | `signed_by`, `signed_at` | string / time \| null | Username of the uploader. |
| SharedUsers | `report_shared_users` | UUID[] | ≤ 64; users who may read it (enabled when added). |
| SharedGroups | `shared_groups` | string[] | ≤ 32 group names (≤ 200 characters), matched against `Principal.Groups`. |

**Relations:**
- → Mission, ExportTemplate. Reports stay visible after either is deleted.
- → User (via `report_signatures.user_id`, `report_shared_users.user_id` and `report_signature_fields.user_id`).

## AAO

### UnitType (`unit_types`, `aao.go`)
A kind of unit the AAO asks for, e.g. "RTW".

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| Name | `name` | string | ≤ 200 characters; unique (case-insensitive) among active types. |
| Description | `description` | string | ≤ 2000 characters. |
| FunctionCode | `function_code` | string | ≤ 200 characters; unique among active types. A unit has the type whose code equals the function code of its tactical name. |

### AaoRule (`aao_rules`, `aao.go`)
The unit types a mission of one mission type needs.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| MissionTypeID | `mission_type` | UUID | → MissionType; at most one active rule per type. Deleting the type deletes the rule. |
| MaxDistanceM | `max_distance_m` | int \| null | Meters; bounds every proposed unit. Null for no limit. |
| Description | `description` | string | ≤ 2000 characters. |
| Items | `aao_rule_items` | AaoRuleItem[] | ≤ 100, replaced as a whole on update. |

### AaoRuleItem (`aao_rule_items`, `aao.go`)

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| RuleID | `rule` | UUID | → AaoRule. |
| UnitTypeID | `unit_type` | UUID | → UnitType; once per rule. |
| Count | `count` | int | 1-999. |
| Position | `position` | int | The order the proposal fills the items in. |

### AaoSubstitution (`aao_substitutions`, `aao.go`)
One unit of type SubstituteID may stand in for one unit of type UnitTypeID.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| RuleID | `rule` | UUID \| null | → AaoRule; null for a global substitution, used after the rule's own. |
| UnitTypeID | `unit_type` | UUID | → UnitType that is missing. |
| SubstituteID | `substitute` | UUID | → UnitType that stands in; not UnitTypeID. The pair is unique per rule (and globally). |
| Priority | `priority` | int | 0-9999; lower first. |

### AaoSettings (`aao_settings`, `aao.go`)
A singleton.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ProposableStatuses | `proposable_statuses` | int[] | FMS statuses a unit must have to be proposed: 1-4 and 6-8. `[1, 2]` before the first change. |

## Maps

### MapStyle (`map_styles`, `mapstyle.go`)
A basemap the SPA's map widgets can show: a MapLibre style JSON. The migration
seeds the basemap.de Color (default), Gray and Black and white styles.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | Map widgets name their style by it. |
| Name | `name` | string | Unique (case-insensitive) among active styles. |
| URL | `url` | string | Absolute `https://` URL without credentials, ≤ 2048 characters; loaded by the browser. |
| IsDefault | `is_default` | bool | At most one; making a style the default clears the others. |

### WMTSLayer (`wmts_layers`, `wmtslayer.go`)
A layer of a public WMTS server the SPA's maps offer as an overlay. The browser
loads the tiles itself; the API never calls the server.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | Default overlays and screens name the layer by it. |
| Name | `name` | string | Unique (case-insensitive) among active layers. |
| Description | `description` | string | |
| CapabilitiesURL | `capabilities_url` | string | Absolute `https://` URL without credentials, ≤ 2048 characters. |
| Layer | `layer` | string | Its identifier in the capabilities. |
| TileURL | `tile_url` | string | As CapabilitiesURL, with `{z}` (or `{zz}`, in two digits), `{x}` and `{y}` in Web Mercator. |
| TileSize | `tile_size` | int | 256 or 512 pixels. |
| MinZoom, MaxZoom | `min_zoom`, `max_zoom` | int | 0-24, in order. |
| Bounds | `west`, `south`, `east`, `north` | double precision | Degrees, not across the antimeridian. |
| Attribution | `attribution` | string | Plain text. |

The other overlays are not stored: they are the maps of the tile server, which the SPA
loads itself (at the TilesURL of ServiceURLs, else `tilesBaseUrl` in its `config.json`). The tile server decides who
sees which map.

### ScopeMapSettings (`scope_map_settings`, `mapsettings.go`)
The default overlays and start view of a mission scope, set by a function
holding `maps.scope_overlays` in a session of the scope (`/api/v1/scope-map-settings`).
At most one active row per scope, holding at least one of the two; deleting it
lets the scope inherit both again. Each is inherited on its own: a scope
without its own takes its nearest parent's; a tree without one takes the
global map settings' `default_overlays`, and no view (each map its own).

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ScopeID | `scope` | UUID | The mission scope; Global has none (its defaults are the map settings). |
| DefaultOverlays | `default_overlays` | string[] | Tile server map UUIDs, trimmed, deduplicated, in order, ≤ 64; empty is no overlays, NULL inherits. |
| DefaultView | `default_latitude`, `default_longitude`, `default_zoom` | float × 3 | The start view: latitude −90…90, longitude −180…180, zoom 0…22; all three or none (NULL inherits). |

## Messages

### Message (`messages`, `message.go`)
A chat message written within a mission scope from the sender's session
function to one or more receiving functions. Text, sender, receivers and
priority never change (a trigger enforces it); only the tags do. Never
deleted; kept until its scope is.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| ScopeID | `scope` | UUID | The sender's session scope; null for Global. |
| SenderFunctionID | `sender_function_id` | string | The session's function: → UserFunction, or `all` (stored as null). The sending user is `created_by`. |
| SenderFunctionName | `sender_function_name` | string | The function's name when sent. |
| Priority | `priority` | int | 1 (I, highest) to 4 (IV); labels in MessageSettings. |
| Text | `text` | string | Not blank, ≤ 4000 characters. |
| TagIDs | `message_tag_links` | UUID[] | ≤ 20 MessageTags, global or of the scope, in order (`position`); a deleted one may stay. |
| TransmissionWayID | `transmission_way` | UUID | Optional; an active TransmissionWay when sent. Never changes. |
| Origin | `origin` | string | Optional free text (migration `00040`), trimmed, ≤ 200 characters; '' for none. Never changes. |
| Receivers | `message_receivers` | MessageReceiver[] | At least one To; see below. |

### MessageReceiver (`message_receivers`, `message.go`)
A function a message is addressed to: To (acknowledges) or CC (for
information). A child table without meta of its own, inserted with the
message and never deleted; the audit log records it under the message's ID.
Functions with `always_cc` are added as CC to every message unless they are
the sender or already receivers.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| MessageID | `message` | UUID | Primary key with `function`, so a function is To or CC, never both. |
| FunctionID | `function` | UUID | A function with `can_receive_messages`; never `all`. |
| FunctionName | `function_name` | string | The name when sent. |
| Kind | `kind` | string | `to` or `cc`. |
| AcknowledgedAt / AcknowledgedBy | `acknowledged_at` / `acknowledged_by` | time / string | Set once by a session of a To function (the username); a trigger allows nothing else. |

### MessageTag (`message_tags`, `message.go`)
A tag messages can be given. A global tag is offered in every scope and
changed by the admin group only; a scope tag belongs to one scope (null for
Global) and is changed by its sessions with `messages.view`. Soft-deleted:
messages keep showing it.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| Name | `name` | string | ≤ 100 characters; unique case-insensitively among the active global tags, and among each scope's. |
| Color | `color` | string | `#rrggbb`, lower case. |
| Global | `global` | bool | Then `scope` is null. |
| ScopeID | `scope` | UUID | The scope of a scope tag; null for Global. |

### TransmissionWay (`transmission_ways`, `catalog.go`)
How a message was transmitted besides the chat. A name-only catalog
(migration `00039`) changed by the admin group, seeded with Tetra, Email and
Melder. Soft-deleted: messages keep showing its name.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| Name | `name` | string | Unique case-insensitively among the active ways. |

### ServiceURLs (`service_urls`, `serviceurls.go`)
A single row, created on the first change, changed by the admin group
(`/api/v1/service-urls`), readable by every caller: where the SPA finds the
services it calls itself. Each URL is empty (the SPA keeps its config.json's)
or an absolute https URL (http only for loopback hosts) without credentials,
query or fragment, trimmed and without trailing slashes, ≤ 2048 characters.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| AddressURL | `address_url` | string | address-serv for OIDC sessions. |
| MTLSAddressURL | `mtls_address_url` | string | address-serv behind the mTLS proxy; empty is AddressURL. |
| TilesURL | `tiles_url` | string | The tile server (TMD-Tiles) for OIDC sessions. |
| MTLSTilesURL | `mtls_tiles_url` | string | The tile server behind the mTLS proxy; empty is TilesURL. |

### MissionSettings (`mission_settings`, `missionsettings.go`)
A single row, created on the first change, changed by the admin group.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| RequiredFields | `required_fields` | string[] | The fields that must be filled in when a mission is created, besides `occurred_event` (default none). Existing missions, changes of them and the missions of transport requests are not held to it. |

### MessageSettings (`message_settings`, `message.go`)
A single row, created by the migration, changed by the admin group.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| PriorityLabels | `priority_labels` | string[4] | Display labels of the priorities 1-4 (default I, II, III, IV). |
| GlobalChatEnabled | `global_chat_enabled` | bool | The chat is on in the Global scope. |

UserFunction gains `can_receive_messages` and `always_cc` (which needs
`can_receive_messages`).

## Sketches

The tactical sketch drawn on the SPA's map, one per mission scope (Global
without one), migration `00055`. Shape and group IDs are chosen by the
client. Writes go through one transaction per scope, which also records the
history and the timeline.

### SketchShape (`sketch_shapes`, `sketch.go`)

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUID | Chosen by the client; reused when a deleted shape comes back. |
| ScopeID | `scope` | UUID \| null | → Scope; null is Global. |
| GroupID | `group_id` | UUID \| null | → SketchGroup. |
| Name | `name` | string | At most 200 characters. |
| Kind | `kind` | enum | `point`, `line`, `polygon`, `rectangle`, `circle`, `freehand`, `sign`. |
| Geometry | `geometry` | GeoJSON | WGS 84; Point (point, sign), LineString (line) or Polygon (the others); at most 10000 positions. |
| Color | `color` | string | `#rrggbb`, lower case. |
| Fill | `fill` | bool | Areas only. |
| Radius | `radius` | float \| null | Metres; circles only (and always for them). |
| Sign | `sign` | object \| null | The taktische-zeichen parts; signs only (and always for them). |

### SketchGroup (`sketch_groups`, `sketch.go`)

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUID | Chosen by the client. |
| ScopeID | `scope` | UUID \| null | → Scope. |
| ParentID | `parent_id` | UUID \| null | → SketchGroup; never a cycle. Deleting a group moves its contents into its parent. |
| Name | `name` | string | At most 80 characters. |

### Sketch history and timeline (`sketch_history`, `sketch_timeline`)

Plain tables, not entities and not audited: `id`, `scope`, `description`,
`changes` (JSON, at most 100 changes), `created_at`, `updated_at`,
`created_by` (with `created_by_id`). A history entry has the `action`; a
timeline point has `sealed`, `shape_count`, `group_count` and the `snapshot`
of the whole sketch. Each scope keeps its last 200 entries and 100 points.

## Automation

### Workflow (`workflows`, `workflow*.go`)
A no-code rule the workers run on their own (`cmd/api-worker`,
`usecase.WorkflowInboxHandler`), ported from
missioncontroller without its unit nodes. Admin group only.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| Name | `name` | string | Unique (case-insensitive) among active workflows, ≤ 200 characters. |
| Enabled | `enabled` | bool | A new workflow is enabled unless `enabled` is false. |
| Graph | `graph` | WorkflowGraph JSON | Validated on every write and stored with its node parameters in their canonical form, defaults included. |

`WorkflowGraph {nodes, edges}`:
- `{id, kind, params, position{x,y}}` nodes, exactly one of them a trigger.
  Nodes the trigger does not reach are kept as drafts and never run.
- `{from, port, to}` edges. A port has at most one edge, no edge enters the
  trigger, and the graph has no cycles.

Node kinds (`GET /api/v1/workflows/catalog`):
- **Triggers:** `mission_created`, `mission_status_changed`, `task_created`,
  `task_done`, `task_undone`, `task_due`
- **Filters** (ports `true`/`false`): `compare`, `mission_status`,
  `mission_has_tag`
- **Actions** (ports `next`/`error`): `set_mission_status`, `update_mission`,
  `add_mission_tag`, `remove_mission_tag`, `load_mission`, `add_log_entry`,
  `create_task`, `set_variable`

A run carries a context (`workflow`, `trigger`, `steps.<node id>`,
`vars.<name>`) that parameters read through refs and `{{path}}` templates.
Actions go through the mission, logbook and task use cases, as the actor
`workflow:<name>` holding every permission, so they leave audit entries like
users' changes. A log entry's sender is `Workflow <name>`.

Every write transaction that may start workflows writes a row to the
worker inbox (`worker_inbox`, below) before it commits, and hands the row's
id to the workers over a Redis stream once committed. FMS status changes are
written by the API instances following the units server, and due tasks by
the worker holding the `workflow-due` lease. A task is due when its
`scheduled_at`, set to a future time, comes while it is neither done nor
archived and its mission is not closed. Times that pass while no worker
runs are skipped beyond a minute. A run is not retried; runs that start one
another stop after 8.

### Worker inbox (`worker_inbox`, `worker_inbox_runs`, `inbox.go`)
Plain tables, not entities: no audit entries, no soft delete. A row is an
event that may start workflows: its kind (`workflow.<trigger>`), a JSON
snapshot of the event, the actor and cascade depth of the change, an order
key (the mission or unit, whose rows run one after the other) and a dedup
key (rows written twice for one event, e.g. by two instances, are one).
A worker claims a row (`claimed`, until `claimed_until`, renewed while it
runs), plans one run per matching workflow in `worker_inbox_runs`, runs the
runs not yet succeeded, and deletes the row once every run succeeded. A run
that fails leaves the row `failed` with its runs' steps and errors; failed
rows are deleted after `WORKER_FAILED_RETENTION`. Rows whose id was not
handed over, or whose worker died, are found by each worker's scan every
`WORKER_STALE_INTERVAL` and at start.

## Dashboard

### Layout (`dashboard_layouts`, `layout.go`)
A dashboard layout of the SPA. Global layouts are seen by everyone, group
layouts by the members of their groups; both are changed by the admin group; user layouts exist only for their owner (others
get 404). The admin group manages every layout: it lists all of them with
`GET /api/v1/layouts?all=true` and may change or delete other users' ones.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| Name | `name` | string | Not blank, ≤ 200 characters. Not unique. |
| Scope | `scope` | `global` / `group` / `user` | `user` by default. Only the admin group creates global or group layouts, changes them, or changes the scope. |
| Owner | `owner` | string | Normalised username of a user layout, `null` otherwise. Follows the scope: cleared when a layout is made global or a group layout, the admin's own when one is made a user layout. |
| Groups | `groups` | string[] | Group names (`Principal.Groups`) a `group` layout is shared with: its members see it. Sorted, unique, 1–32 for `group`, empty for the other scopes. Changed by the admin group only. |
| Monitors | `monitors` | JSON array | 1–32 objects, each with a unique string `id` and a `widgets` array; the rest is kept as sent. |
| Channels | `channels` | JSON array | ≤ 64 objects whose `monitors` name monitors of the layout. `[]` by default. |

### Preferences (`user_preferences`, `layout.go`)
Per-user settings of the SPA, served at `/api/v1/me/preferences` for the
caller only. Keyed by the normalised username (not `users.id`), so callers
without a synced user have them too. The row is created on the first change.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| DefaultLayoutID | `default_layout_id` | UUID / null | A layout the user sees (global or theirs); `null` for the SPA's built-in layout. A layout that is deleted or no longer visible to the user reads as `null`. |
