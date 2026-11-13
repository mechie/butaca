# syntax=docker/dockerfile:1

# Build on the runner's own platform and cross-compile: the final stage
# only copies files, so no emulation is needed for other architectures.
FROM --platform=$BUILDPLATFORM golang:1.27.4-trixie@sha256:b54b2639de8c1bfe538ec5ffc45f29b1932235ac5f6d63c059853646677112d9 AS build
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

FROM gcr.io/distroless/static-debian13:nonroot@sha256:aafe993665bf6200db38a02c11a9351e782a84b6a45e7f33b6695638c88e3931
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
