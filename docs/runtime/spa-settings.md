# SPA settings

Settings the API stores for the SPA ([TMD-SPA](https://github.com/Nils-witt/TMD-SPA)), so every browser gets the same ones. The API checks their shape, the SPA uses them.

## Service URLs

The SPA calls TMD-Address (address suggestions) and TMD-Tiles (map overlays) itself. Their origins are set here, each for OIDC sessions and, behind the mTLS proxy, for client certificate sessions: `address_url`, `mtls_address_url`, `tiles_url`, `mtls_tiles_url`. Empty is not configured, and an empty mTLS URL falls back to the OIDC one in the SPA; with nothing set here, the SPA's `config.json` applies.

`GET /api/v1/service-urls` is open to every caller; `PUT`/`PATCH` need the admin group (Admin → Service URLs).

## Maps

- **Map styles** (`/api/v1/map-styles`): basemaps the SPA's map widgets can show, each a MapLibre style JSON at an absolute `https` URL the browser loads. Names are unique (ignoring case); at most one style is the default, which a map widget shows unless it names another.
- **Map settings** (`/api/v1/map-settings`): the defaults every map starts with: `default_overlays`, the overlays (tile server map IDs) switched on by default, in order; and `proposed_downloads`, the overlays every client is asked to download for offline use. After sign-in and choosing a user function, the SPA proposes those whose current version the browser has not downloaded whole. IDs the tile server no longer has stay until changed; the SPA skips them, and the overlays the tile server does not show the user. `PUT` needs both lists; `PATCH` changes the ones it names.

Both are readable by every caller and changed with `maps.manage`.

## Dashboard layouts

`/api/v1/layouts` holds the SPA's dashboard layouts: monitors with their widgets, and channels that share events between them. A layout is global, for groups, or a user's own. Global and group layouts are read by their audience and changed with `layouts.manage`; a user's own only by its owner.

Each user's preferences (`/api/v1/me/preferences`) name their default layout, shown in every browser.

## Backup instances

`/api/v1/backup-instances` lists go-backup-tool instances whose jobs the SPA's menu bar shows: each instance's API URL (`https`, or `http` on a loopback host), an API token, and the jobs to show in order (none: every job). The token is never returned, only whether one is stored. Reading needs `backups.view`, changing `backups.manage`. `GET /api/v1/backup-status` returns the jobs' states.
