# Observability

Logs go to stdout, one JSON object per line by default (`LOG_FORMAT`). Every line written while handling a request carries its `request_id` (the `X-Request-ID` header, generated if missing), so a request can be followed across the access log and the use case logs.

With `METRICS_ADDR` set, a separate internal listener serves Prometheus metrics at `/metrics` and Go profiles at `/debug/pprof/`:

- `tmd_api_http_request_duration_seconds{method,route,status}`: rate, errors and latency per route template. `tmd_api_http_requests_in_flight` is the number of requests being served.
- `tmd_api_db_pool_*`: connections by state, acquires, waits for a connection.
- `tmd_api_change_listener_connected`, `tmd_api_cluster_lease_held{lease}`: whether this instance follows the change feed and which cluster jobs it runs.
- With an `INSTANCE_ROLE`, `tmd_api_replica_position` and `tmd_api_replica_synced_timestamp_seconds`: how new this instance's data is. `tmd_api_replica_cache_lag_batches{server_id}` and `tmd_api_replica_cache_last_request_timestamp_seconds{server_id}`: how far each [read-only cache](caches.md) was behind when it last asked, and when that was. The other services follow the cloud over the same connection, but only their own `/api/status` tells how far they are.
- The Go runtime and process metrics.

The workers serve, with their own `METRICS_ADDR`, the pool and runtime metrics and:

- `tmd_api_worker_inbox_rows{status}` and `tmd_api_worker_inbox_oldest_seconds`: the rows waiting, being run and failed, and how long the oldest unhandled one has waited. They read the shared table, so every worker reports the same values; alert on failed rows and on a growing age. `tmd_api_worker_inbox_scrape_error` is 1 if the table could not be read.
- `tmd_api_worker_inbox_handled_total{result}` (`completed`, `failed`, `claim_lost`) and `tmd_api_workflow_runs_total{result}` (`succeeded`, `failed`): what this worker did since it started.
