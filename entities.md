
## Missions

### Mission (`mission`, `mission.go`)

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

### MissionTypeGroup (`mission_type_group`, `missiontypegroup.go`)
A group of mission types, e.g. "Fire", "Rescue"
| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| Name | `name` | string | The name of the mission type group. unique. |

### Scope (`scope`, `catalog.go`)
A mission scope, e.g. a site or an event that missions are handled for. A
mission without one is in the implicit Global scope, which has no row. Not
to be confused with the `scope` of a DashboardLayout. Table `scopes`, changed
by the admin group.
| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| Name | `name` | string | Unique case-insensitively among active scopes. |
| ChatEnabled | `chat_enabled` | bool | The chat is on in the scope (default false; Global's flag is in MessageSettings). |

**Relations:**
- ← Mission (via `ScopeID`).
- ← Message, MessageTag (via `ScopeID`).

### MissionType (`mission_type`, `missiontype.go`)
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

### LogEntry (`log_entry`, `logentry.go`)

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
| RevokedBy / RevokedByRole | `revoked_by`, `revoked_by_role` | string / RoleRef | |

Entry text can mention units as `@{uuid}` (the `/unit` command). In
exports these mentions resolve through `MissionReport.UnitNames`.

**Relations:**
- → Mission
- → LogbookType
- ← LogFile

### LogbookType (`logbook_type`, `logbooktype.go`)
A type of logbook entry, e.g. "Radio", "Dispatch", "Status Update"
| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| Name | `name` | string | The name of the logbook type. unique.

### LogFile (`log_file`, `logfile.go`)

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

### FileType (`file_type`, `filetype.go`)
A type of file, e.g. "Image", "Video", "Transcript".

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| Name | `name` | string | The name of the file type. unique. |


### Task (`task`, `task.go`)

Something to be done within a mission, either at a scheduled time or
without one. Any node can write tasks. Tasks are **never deleted**.
Archiving hides a task and can be undone.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| MissionID | `mission` | UUID | → Mission (mission field). |
| Name | `name` | string | Required, ≤ 200 characters. |
| Description | `description` | string | ≤ 5000 characters. |
| ScheduledAt | `scheduled_at` | RFC 3339 \| null | |
| CreatedBy / CreatedByRole | `created_by`, `created_by_role` | string / RoleRef | |
| DoneAt / DoneBy | `done_at`, `done_by` | time / string | Toggled. `null`/`""` while the task is not done. |
| ArchivedAt / ArchivedBy | `archived_at`, `archived_by` | time / string | Reversible. |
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

### ExportTemplate (`export_template`, `report.go`)
A template the admin group writes to render a mission as PDF: the pongo2
(Jinja-like) source of the body of an HTML page. The migration seeds
"Mission report". Every caller reads the templates and prints missions with
them.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| Name | `name` | string | Not blank, ≤ 200 characters. Not unique. |
| Source | `source` | string | Must compile; ≤ 512 KiB. It cannot load other templates or files. |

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
  one, so a template can leave out what belongs only in a final report.

### Report (`report`, `report.go`)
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
| Signed.Digest / Size | `signed_digest`, `signed_size` | Digest / int64 \| null | → blob of the signed PDF. |
| Signed.Signatures | `signatures` | `[{"user_id","name","signed_at"}]` \| null | 1–32; each names a user (`users.id`, enabled) or an external signer (`name`, ≤ 255 characters), signed between the report's creation and now. |
| Signed.Note | `signed_note` | string \| null | ≤ 4000 characters. |
| Signed.UploadedBy / UploadedAt | `signed_by`, `signed_at` | string / time \| null | Username of the uploader. |
| SharedUsers | `shared_users` | UUID[] | ≤ 64; users who may read it (enabled when added). |
| SharedGroups | `shared_groups` | string[] | ≤ 32 group names (≤ 200 characters), matched against `Principal.Groups`. |

**Relations:**
- → Mission, ExportTemplate. Reports stay visible after either is deleted.
- → User (via `signatures[].user_id` and `shared_users`).

## Maps

### MapStyle (`map_style`, `mapstyle.go`)
A basemap the SPA's map widgets can show: a MapLibre style JSON. The migration
seeds the basemap.de Color (default), Gray and Black and white styles.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | Map widgets name their style by it. |
| Name | `name` | string | Unique (case-insensitive) among active styles. |
| URL | `url` | string | Absolute `https://` URL without credentials, ≤ 2048 characters; loaded by the browser. |
| IsDefault | `is_default` | bool | At most one; making a style the default clears the others. |

Overlays (`/api/v1/overlays`) are not stored: they are the maps of the tile
server configured by `TILESERVER_URL`, proxied with its token.

### OverlayAccess (`overlay_access`, `overlay.go`)
Who may see an overlay besides the admin group, granted by it
(`/api/v1/overlay-access`). An overlay without one is seen by the admin group
only; with one, also by every caller (`everyone`) or by the users and groups
listed, in `/api/v1/overlays` and its bounds and tiles (404 for others).
Revoking it deletes the row.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| OverlayID | `overlay_id` | UUID | The tile server's map; unique among active rows, not checked against the tile server. |
| Everyone | `everyone` | bool | Every caller may see it. |
| Users | `users` | UUID[] | ≤ 256 users (`users.id`, enabled when added). |
| Groups | `groups` | string[] | ≤ 64 group names (≤ 200 characters), matched against `Principal.Groups`. |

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
| SenderKind | `sender_kind` | string | `function`, or `email` for a message imported from mail (migration `00041`). |
| SenderFunctionID | `sender_function_id` | string | The session's function: a UUID or `all`; null for `email`. The sending user is `created_by` (`system` for imported mail). |
| SenderFunctionName | `sender_function_name` | string | The function's name when sent, or the mail's From name ('' without one). |
| SenderAddress | `sender_address` | string | The mail's From address for `email`, else ''. |
| Priority | `priority` | int | 1 (I, highest) to 4 (IV); labels in MessageSettings. Mail is imported at IV. |
| Subject | `subject` | string | A mail's subject, ≤ 500 characters; '' for chat messages. |
| Text | `text` | string | Not blank, ≤ 4000 characters. |
| TagIDs | `tags` | UUID[] | ≤ 20 MessageTags, global or of the scope; a deleted one may stay. |
| TransmissionWayID | `transmission_way` | UUID | Optional; an active TransmissionWay when sent. Never changes. |
| Origin | `origin` | string | Optional free text (migration `00040`), trimmed, ≤ 200 characters; '' for none. Never changes. |
| Receivers | `message_receivers` | MessageReceiver[] | At least one To (a mail may have CC receivers only); see below. |
| Files | `message_files` | MessageFile[] | A mail's attachments; see below. |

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

### MessageSettings (`message_settings`, `message.go`)
A single row, created by the migration, changed by the admin group.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| PriorityLabels | `priority_labels` | string[4] | Display labels of the priorities 1-4 (default I, II, III, IV). |
| GlobalChatEnabled | `global_chat_enabled` | bool | The chat is on in the Global scope. |

UserFunction gains `can_receive_messages` and `always_cc` (which needs
`can_receive_messages`).

### MessageFile (`message_files`, `message.go`)
An attachment of a message imported from mail (migration `00041`): a child
table without meta, inserted with the message and never changed. The
content is in the blob store by its SHA-256, like log files.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | `id` | UUIDv7 | |
| MessageID | `message` | UUID | With `position`, the order in the mail. |
| Filename | `filename` | string | Without directories, ≤ 255 characters; `attachment-<n>` when the mail names none. |
| ContentType | `content_type` | string | The part's media type. |
| Digest / Size | `digest` / `size` | string / int | The blob. |

## Mail import

### ImapAccount (`imap_accounts`, `imap.go`)
A mailbox the API fetches new mail from (migration `00041`), managed with
`imap.manage`. Soft-deleted; its mail log stays.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| Name | `name` | string | ≤ 100 characters, unique case-insensitively among the active accounts. |
| Enabled | `enabled` | bool | Enabling a disabled account starts the import over at that time. |
| Host / Port | `host` / `port` | string / int | Port defaults to 993 for `tls`, else 143. |
| TLSMode | `tls_mode` | string | `tls`, `starttls` or `none`. |
| SkipVerify | `skip_verify` | bool | Do not verify the server certificate. |
| Username | `username` | string | LOGIN, or SASL PLAIN when offered. |
| Folder | `folder` | string | Default `INBOX`; changing it starts the import over. |
| PollInterval | `poll_interval` | int (s) | 10 s – 24 h, used when the server lacks IDLE. |
| ScopeID | `scope` | UUID | The scope messages are written in; null for Global. |
| Password | `imap_account_secrets` | AES-256-GCM | Write-only (`password_set`), sealed with `SECRET_ENCRYPTION_KEY` and the account ID; a plain table without audit trigger. |
| State | `imap_account_state` | | A plain table written by the fetching instance: folder, `baseline_at` (only mail that arrived since is imported), `uidvalidity`, `last_uid` (reset when UIDVALIDITY changes), `last_fetch_at`, `connected` / `connected_since`, `last_error`. |

### FunctionEmailAddress (`function_email_addresses`, `imap.go`)
An email address of a user function: mail to it becomes a message to the
function. Soft-deleted with its function.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| FunctionID | `function` | UUID | An active user function. |
| Address | `address` | string | A bare address, lower case, ≤ 254 characters; unique among the active addresses. |

### InboundEmail (`inbound_emails`, `imap.go`)
A mail fetched from an account, logged once per account, UIDVALIDITY and
UID.

| Field | Stored as | Type | Notes |
|---|---|---|---|
| ID | entity ID | UUIDv7 | |
| AccountID | `account` | UUID | |
| MessageIDHeader, FromAddress, FromName, To, Cc, Subject, SentAt | | | As parsed from the mail. |
| RawDigest / Size | `raw_digest` / `size` | string / int | The .eml in the blob store; null for `too_large`. |
| Status | `status` | string | `imported`, `partial` (some functions left out), `unmatched` (no address matched; left unread), `failed`, `too_large`. |
| Reason | `reason` | string | Why it was partial, unmatched or failed. |
| UID / UIDValidity | `imap_uid` / `imap_uidvalidity` | int | |
| MessageID | `message` | UUID | The message, set for `imported` and `partial`. |

## Automation

### Workflow (`workflow`, `workflow*.go`)
A no-code rule the API runs on its own (`usecase.WorkflowEngine`), ported from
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

The engine reads the `missions` and `tasks` entries of the audit log in id
order once they are 2 s old, and keeps its place in `workflow_cursor` (a plain
table, not an entity), so a restart neither misses nor repeats a change. On
its first start it begins at the newest entry. A task is due when its
`scheduled_at`, set to a future time, comes while it is neither done nor
archived and its mission is not closed. Times that pass while the API is not
running are skipped. A run is not retried; runs that start one another stop
after 8.

## Dashboard

### Layout (`dashboard_layout`, `layout.go`)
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
