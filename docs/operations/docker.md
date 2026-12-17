# Docker

```sh
docker compose up --build  # 2 API instances + 2 workers + nginx + PostgreSQL + Redis + RabbitMQ + Gotenberg
curl localhost:8080/ready  # answered by api-1 or api-2
```

[`compose.yaml`](https://github.com/Nils-witt/TMD-API/blob/main/compose.yaml) reads `OIDC_*` and `LDAP_*` from `.env` and points `DATABASE_URL` and `REDIS_URL` at its own services. Released images are at `ghcr.io/nils-witt/tmd-api`. One image runs both commands: `/api` (the entrypoint) and the workflow worker, started with `--entrypoint /api-worker`. Start the workers after the API, which migrates the database. The image listens on 8080 and keeps `BLOB_DIR` at `/data/blobs`. Its `HEALTHCHECK` runs `api healthcheck`, which probes `GET /health` on `HTTP_ADDR`; `api-worker healthcheck` probes `WORKER_HTTP_ADDR`.

## Production deployment

The Quick start and `compose.yaml` are for local development: plain HTTP, a database without TLS and example passwords. For a real deployment, also take care of the following.

- Run the API behind a reverse proxy that terminates TLS: [Reverse proxy](../external/reverse-proxy.md).
- Configure the database connection and its pool: [Database](../configuration/database.md).
- Run more than one instance: [High availability](high-availability.md).
- Collect logs and metrics: [Observability](observability.md).
- Back up PostgreSQL and `BLOB_DIR`: [Backup and restore](backup.md).
