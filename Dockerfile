# syntax=docker/dockerfile:1

# The build stage runs natively on the builder's platform and cross-compiles
# for the target, so multi-platform builds never compile under emulation.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
ARG TARGETOS TARGETARCH
# Build metadata reported by GET /api/version (.git is not in the context).
ARG VERSION=dev COMMIT="" BUILD_TIME=""
# One image, two commands: /server (the API, the entrypoint) and /worker
# (runs the workflows; start it with --entrypoint /worker).
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X github.com/nils-witt/universal-go-api/internal/buildinfo.version=${VERSION} -X github.com/nils-witt/universal-go-api/internal/buildinfo.commit=${COMMIT} -X github.com/nils-witt/universal-go-api/internal/buildinfo.buildTime=${BUILD_TIME}" -o /out/ ./cmd/server ./cmd/worker
# Blob directory owned by nonroot (distroless has no shell to create it later).
RUN mkdir -p /out/data/blobs

FROM gcr.io/distroless/static-debian13:nonroot
LABEL org.opencontainers.image.source="https://github.com/Nils-witt/TMD-API"
COPY --from=build /out/server /server
COPY --from=build /out/worker /worker
COPY --from=build --chown=nonroot:nonroot /out/data /data
ENV BLOB_DIR=/data/blobs
EXPOSE 8080
USER nonroot:nonroot
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 \
    CMD ["/server", "healthcheck"]
ENTRYPOINT ["/server"]
