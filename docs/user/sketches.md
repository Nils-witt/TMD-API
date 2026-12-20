# Tactical sketch

Each mission scope has one tactical sketch (Global has its own), which the SPA's map widget draws over the map: points, lines, areas, rectangles, circles, freehand areas and tactical signs (the parts of the [taktische-zeichen](https://www.npmjs.com/package/@taktische-zeichen/core) library), in groups that may nest. The session's scope decides which sketch a request works on, so every route needs a session. A session may also read the sketches of its scope's [sub scopes](../runtime/catalogs.md), but draws only in its own.

| Permission | Allows |
|---|---|
| `sketches.view` | Reading the shapes, groups, history and timeline. |
| `sketches.edit` | Drawing, deleting, clearing and change groups; implies `sketches.view`. |

Both are functional permissions: a user function grants them (see [Permissions and user functions](../runtime/permissions.md)).

## Shapes and groups

| Route | What |
|---|---|
| `GET /api/v1/sketch-shapes`, `GET /api/v1/sketch-groups` | Pages of the sketch's shapes and groups (`before`, `limit`). With `sub_scopes=true`, those of the sub scopes' sketches (at any depth) instead; empty when the scope has none. Each shape and group carries its `scope_id`. |
| `PUT /api/v1/sketch-shapes/{id}`, `PUT /api/v1/sketch-groups/{id}` | Create (201) or replace (200). The ID is the client's UUID, so a shape exists before it is stored and an offline client can retry the write. |
| `DELETE /api/v1/sketch-shapes/{id}`, `DELETE /api/v1/sketch-groups/{id}` | Delete. A deleted group's shapes and subgroups move into its parent. |
| `POST /api/v1/sketch-clear` | Delete everything. |
| `POST /api/v1/sketch-changesets` | A change group: `{"description": "…", "ops": [{"op": "put_shape", "shape": {…, "id": "…"}}, {"op": "delete_group", "id": "…"}]}`, applied in order, all or none, at most 2000 operations. Answers the whole sketch. |

A shape's `geometry` is GeoJSON in WGS 84: a Point for `point` and `sign`, a LineString for `line` and a Polygon for the others. A circle is sent as its polygon with its `radius` in metres, so every client can draw it without computing it. `sign` holds a sign's parts (`grundzeichen`, `organisation`, `fachaufgabe`, `einheit`, `text`, …); unknown parts are dropped. An area may be filled (`fill`), drawn with `fill_opacity` (0 to 1, 0.25 when left out).

The writes take `If-Match` with the ETag of the shape or group as read: a shape changed since then fails with 412.

## History and timeline

Every write records what changed (created, moved, reshaped, recoloured, filled, opacity changed, renamed, grouped, deleted, …):

- **History** (`GET`/`DELETE /api/v1/sketch-history`): the last 200 entries. A user's further changes to the same shapes within two minutes merge into the entry, so dragging a shape is one entry.
- **Timeline** (`GET /api/v1/sketch-timeline`): the last 100 states of the sketch. Writes within a minute of the newest point update it; a change group always starts a new point, which later writes leave alone (`sealed`). `GET /api/v1/sketch-timeline/{id}` returns a point with its `snapshot`, the whole sketch at that time.

History and timeline are not in the audit log; the shapes and groups are. The [event stream](events.md) announces `sketch_shapes`, `sketch_groups`, `sketch_history` and `sketch_timeline`.
