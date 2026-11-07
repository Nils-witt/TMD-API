# CLAUDE.md

## Go skills

Always load the `samber/cc-skills-golang@golang-how-to` skill for any Go coding, review, debug, or setup task in this repository. It routes to the relevant specialised Go skills.

## Project notes

- Architecture: clean architecture with manual constructor injection. Wiring lives only in `cmd/server/main.go`.
- Keep `/api`, `/auth`, `/docs` route groups in `internal/delivery/http/router.go`.
- When adding or changing endpoints, update `internal/delivery/http/docs/openapi.yaml.tmpl`.
- Before finishing: `make lint test`. The pre-commit hook (`.githooks/pre-commit`, enabled via `make hooks`) runs hygiene, secret, tidy, format, lint and test checks.
