#!/usr/bin/env bash
# Linux Docker test with two cached, digest-pinned images. Only the collector
# name and ownership label differ in the test binary.
set -euo pipefail
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
src=$PWD/api/http/handler/stacks/log_collector.go
for pin in collectorImage previousImage; do
  ref=$(sed -n "s/.*$pin *= \\\"\\(timberio.*\\)\\\"/\\1/p" "$src")
  docker image inspect "$ref" --format '{{.Id}}'
done
name=pt11j-$(cat /proc/sys/kernel/random/uuid)
sed -e "s/\"portainer-vector\"/\"$name-vector\"/" \
    -e "s/io.portainer.log-export.environment/io.portainer.log-export.$name/" "$src" > "$tmp/collector.go"
grep -q "$name-vector" "$tmp/collector.go"
grep -q "io.portainer.log-export.$name" "$tmp/collector.go"
printf '{"Replace":{"%s":"%s/collector.go"}}' "$src" "$tmp" > "$tmp/overlay.json"
TEST_VECTOR_DOCKER=1 TEST_VECTOR_IMAGES=1 CGO_ENABLED=0 go test -overlay "$tmp/overlay.json" \
   -mod=readonly -trimpath -count=1 -v ./api/http/handler/stacks -run '^TestCollectorLive$'
