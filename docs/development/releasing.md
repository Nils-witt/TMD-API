# Releasing

Push a `v*` tag (for example `v1.4.0`). The Docker workflow builds the image, scans it with Trivy (fixable HIGH and CRITICAL findings stop it) and pushes it to `ghcr.io/nils-witt/tmd-api` with the semver tags. The Release workflow runs GoReleaser, which attaches the `api` and `api-worker` binaries for Linux, macOS and Windows to a GitHub release. The first release after the TMD unification needs the notes in [Upgrading](../operations/upgrading.md), and ships together with the SPA's token pages.
