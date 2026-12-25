# Read-only caches

A cache is a second instance of the stack, for example in a vehicle, that holds a read-only copy of the data and stays usable without a connection. The API with `INSTANCE_ROLE=cloud` is what the caches follow. The mechanism is tmd-kit's: see its page [Read-only caches](https://github.com/Nils-witt/TMD-Kit/blob/main/docs/user/replica.md).

## The cloud

Set `INSTANCE_ROLE=cloud` and keep `KEYS_DIR` on a volume. The API then

- records every change in its database with triggers and writes them into a signed log (tables `replica_*`), kept for 30 days,
- serves the log and the files of missions, messages and reports to the registered instances below `/api/replica/`,
- issues [offline passes](#offline-passes) at `POST /auth/offline-pass`,
- says what it is and how new its data is at `GET /api/instance`, without a sign-in.

Several API instances on one database may all have the role; they take turns. They must share `KEYS_DIR`: the key signs the log.

The database grows by up to two snapshots of the replicated tables and 30 days of changes. Remove `INSTANCE_ROLE` to stop: the next start drops the triggers and empties the log.

> **Back up `KEYS_DIR`.** Caches trust the log by its public key. With a new key, each of them has to be set up again.

## Registering a cache

At startup an instance with a role logs its `server_id` and `public_key` (`instance identity`). An admin adds them to the [list of instances](../runtime/spa-settings.md#instances) with the cache's origins. Disabling or deleting the entry cuts the cache off; it does not erase what the cache holds.

## The other services

TMD-Units, TMD-Address and TMD-Tiles are replicated the same way, each from its counterpart at the cloud. They use the API's identity and list, so a cache is registered once for all of them:

- They read the API's `KEYS_DIR` (mounted read-only) and ask the API for the enabled caches at `/api/replica/instances`. It answers only its own stack. The API has to start first.
- Caches also find each other through the list: units at `units_url`, addresses at `address_url`, tiles at `tiles_url`.

Whoever can read `KEYS_DIR` can sign the change log and offline passes. Mount it only into the services of this stack.

## Running a cache

A cache needs PostgreSQL, a directory for `BLOB_DIR` and one for `KEYS_DIR`, and nothing else: no LDAP, Redis, RabbitMQ, Gotenberg or worker. Run one API per cache database.

1. Save the cloud's `public_key` to a file and set `INSTANCE_ROLE=cache`, `CLOUD_URL`, `CLOUD_SERVER_ID` and `CLOUD_PUBLIC_KEY_FILE`. `OIDC_*`, `ADMIN_GROUP` and `CORS_ALLOWED_ORIGINS` are the cloud's.
2. Let the database role apply changes without triggers, once, as a superuser: `GRANT SET ON PARAMETER session_replication_role TO api;`
3. Start it while the cloud and the OpenID provider can be reached. It logs its own `server_id` and `public_key`: [register](#registering-a-cache) them at the cloud.

It then loads a snapshot and follows the cloud. While the cloud cannot be reached it gets what it misses from the other enabled caches of the list, at their `api_url`. Files follow the rows: those of missions first, then reports, then messages; until one has arrived, its download fails.

A cache

- answers every change with 403 and the problem type `urn:universam:problem:read-only-instance`. Only sessions can be started, switched and ended, and [screens](../user/screens.md) linked and controlled: they are its own, so users choose a user function there anew, and a screen opened at the cache is controlled there. Its screens show no patients, and what operators do with them is in the cache's server log only, as the audit log is the cloud's;
- answers 404 with `urn:universam:problem:not-replicated` for patients, UHS statistics, workflows, the worker inbox and the backup status, rather than showing none. The `patient_count` of an UHS is always 0 there;
- accepts access tokens and [offline passes](#offline-passes), but no API or MCP tokens, and serves no MCP;
- knows only the users the cloud knows. Someone who never signed in at the cloud cannot sign in at a cache;
- announces changes on `/api/v1/events` like the cloud.

`synced_at` of `GET /api/instance` is when it was last complete. **Update the cloud first, then the caches:** they exchange data only at the same database schema, and a cache keeps what it has until then.

## Monitoring the caches

With `METRICS_ADDR` the cloud's API exports for each cache how far it was behind and when it last asked ([Observability](observability.md)). The `server_id` is the one in the list of instances. A cache that is connected asks at least every minute, so

- `time() - max by (server_id) (tmd_api_replica_cache_last_request_timestamp_seconds) > 600` finds those out of reach,
- `min by (server_id) (tmd_api_replica_cache_lag_batches) > 0` for longer than some minutes finds those that ask but don't keep up, e.g. as their database schema is older.

Each API instance only knows the requests it answered since it started, hence the `max` and `min`.

## What leaves the cloud

Caches get every table except:

| Not replicated | Why |
| --- | --- |
| `patients`, `patient_missions`, `patient_uhs`, `transport_requests` | Patient data |
| `workflows` | Their graph holds secret webhook headers, and a cache runs none |
| `backup_instance_tokens`, `task_action_secrets`, `api_tokens`, `mcp_tokens`, `mcp_token_scopes` | Secrets |
| `sessions`, `screens`, `worker_inbox`, `worker_inbox_runs`, `disabled_user_events` | Every instance has its own |

The audit log is replicated without the entries of these tables. The mission created for a transport request is replicated; whose transport it is, is not.

> **Text people write is replicated as it is.** A patient's name in a log entry, a message or an attached file reaches every cache. So do the users with their names and email addresses.

The list is `localTables` in `internal/infrastructure/postgres/replica.go`. A new table is replicated unless it is added there.

## Offline passes

Access tokens cannot be renewed without the OpenID provider. While online, the SPA gets a pass: a token signed with the key in `KEYS_DIR`, valid for `OFFLINE_PASS_TTL`, which only caches accept, for reading. A cache refuses the pass of a user it knows to be disabled.
