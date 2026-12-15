# syntax=docker/dockerfile:1
FROM golang:1.26.11-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY api/stacks/logsync ./api/stacks/logsync
COPY api/cmd/logsync ./api/cmd/logsync
ARG TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH:-amd64} go build -mod=readonly -trimpath -ldflags='-s -w' -o /out/logsync ./api/cmd/logsync
FROM scratch
COPY --chmod=0555 --from=build /out/logsync /logsync
ENTRYPOINT ["/logsync"]
