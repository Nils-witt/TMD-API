# SPA settings

Settings the API stores for the SPA ([TMD-SPA](https://github.com/Nils-witt/TMD-SPA)), so every browser gets the same ones. The API checks their shape, the SPA uses them.

## Service URLs

The SPA calls TMD-Address (address suggestions) and TMD-Tiles (map overlays) itself. Their origins are set here, each for OIDC sessions and, behind the mTLS proxy, for client certificate sessions: `address_url`, `mtls_address_url`, `tiles_url`, `mtls_tiles_url`. Empty is not configured, and an empty mTLS URL falls back in the SPA to its `config.json`'s for the same OIDC URL, else to the OIDC one; with nothing set here, the SPA's `config.json` applies.

`GET /api/v1/service-urls` is open to every caller; `PUT`/`PATCH` need the admin group (Admin → Service URLs).

## Instances

The instances of the stack the SPA can connect to: the cloud and its read-only [caches](../operations/caches.md), each with the origins of its API, address-serv and tile server (and those behind the mTLS proxy), and of its units server, which only the other instances call (`units_url`). The SPA keeps the list, so it finds a cache when the cloud cannot be reached. An instance with a `server_id` and `public_key` may also fetch the replicated data; a disabled one is neither offered nor served.

`GET /api/v1/instances` is open to every caller; changes need the admin group, as the list decides where browsers send their tokens.

## Maps

- **Map styles** (`/api/v1/map-styles`): basemaps the SPA's map widgets can show, each an absolute `https` URL the browser loads: a MapLibre style JSON, or a raster tile template with `{z}/{x}/{y}`, `{quadkey}` or `{bbox-epsg-3857}`. Names are unique (ignoring case); at most one style is the default, which a map widget shows unless it names another.
- **WMTS layers** (`/api/v1/wmts-layers`): layers of public WMTS servers the maps offer as overlays, beside the tile server's. Each has the `capabilities_url` and the `layer` identifier it was taken from, and what a map needs to show it: `tile_url` (an absolute `https` template with `{z}` (or `{zz}`, the zoom level in two digits), `{x}` and `{y}` in Web Mercator), `tile_size` (256 or 512), `min_zoom` and `max_zoom` (0 to 24), `bounds` in degrees and a plain text `attribution`. The SPA's WMTS Layers widget fills them in from the capabilities; the API never calls the WMTS server. The browser loads the tiles without the user's token, so the server must be reachable for the users and allow the SPA's origin (CORS). Every user can read the URLs, a key in them included. Names are unique (ignoring case).
- **Map settings** (`/api/v1/map-settings`): the defaults every map starts with: `default_overlays`, the overlays (IDs of tile server maps or WMTS layers) switched on by default, in order; and `proposed_downloads`, the overlays every client is asked to download for offline use (tile server maps only). After sign-in and choosing a user function, the SPA proposes those whose current version the browser has not downloaded whole. IDs that no longer exist stay until changed; the SPA skips them, and the overlays the tile server does not show the user. `PUT` needs both lists; `PATCH` changes the ones it names.

All are readable by every caller and changed with `maps.manage`.

- **Scope map defaults** (`/api/v1/scope-map-settings`): a mission scope may replace the global `default_overlays` with its own, and set the view its maps start at (`default_view`: `latitude`, `longitude`, `zoom`), for its sub scopes too unless they set their own. Each of the two is inherited on its own. The route works on the session's scope. `GET` is open to every session and answers `effective_default_overlays`, the overlays the scope's maps start with, and their `source`: `scope` (its own `default_overlays`), `parent` (the scope named by `source_scope_id`) or `global` (the map settings; always so in the Global scope); likewise `effective_default_view` with `view_source` `scope`, `parent` (`view_source_scope_id`) or `none` (null: each map starts at its own start view). `PUT {"default_overlays": [...], "default_view": {...}}` sets both (an empty list switches every overlay off by default, null inherits that one), `PATCH` changes only the fields it names, `DELETE` lets the scope inherit both again. They need the functional permission `maps.scope_overlays`, granted to a user function (see [Permissions and user functions](permissions.md)), and a mission scope: the Global scope's defaults are the map settings.

## Dashboard layouts

`/api/v1/layouts` holds the SPA's dashboard layouts: monitors with their widgets, and channels that share events between them. A layout is global, for groups, or a user's own. Global and group layouts are read by their audience and changed with `layouts.manage`; a user's own only by its owner.

Each user's preferences (`/api/v1/me/preferences`) name their default layout, shown in every browser.

## Backup instances

`/api/v1/backup-instances` lists go-backup-tool instances whose jobs the SPA's menu bar shows: each instance's API URL (`https`, or `http` on a loopback host), an API token, and the jobs to show in order (none: every job). The token is never returned, only whether one is stored. Reading needs `backups.view`, changing `backups.manage`. `GET /api/v1/backup-status` returns the jobs' states.
