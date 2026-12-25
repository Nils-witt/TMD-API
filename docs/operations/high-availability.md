# High availability

Two or more instances can run side by side on the same PostgreSQL cluster. All of them are equal (master-master): each serves reads and writes, and no request needs a particular instance, so the load balancer needs no sticky sessions. [`compose.yaml`](https://github.com/Nils-witt/TMD-API/blob/main/compose.yaml) runs two instances behind nginx ([`deploy/nginx.conf`](https://github.com/Nils-witt/TMD-API/blob/main/deploy/nginx.conf)).

- **Requests** carry no server-side session: tokens are verified against the JWKS, and permissions and data are read from the database on each request. Writes use database transactions.
- **Change events** (`/api/v1/events`) reach every instance through PostgreSQL `LISTEN/NOTIFY`, fired from the audit trigger on commit. A WebSocket client connected to any instance sees every change.
- **Cluster jobs** (the LDAP sync with the disabled-user relay, and on the workers the due task scanner) must run once per cluster, not once per instance. Each one is guarded by a lease in Redis. The instance holding the lease runs the job and renews the lease. When that instance stops, it releases the lease and another instance takes the job over at once. When it dies, the takeover happens within `LEASE_TTL`. The due time handled is kept in Redis, so the next worker carries on where the last one stopped.
- **Workflows** run on the workers (`cmd/api-worker`), any number side by side. Each change that may start workflows writes a row to the worker inbox table in its own transaction, and the row's id is handed to the workers over a Redis stream after the commit. A worker claims the row, runs the workflows and deletes it; a failed row stays for `WORKER_FAILED_RETENTION`. Rows whose id was lost, or whose worker died, are picked up by the workers' scan. If Redis is down, the rows wait for the scan. The workers verify the schema the API migrates, so start them after the API.
- **Readiness:** `GET /ready` answers 200 while the database answers and the instance listens for changes. On SIGTERM it answers 503 for `SHUTDOWN_DRAIN_DELAY` while still serving. Point the load balancer's active health check at it. `GET /health` is liveness only, and `GET /api/status` reports the build and the instance. Redis is not checked: if it is down, requests are still served and the cluster jobs pause until it is back.
- **Status:** `GET /api/v1/cluster` (admin group) lists the instances alive and the lease holders.

Requirements:

- `BLOB_DIR` must be **shared storage** mounted by every instance (NFS, CephFS, …). Otherwise a file uploaded through one instance is missing on the others. Blobs are written to a temp file and renamed, so concurrent writes are safe.
- `KEYS_DIR` must be shared as well: the tile server checks the tokens of [screens](../user/screens.md) against the key of whichever instance it asks.
- `DATABASE_URL` must reach the **primary** directly, or through a session-mode pooler. `LISTEN` does not work through PgBouncer transaction mode or on replicas.
- The load balancer must pass WebSocket upgrades for `/api/v1/events` and allow long idle times. Set `TRUSTED_PROXIES` to its address.

Upgrades: roll out by starting the new version's instances first, then stopping the old ones. Old instances keep running until they are replaced, but cannot be restarted on the newer schema.
