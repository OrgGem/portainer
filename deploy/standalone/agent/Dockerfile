# syntax=docker/dockerfile:1
FROM golang:1.26.11-bookworm AS agent-build
WORKDIR /src
# Portainer Agent CE 2.45.5, pinned independently from the server working tree.
RUN git clone https://github.com/portainer/agent.git agent && cd agent && git checkout --detach 6999242caae57c7b1ac1e6954b7eddad8cd8510a
COPY . /src/server-ce
COPY deploy/standalone/agent/local.go.overlay /src/agent/http/proxy/local.go
COPY deploy/standalone/agent/local_upgrade_test.go.overlay /src/agent/http/proxy/local_upgrade_test.go
COPY deploy/standalone/agent/host_handler.go.overlay /src/agent/http/handler/host/handler.go
COPY deploy/standalone/agent/host_metrics.go.overlay /src/agent/http/handler/host/host_metrics.go
COPY deploy/standalone/agent/browse_handler.go.overlay /src/agent/http/handler/browse/handler.go
COPY deploy/standalone/agent/browse_volume.go.overlay /src/agent/http/handler/browse/browse_volume.go
COPY deploy/standalone/agent/browse_volume_test.go.overlay /src/agent/http/handler/browse/browse_volume_test.go
WORKDIR /src/agent
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 go test -mod=readonly ./http/proxy ./http/handler/browse -run 'TestLocalProxyUpgrade|TestVolumeBrowser'
ARG TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH:-amd64} go build -mod=readonly -trimpath -ldflags='-s -w' -o /out/agent ./cmd/agent

FROM portainer/agent:2.45.5
COPY --from=agent-build /out/agent /app/agent
LABEL org.opencontainers.image.title="Portainer Agent CE 2.45.5 with bidirectional Docker upgrades for managed builds"
