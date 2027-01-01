# syntax=docker/dockerfile:1
# Only the optional browser-agent target can reuse a previously built companion.
ARG AGENT_BASE=companion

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

# Build with --target browser-agent for one image with two entry points. The
# normal agent still runs ./agent. Sessions run /app/browser with no host mounts.
FROM ${AGENT_BASE} AS browser-input
FROM debian:trixie-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979 AS browser-agent
RUN apt-get -o Acquire::Retries=1 update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends firefox-esr tigervnc-standalone-server xauth socat fonts-dejavu-core ca-certificates && rm -rf /var/lib/apt/lists/*
RUN groupadd -g 10001 browser && useradd -M -u 10001 -g 10001 -d /tmp/browser -s /usr/sbin/nologin browser
COPY --from=browser-input /app/ /app/
COPY --from=browser-input /root/.docker/config.json /root/.docker/config.json
COPY --chmod=0755 deploy/standalone/agent/browser/start.sh /app/browser
COPY --chmod=0755 deploy/standalone/agent/browser/session.sh /app/browser-session
COPY --chmod=0755 deploy/standalone/agent/browser/bridge.sh /app/browser-bridge
COPY --chmod=0644 deploy/standalone/agent/browser/policies.json /usr/share/firefox-esr/distribution/policies.json
ENV PATH="/app:${PATH}"
WORKDIR /app
LABEL io.portainer.agent="true" io.portainer.memory.protected="true" io.portainer.browser.runtime="firefox-esr-v1"
ENTRYPOINT ["./agent"]

# The existing release workflow builds this target, without any browser packages.
FROM companion AS release
