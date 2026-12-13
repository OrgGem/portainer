#!/usr/bin/env bash
# Run from the repo root against a disposable local Linux Docker daemon.
# The test process needs Docker API access. Only run trusted source code.
set -euo pipefail

test -f api/http/handler/stacks/log_collector.go
image=timberio/vector@sha256:de96ff111a4a060b655d75d0d2a3ced2e6d8c83399803b726e4800fc2a1dd343
tmp=$(mktemp -d)
volume=''
runner=''
writer=''
other=''
cleanup() {
    if [[ -n "$runner" ]]; then docker rm -f "$runner" >/dev/null || true; fi
    if [[ -n "$other" ]]; then docker rm -f "$other" >/dev/null || true; fi
    if [[ -n "$writer" ]]; then docker rm -f "$writer" >/dev/null || true; fi
    if [[ -n "$volume" ]]; then docker volume rm "$volume" >/dev/null || true; fi
    rm -rf -- "$tmp"
}
trap cleanup EXIT

# Keep the test identity separate from any real Vector instance. The code
# under test, the Docker client factory and the pinned image are unchanged.
src="$PWD/api/http/handler/stacks/log_collector.go"
sed -e 's/"portainer-vector"/"pt-vector-handoff-test"/' \
    -e 's/"io.portainer.log-export.environment"/"io.portainer.log-export.test-handoff"/' \
    "$src" > "$tmp/collector.go"
printf '{"Replace":{"%s":"%s/collector.go"}}' "$src" "$tmp" > "$tmp/overlay.json"
CGO_ENABLED=0 go test -overlay "$tmp/overlay.json" -trimpath -mod=readonly \
    -c -o "$tmp/handoff.test" ./api/http/handler/stacks
chmod 755 "$tmp" "$tmp/handoff.test"

volume=$(docker volume create)
path=$(docker volume inspect --format '{{.Mountpoint}}' "$volume")
quota=$(docker run --rm --pull=never --network=none --cap-drop=ALL -v "$volume:/fixture" \
    alpine:latest sh -ec '
        chmod 0700 /fixture
        set -- $(stat -f -c "%S %b" /fixture)
        echo $((($1 * $2 + 1048575) / 1048576))
    ')
writer=$(docker run --rm --pull=never -d --network=none --cap-drop=ALL alpine:latest \
    sh -c 'i=0; while test $i -lt 1200; do i=$((i+1)); echo "local-$i"; sleep 0.25; done')
other=$(docker run --rm --pull=never -d --network=none --cap-drop=ALL alpine:latest \
    sh -c 'i=0; while test $i -lt 6000; do i=$((i+1)); echo "peer-$i" >&2; sleep 0.08; done')
# Only this disposable test volume uses the filesystem capacity as its quota.
# Never increase an actual environment's quota to pass a migration check.
runner=$(docker run --rm --pull=never -d --network=none --cap-drop=ALL \
    --tmpfs /quota:size=4m,mode=0700 -e TEST_HANDOFF_QUOTA=1 \
    -v "$tmp:/fixtures:ro" -v /var/run/docker.sock:/var/run/docker.sock:ro \
    -v "$volume:/exports" -e TEST_HANDOFF_SOURCE="$writer" -e TEST_HANDOFF_PEER="$other" \
    -e PORTAINER_LOG_EXPORT_ROOT=/exports -e PORTAINER_LOG_EXPORT_HOST_ROOT="$path" \
    -e PORTAINER_LOG_EXPORT_MAX_MIB="$quota" -e PORTAINER_VECTOR_BINARY=/usr/local/bin/vector \
    --entrypoint /bin/sleep "$image" 300)
docker exec "$runner" /fixtures/handoff.test -test.v -test.run '^TestCollectorLocal(Handoff|Quota)Live$'
