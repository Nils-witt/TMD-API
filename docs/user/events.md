# Live events

`GET /api/v1/events` upgrades to a WebSocket on which the server announces which entity types (table names such as `missions`, `log_entries`, `tasks`) changed, so clients reload what they show. Only the types are sent, never the entities, so a client learns nothing a read would not tell it. Every instance sees every change (PostgreSQL `LISTEN/NOTIFY`), so a client may connect to any of them.

## Authentication

Browsers cannot set the `Authorization` header on a WebSocket: a bearer client sends `{"type":"auth","token":"<access token>"}` as its first message within 10 seconds, and again after each token renewal. A client authenticated by the reverse proxy's client certificate header sends nothing, unless its handshake carries an `Authorization` header: then the certificate does not count, and it sends its token like any other. Origins are checked against `CORS_ALLOWED_ORIGINS`.

A [screen](screens.md) sends its credential as the token. Until it is linked it is told only of the type `screens`.

A client working in a [session](../runtime/permissions.md#sessions) names it with the `session` query parameter or a `session` member of its auth message: an open stream keeps the session from idling.

## Server messages

JSON text frames:

- `{"type":"ready"}` once authenticated.
- `{"type":"changed","types":["missions","tasks"]}`: entities of these types changed. Changes are coalesced while the client reads slowly. `units` is not a table: the units of `/api/v1/units`, their status changes, or the connection to the units server changed. `connections` is not a table either: the state of a service of `/api/v1/connections` changed. `sketch_history` and `sketch_timeline` are announced although they stay out of the audit log: the [sketch](sketches.md)'s history or timeline changed.
- `{"type":"resync"}`: changes may have been missed (the API lost its database connection); reload everything.

The server pings every 30 seconds, which keeps proxies from closing an idle connection.

## Close codes

| Code | Meaning | What the client does |
|---|---|---|
| 4401 | No valid token arrived in time, the token was rejected, it expired without renewal, or a back-channel logout revoked it | Connect again with a fresh token |
| 4403 | The session ended; the reason is `idle`, `function_revoked`, `switched`, `admin`, `logout` or `invalid` | Let the user choose a user function again |
| 4403 with the reason `screen_unlinked` | The link of the screen ended | Forget what it shows, connect again and wait for the next link |
| 4429 | Too many streams open (`MAX_EVENT_STREAMS_PER_USER`), or too many rejected tokens from this address (`RATE_LIMIT_AUTH_FAILURES_PER_MINUTE`) | Don't reconnect at once |
| 1013 | The identity backend is unavailable | Reconnect later |
| 1001 | The server shuts down | Reconnect, to another instance |

The reverse proxy must pass the upgrade and allow long idle times, see [Reverse proxy](../external/reverse-proxy.md).
