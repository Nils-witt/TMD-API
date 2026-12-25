# Screens

A screen is a browser on the SPA's `/screen` page, e.g. on a wall monitor. No user signs in on it: an operator links it to the mission scope they work in and sends it what to show. It only reads.

## Linking

An operator needs the functional permission `screens.control`. It takes effect only together with `missions.view`, `units.view` and `sketches.view`, as every linked screen shows these.

1. The page registers itself with `POST /api/v1/screens/register`, without a sign-in. The answer holds the screen's `id`, its random `name` (e.g. `KXR-472`) and its `credential`, a bearer token (`tmd_api_screen_…`) that is shown this once; the API keeps its hash only. The page shows the name.
2. The operator finds the screen in `GET /api/v1/screens`. **They compare the name with the one on the screen**: anyone who can reach the API can register one.
3. `POST /api/v1/screens/{id}/link` with `{"expires_at": "…"}` links it to the scope of the operator's session. The end may be at most `SCREEN_LINK_MAX_DURATION` ahead (`link_max_seconds` in the list).

`PATCH …/link` renews the link or changes its switches, `DELETE …/link` ends it. When it ends, by an operator or by time, the screen may read nothing any more, and what it was sent is forgotten. It keeps its name and can be linked again. A screen that is not linked and no longer asks is removed after 15 minutes. At most 200 may wait to be linked (then registering answers 429), and an address may register 10 per minute.

Operators see the screens waiting to be linked and those of exactly their session's scope. A screen of another scope answers 404.

## What a screen may read

Its credential works for `GET` requests of the routes the dashboard needs, and for nothing else (403). In the link's scope and its sub scopes it reads missions, the logbook with its files, tasks, units and the sketch. Two switches add more:

| Switch | Adds | Who may turn it on |
|---|---|---|
| `patients` | Patients and UHS | Operators holding `patients.view`. If their function is that of an UHS, the screen sees only that UHS's patients. Not at a [read-only cache](../operations/caches.md) |
| `messages` | Every message of the scope | Operators holding `messages.view_all` |

Anyone may turn a switch off. `GET /api/v1/screen` tells the screen its name, its link and its `permissions`.

## What a screen shows

`PATCH /api/v1/screens/{id}/state` sends one or more of these; a part that is left out stays, `null` clears it:

- `layout`: one monitor of a dashboard layout, an object with a `widgets` array, up to 256 KiB. The API does not look into the widgets.
- `selection`: `{"mission_id", "unit_id"}`, the mission (which the screen must be able to read, else 422) and optionally the unit its widgets show.
- `map`: `{"latitude", "longitude", "zoom", "overlays": [{"id", "opacity"}]}`, the view of its maps and up to 50 overlays switched on, by the tile server's map ID.

The API adds `sent_at` to `selection` and `map`, so a screen notices what is sent again and which of the two came last.

The screen finds these in `link.state` of `GET /api/v1/screen`. It hears of changes as the type `screens` of the [live events](events.md).

## Map overlays

`GET /api/v1/screen/overlay-token` answers a token for the tile server, valid 10 minutes, for the overlays of the last `map` sent. The tile server lets it load those that the operator who sent the map may see at that time, and nothing else. It is null while no overlay was sent, or once that operator is disabled. The tile server checks tokens with the key at `GET /auth/screen-key`.

## Who did what

Linking, renewing, unlinking and everything sent is in the audit log (entity type `screens`) with the user, their function and scope. The server log has a line `screen control` for each as well, and it alone at a read-only cache. A link that ran out leaves no entry: the entry of the link names its end.
