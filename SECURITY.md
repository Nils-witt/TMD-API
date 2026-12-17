# Security Policy

## Supported versions

Fixes go into the latest release only. Upgrade to it before reporting, if you can.

| Version | Supported |
| --- | --- |
| Latest `v1.x` release | Yes |
| Older releases | No |
| `main` | Best effort (not a release) |

## Reporting a vulnerability

Report it privately. Don't open a public issue, pull request or discussion.

1. Open the repository's [Security tab](https://github.com/Nils-witt/TMD-API/security) and choose **Report a vulnerability**. This is [GitHub's private vulnerability reporting](https://github.com/Nils-witt/TMD-API/security/advisories/new).
2. Describe:
   - the affected version or commit
   - how it is deployed (behind which reverse proxy, OIDC, client certificates or static tokens)
   - the steps to reproduce it
   - what an attacker gains
3. A proof of concept helps. Test only against your own deployment, never against someone else's instance or data.

You can expect:

- An acknowledgement within 7 days.
- An assessment, and either a fix plan or the reason it is not treated as a vulnerability.
- Updates in the advisory until it is resolved.
- A fix released as a new version, then the advisory published. You are credited in it unless you ask not to be.

Please keep the report confidential until the advisory is published.

## Scope

In scope is this repository: the API (`cmd/api`), the workflow worker (`cmd/api-worker`), their Docker image `ghcr.io/nils-witt/tmd-api` and the release binaries. That includes, for example:

- authentication and authorization: OIDC tokens, static API and MCP tokens, client certificates via `PROXY_AUTH_HEADER`, sessions, permissions
- access to missions, patients or messages outside the caller's scope
- injection, request forgery (workflow webhooks included) and path traversal in file storage
- data disclosure through the event stream, audit log, exports or error messages

Out of scope:

- Issues that need a misconfigured deployment. For example, a reverse proxy that passes the client's own `PROXY_AUTH_HEADER` through, or `TRUSTED_PROXIES` set too wide. See [the reverse proxy docs](docs/external/reverse-proxy.md) for the required setup.
- Vulnerabilities in dependencies without a way to reach them through the API. Dependabot and `govulncheck` (`make check`) cover those.
- Denial of service by volume. Rate limiting is the reverse proxy's job.
- The other TMD services, which have their own repositories: the SPA (TMD-SPA), tmd-kit, the tile server, address-serv and the units server. Report to the repository concerned. If you are unsure which one, report here.
