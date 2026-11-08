# syntax=docker/dockerfile:1

# The build stage runs natively on the builder's platform and cross-compiles
# for the target, so multi-platform builds never compile under emulation.
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server
# Blob directory owned by nonroot (distroless has no shell to create it later).
RUN mkdir -p /out/data/blobs

FROM gcr.io/distroless/static-debian12:nonroot
LABEL org.opencontainers.image.source="https://github.com/Nils-witt/TDM-Backend"
COPY --from=build /out/server /server
COPY --from=build --chown=nonroot:nonroot /out/data /data
ENV BLOB_DIR=/data/blobs
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/server"]
