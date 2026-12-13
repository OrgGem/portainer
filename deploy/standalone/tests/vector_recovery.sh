#!/usr/bin/env bash
# Run from the repository root on a disposable Linux Docker daemon with
# the images listed in LOG-AGENT.md cached. Only the test Agent is stopped.
set -euo pipefail
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
src="$PWD/api/http/handler/stacks/log_collector.go"
# Isolate ownership from real collectors even when a test is interrupted.
sed -e 's/"portainer-vector"/"pt-vector-test-11g"/' \
    -e 's/"io.portainer.log-export.environment"/"io.portainer.log-export.test11g"/' \
    "$src" > "$tmp/collector.go"
grep -q '"pt-vector-test-11g"' "$tmp/collector.go"
grep -q '"io.portainer.log-export.test11g"' "$tmp/collector.go"
printf '{"Replace":{"%s":"%s/collector.go"}}' "$src" "$tmp" > "$tmp/overlay.json"
TEST_VECTOR_DOCKER=1 CGO_ENABLED=0 go test -overlay "$tmp/overlay.json" \
    -trimpath -mod=readonly -count=1 -v ./api/http/handler/stacks -run '^TestCollectorLive$'
