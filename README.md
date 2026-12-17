# TMD-API

The API of Universam, the backend of [TMD-SPA](https://github.com/Nils-witt/TMD-SPA) and part of the TMD stack: missions, logbook, tasks, patients, reports, the AAO, messages and units, for users from LDAP signed in with Authentik.

**Documentation: <https://nils-witt.github.io/TMD-API/>** (the source is in [`docs/`](docs/README.md)). It covers the external components (PostgreSQL, Redis, RabbitMQ, Authentik, the reverse proxy), the configuration, the runtime configuration in the admin pages, using the API, operations and development.

## Quick start

```sh
docker run -d --name pg -e POSTGRES_USER=app -e POSTGRES_PASSWORD=app -p 5432:5432 postgres:17-alpine
docker run -d --name redis -p 6379:6379 redis:7-alpine
cp .env.example .env   # then fill in OIDC_*, LDAP_* and ADMIN_GROUP
make run               # go run ./cmd/api
```

Released images are at `ghcr.io/nils-witt/tmd-api`. To upgrade a deployment, read [Upgrading](docs/operations/upgrading.md). To report a vulnerability, see [SECURITY.md](SECURITY.md).

## License

Copyright (C) 2026 Nils Witt

This program is free software: you can redistribute it and/or modify it under the terms of the GNU General Public License as published by the Free Software Foundation, version 3 of the License.

This program is distributed in the hope that it will be useful, but WITHOUT ANY WARRANTY; without even the implied warranty of MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the GNU General Public License for more details.

You should have received a copy of the GNU General Public License along with this program. If not, see <https://www.gnu.org/licenses/>. The full text is in [LICENSE](LICENSE) and [COPYING](COPYING).
