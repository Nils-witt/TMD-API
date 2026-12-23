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

## What leaves the cloud

Caches get every table except:

| Not replicated | Why |
| --- | --- |
| `patients`, `patient_missions`, `patient_uhs`, `transport_requests` | Patient data |
| `workflows` | Their graph holds secret webhook headers, and a cache runs none |
| `backup_instance_tokens`, `task_action_secrets`, `api_tokens`, `mcp_tokens`, `mcp_token_scopes` | Secrets |
| `sessions`, `worker_inbox`, `worker_inbox_runs`, `disabled_user_events` | Every instance has its own |

The audit log is replicated without the entries of these tables. The mission created for a transport request is replicated; whose transport it is, is not.

> **Text people write is replicated as it is.** A patient's name in a log entry, a message or an attached file reaches every cache. So do the users with their names and email addresses.

The list is `localTables` in `internal/infrastructure/postgres/replica.go`. A new table is replicated unless it is added there.

## Offline passes

Access tokens cannot be renewed without the OpenID provider. While online, the SPA gets a pass: a token signed with the key in `KEYS_DIR`, valid for `OFFLINE_PASS_TTL`, which only caches accept, for reading. A cache refuses the pass of a user it knows to be disabled.
