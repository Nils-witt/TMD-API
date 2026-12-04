# CLAUDE.md

## Go skills

Always load the `samber/cc-skills-golang@golang-how-to` skill for any Go coding, review, debug, or setup task in this repository. It routes to the relevant specialised Go skills.

## Project notes

- Architecture: clean architecture with manual constructor injection. Wiring lives only in `cmd/server` (the API) and `cmd/worker` (the workflow worker, see `docs/plans/worker-inbox.md`).
- Keep `/api`, `/auth`, `/docs` route groups in `internal/delivery/http/router.go`.
- When adding or changing endpoints, update `internal/delivery/http/docs/openapi.yaml.tmpl`.
- Before finishing: `make lint test`. The pre-commit hook (`.githooks/pre-commit`, enabled via `make hooks`) runs hygiene, secret, tidy, format, lint and test checks.


## Data Entities
- Each one has an uuid v7 primary key, a `created_by`field for the username, a `updated_by` field for the username, a `created_at` timestamp, and an `updated_at` timestamp. The API returns them in RFC 3339 format with millisecond precision and UTC timezone.
- Each one has a `deleted_at` timestamp, which is null for active entities. The API returns 404 for deleted entities.
- Wire them to the audit-log table, where each change is recorded with the username, timestamp, and the changed fields.
- Register every new table, function and trigger in `internal/infrastructure/postgres/integrity.go`; the server verifies the schema against it on startup and refuses to start on drift.
