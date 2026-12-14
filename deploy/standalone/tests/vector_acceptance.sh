#!/usr/bin/env bash
# Linux Docker integration lab. Run only on a disposable daemon with cached images.
set -euo pipefail
tmp=$(mktemp -d)
engine=''
cleanup() {
    if [[ -n "$engine" ]]; then docker rm -fv "$engine" >/dev/null; fi
    rm -rf -- "$tmp"
}
trap cleanup EXIT
src=$PWD/api/http/handler/stacks/log_collector.go
graph=$PWD/api/stacks/logexport/collector.go
pinned=$(sed -n 's/.*collectorImage *= "\(timberio.*\)"/\1/p' "$src")
image=$(docker image inspect "$pinned" --format '{{.Id}}')
test "$image" = "$(docker image inspect timberio/vector:0.63.0-alpine --format '{{.Id}}')"
export LAB=pt11g-$(python3 -c 'import secrets;print(secrets.token_hex(5))')
# docker load on the second engine doesn't retain the manifest digest.
sed -e "s/\"portainer-vector\"/\"$LAB-vector\"/" \
    -e "s/io.portainer.log-export.environment/io.portainer.log-export.$LAB/" \
    -e "s|$pinned|$image|" "$src" > "$tmp/collector.go"
grep -q "$LAB-vector" "$tmp/collector.go"
grep -q "io.portainer.log-export.$LAB" "$tmp/collector.go"
# Only the test build redirects network sinks to loopback fixtures in the
# collector's network namespace. Keep the generated labels, keys and codecs.
sed -e '/sink = r.Loki.vectorConfig()/a\            sink["endpoint"] = "http://127.0.0.1:3100"
 /sink = r.Elastic.vectorConfig()/a\            sink["endpoints"] = []string{"http://127.0.0.1:9100"}
 /sink = r.S3.vectorConfig/a\            sink["endpoint"] = "http://127.0.0.1:9100"; sink["auth"] = map[string]string{"access_key_id":"fixture", "secret_access_key":"fixture"}
' "$graph" > "$tmp/sinks.go"
grep -q '127.0.0.1:9100' "$tmp/sinks.go"
printf '{"Replace":{"%s":"%s/collector.go","%s":"%s/sinks.go"}}' "$src" "$tmp" "$graph" "$tmp" > "$tmp/overlay.json"
CGO_ENABLED=0 go build -overlay "$tmp/overlay.json" -trimpath -mod=readonly \
    -ldflags='-s -w' -o "$tmp/portainer" ./api/cmd/portainer
chmod 755 "$tmp" "$tmp/portainer"
if [[ ${TEST_VECTOR_STORAGE:-0} == 1 ]]; then
    CGO_ENABLED=0 go build -trimpath -mod=readonly -ldflags='-s -w' -o "$tmp/logstore" ./api/cmd/logstore
    chmod 755 "$tmp/logstore"
fi
engine=$(docker run --pull=never --privileged --network bridge --user root --entrypoint sh -d docker:29-dind-rootless -c '
for i in /etc/subuid /etc/subgid; do printf "rootless:1:999\nrootless:1001:64536\n" > "$i"; done
mkdir /tmp/engine; chown rootless /tmp/engine
su rootless -s /bin/sh -c "export XDG_RUNTIME_DIR=/tmp/engine; exec rootlesskit --net=slirp4netns --port-driver=builtin --copy-up=/etc --copy-up=/run --subid-source=static dockerd --rootless --storage-driver=vfs --iptables=false --ip6tables=false --ip-forward=false --ip-masq=false --host=unix:///tmp/engine/docker.sock --host=unix:///var/run/docker.sock"
sleep 1800')
remote() { docker exec -i -u rootless -e DOCKER_HOST=unix:///tmp/engine/docker.sock "$engine" docker "$@"; }
for _ in {1..30}; do
    if remote info >/dev/null 2>&1; then break; fi
    sleep 1
done
docker save alpine:latest python:3.13-alpine portainer/agent:2.45.3 timberio/vector:0.63.0-alpine | remote load
test "$image" = "$(remote image inspect timberio/vector:0.63.0-alpine --format '{{.Id}}')"
remote run -d -p 9002:9001 -v /var/run/docker.sock:/var/run/docker.sock:ro --name transport portainer/agent:2.45.3
python3 -u deploy/standalone/tests/vector_acceptance.py "$tmp/portainer" "$engine"
