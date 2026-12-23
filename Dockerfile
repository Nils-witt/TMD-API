# syntax=docker/dockerfile:1

# The build stage runs natively on the builder's platform and cross-compiles
# for the target, so multi-platform builds never compile under emulation.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
ARG TARGETOS TARGETARCH
# Build metadata reported by GET /api/status and GET /api/version (.git is not in the context).
ARG VERSION=dev COMMIT="" BUILD_TIME=""
# One image, two commands: /api (the API, the entrypoint) and /api-worker
# (runs the workflows; start it with --entrypoint /api-worker).
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X nilswitt.dev/tmd-kit/buildinfo.Version=${VERSION} -X nilswitt.dev/tmd-kit/buildinfo.Commit=${COMMIT} -X nilswitt.dev/tmd-kit/buildinfo.BuildTime=${BUILD_TIME}" -o /out/ ./cmd/api ./cmd/api-worker
# Blob and key directories owned by nonroot (distroless has no shell to create it later).
RUN mkdir -p /out/data/blobs /out/data/keys

FROM gcr.io/distroless/static-debian13:nonroot
LABEL org.opencontainers.image.source="https://github.com/Nils-witt/TMD-API"
COPY --from=build /out/api /api
COPY --from=build /out/api-worker /api-worker
COPY --from=build --chown=nonroot:nonroot /out/data /data
ENV BLOB_DIR=/data/blobs KEYS_DIR=/data/keys
EXPOSE 8080
USER nonroot:nonroot
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 \
    CMD ["/api", "healthcheck"]
ENTRYPOINT ["/api"]
