# Database

Migrations run on startup, under a PostgreSQL advisory lock, so instances can start at the same time. Migration `00023` creates the `pg_trgm` extension, which indexes the mission search's substring filters. It is a trusted extension, so the database owner can create it without superuser rights. An instance refuses to start on a schema that differs from the one it expects, including a database migrated by a newer version. The connection pool is configured through `DATABASE_URL` parameters:

| Parameter | pgx default | Meaning |
| --- | --- | --- |
| `pool_max_conns` | 4 or the number of CPUs, whichever is larger | Maximum open connections per instance. Keep instances × this below PostgreSQL's `max_connections` |
| `pool_min_conns` | 0 | Connections kept open when idle |
| `pool_max_conn_lifetime` | `1h` | Connections are replaced after this age (e.g. after a failover) |
| `pool_max_conn_idle_time` | `30m` | Idle connections are closed after this time |
| `pool_health_check_period` | `1m` | How often idle connections are checked |

Example: `postgres://app:secret@db:5432/app?sslmode=require&pool_max_conns=20&pool_max_conn_lifetime=30m`. The `tmd_api_db_pool_*` metrics show whether requests wait for connections.

With more than one instance, `DATABASE_URL` must reach the primary directly or through a session-mode pooler, see [High availability](../operations/high-availability.md). Backups are in [Backup and restore](../operations/backup.md).
