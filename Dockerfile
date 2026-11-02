# syntax=docker/dockerfile:1

# Build on the runner's own platform and cross-compile: the final stage
# only copies files, so no emulation is needed for other architectures.
FROM --platform=$BUILDPLATFORM golang:1.27.3-trixie@sha256:fbb7ae40b62ff8afe31662df570d39b4f5052ac32b90dae8e60d7657a20a74f4 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY docs/docs.go docs/schema.md ./docs/
ARG TARGETOS TARGETARCH
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/butaca ./cmd/butaca
# Mount points owned by the runtime user, so a new named volume mounted on
# /data, /run/butaca or /run/butaca-mcp (the socket folders) inherits that
# ownership.
RUN mkdir -p /out/data /out/backups /out/run/butaca /out/run/butaca-mcp

FROM gcr.io/distroless/static-debian13:nonroot@sha256:25ac8f0c3b2334a9eb05452266bd4697864a8c8ef0ef71e5e6480d7f92868329
COPY --from=build /out/butaca /usr/local/bin/butaca
COPY --from=build --chown=nonroot:nonroot /out/data /data
COPY --from=build --chown=nonroot:nonroot /out/backups /backups
COPY --from=build --chown=nonroot:nonroot /out/run /run
USER nonroot:nonroot
# The app trusts Tailscale-User-Login, so it listens only on the socket
# Serve proxies to, never on a port (no EXPOSE): a container started
# without BUTACA_ADDR still has nothing to publish.
ENV BUTACA_ADDR=unix:/run/butaca/butaca.sock
HEALTHCHECK --interval=60s --timeout=5s CMD ["butaca", "healthcheck"]
ENTRYPOINT ["butaca"]
CMD ["serve"]
