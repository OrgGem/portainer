# syntax=docker/dockerfile:1

FROM golang:1.26.12-bookworm AS agent-build
WORKDIR /src
# Portainer Agent CE 2.45.6, pinned independently from the server working tree.
RUN git clone https://github.com/portainer/agent.git agent && cd agent && git checkout --detach d53b9bade3133e992eee337373ac931850282acd
COPY . /src/server-ce
COPY deploy/standalone/agent/local.go.overlay /src/agent/http/proxy/local.go
COPY deploy/standalone/agent/local_upgrade_test.go.overlay /src/agent/http/proxy/local_upgrade_test.go
COPY deploy/standalone/agent/host_handler.go.overlay /src/agent/http/handler/host/handler.go
COPY deploy/standalone/agent/host_metrics.go.overlay /src/agent/http/handler/host/host_metrics.go
COPY deploy/standalone/agent/host_memory_test.go.overlay /src/agent/http/handler/host/host_memory_test.go
COPY deploy/standalone/agent/host_memory_priority.go.overlay /src/agent/http/handler/host/host_memory_priority.go
COPY deploy/standalone/agent/host_memory_priority_test.go.overlay /src/agent/http/handler/host/host_memory_priority_test.go
COPY deploy/standalone/agent/browse_handler.go.overlay /src/agent/http/handler/browse/handler.go
COPY deploy/standalone/agent/browse_volume.go.overlay /src/agent/http/handler/browse/browse_volume.go
COPY deploy/standalone/agent/browse_volume_test.go.overlay /src/agent/http/handler/browse/browse_volume_test.go
WORKDIR /src/agent
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 go test -mod=readonly ./http/proxy ./http/handler/browse ./http/handler/host -run 'TestLocalProxyUpgrade|TestVolumeBrowser|TestDockerStorage|TestHost'
ARG TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH:-amd64} go build -mod=readonly -trimpath -ldflags='-s -w' -o /out/agent ./cmd/agent

FROM portainer/agent:2.45.6 AS companion
COPY --from=agent-build /out/agent /app/agent
LABEL io.portainer.memory.protected="true"
LABEL org.opencontainers.image.title="Portainer Agent CE 2.45.6 with bidirectional Docker upgrades for managed builds"

FROM companion AS release
