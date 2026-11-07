# Universal Go API

A small Go API built with gin and organized as clean architecture. It accepts OAuth 2.0 access tokens that an [Authentik](https://goauthentik.io) provider issued to a single-page app (SPA).

| Path | Purpose |
|---|---|
| `/api/...` | API endpoints (`GET /api/health` is public; `GET /api/v1/whoami` needs a token) |
| `/auth/...` | Auth helpers for the SPA: `GET /auth/config` (public OIDC client settings) and `GET /auth/me` (claims of the validated token) |
| `/docs/` | Swagger UI, with the spec at `/docs/openapi.yaml`. "Authorize" logs in through Authentik using PKCE |

## How auth works

The SPA runs the authorization code + PKCE flow against Authentik itself. It can read the settings it needs from `/auth/config`, then sends `Authorization: Bearer <access_token>` to the API.

The API validates each token locally and never stores tokens or sessions. On startup it fetches the provider's OIDC discovery document. The JWKS signing keys are cached and rotated automatically. A token is accepted only if:

- its signature uses an asymmetric algorithm (RS*/ES*/PS*/EdDSA); HS* and `none` are rejected,
- `iss` equals `OIDC_ISSUER`,
- `aud` contains `OIDC_AUDIENCE` (defaults to `OIDC_CLIENT_ID`),
- `exp` and `nbf` are valid.

Errors are returned as RFC 9457 `application/problem+json`. A 401 also sets `WWW-Authenticate: Bearer error="invalid_token"`.

## Authentik setup

1. Create an **OAuth2/OpenID Provider** with these settings:
   - **Client type:** `Public` (the SPA cannot keep a secret).
   - **Redirect URIs:** your SPA's callback URL(s), plus `http(s)://<api-host>/docs/oauth2-redirect.html` for Swagger UI.
   - **Signing Key:** select a certificate. Without one, Authentik signs with HS256 using the client secret, and this API rejects those tokens.
   - **Scopes:** `openid`, `profile`, `email`. The default `profile` mapping includes `groups`.
2. Create an **Application** that uses this provider.
3. Copy the provider's **OpenID Configuration Issuer** (e.g. `https://auth.example.com/application/o/<slug>/`) into `OIDC_ISSUER` and the **Client ID** into `OIDC_CLIENT_ID`.

## Configuration

Values come from environment variables. A `.env` file in the working directory is loaded if it exists, and real environment variables take precedence over it. See [`.env.example`](.env.example).

| Variable | Default | Description |
|---|---|---|
| `HTTP_ADDR` | `:8080` | Listen address |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `OIDC_ISSUER` | — (required) | Authentik provider issuer URL |
| `OIDC_CLIENT_ID` | — (required) | SPA client ID |
| `OIDC_AUDIENCE` | `OIDC_CLIENT_ID` | Required `aud` value |
| `OIDC_SCOPES` | `openid profile email` | Space-separated scopes for Swagger UI and `/auth/config` |
| `OIDC_GROUPS_CLAIM` | `groups` | Claim mapped to `Principal.Groups` |
| `CORS_ALLOWED_ORIGINS` | empty (CORS off) | Comma-separated SPA origins |

## Development

```sh
cp .env.example .env   # then fill in OIDC_ISSUER / OIDC_CLIENT_ID
make run               # go run ./cmd/server
make test              # tests with -race
make lint              # golangci-lint v2
make vuln              # govulncheck
make docker            # build container image
make swagger-ui        # re-vendor the pinned swagger-ui-dist release
make hooks             # enable the git pre-commit hook (once per clone)
```

### Pre-commit hook

`make hooks` points git at the versioned hooks in [`.githooks/`](.githooks/pre-commit). On every commit the hook checks the staged files:

| Check | What it does |
|---|---|
| Hygiene | trailing whitespace and conflict markers, missing final newline, files over 1 MiB (the vendored Swagger UI is exempt), YAML syntax (`tools/yamlcheck`) |
| Secrets | rejects `.env*` (except `.env.example`) and key files. Uses [gitleaks](https://github.com/gitleaks/gitleaks) if installed, otherwise built-in patterns (private keys, AWS/GitHub/Slack tokens, JWTs) |
| Go (only when Go files changed) | `go mod tidy -diff`, `golangci-lint fmt --diff`, `golangci-lint run`, `go test -short ./...` |

Run the checks without committing via `make precommit`, and skip them once with `git commit --no-verify`. The Go checks run against the working tree, so unstaged edits in partially staged files are included.

## Layout

```
cmd/server/                     entrypoint: config, manual wiring, graceful shutdown
internal/config/                env + .env loading
internal/domain/                Principal, domain errors (no dependencies)
internal/usecase/               use cases + ports (TokenVerifier interface)
internal/infrastructure/oidc/   TokenVerifier implementation (go-oidc, JWKS)
internal/delivery/http/         gin router, middleware, handlers, problem details
internal/delivery/http/docs/    OpenAPI template + embedded Swagger UI
```

Dependencies point inward: `delivery → usecase → domain`, and `infrastructure` implements the `usecase` ports. Everything is wired in `cmd/server/main.go`.

To require a group on a route, use `middleware.RequireGroup("name")` after `middleware.Authenticate`.
