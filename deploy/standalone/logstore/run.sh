#!/usr/bin/env bash
# Run on the collector host. Pin the full container ID across stop/start.
set -euo pipefail
if [[ ! ${1:-} =~ ^[0-9a-f]{64}$ || $# -gt 3 ]]; then
  echo "Usage: $0 VECTOR_CONTAINER_ID [init | -manage-retention [-apply-retention]]" >&2
  exit 2
fi
vector=$1
shift
for option in "$@"; do
  case "$option" in
    init) [[ $# == 1 ]] || exit 2 ;;
    -manage-retention|-apply-retention) ;;
    *) echo "Unknown worker option" >&2; exit 2 ;;
  esac
done
dir=${LOGSTORE_DIR:-/etc/portainer-logstore}
if [[ $dir != /* || $dir == *,* ]]; then
  echo "LOGSTORE_DIR must be an absolute path without commas" >&2
  exit 2
fi
image=timberio/vector@sha256:de96ff111a4a060b655d75d0d2a3ced2e6d8c83399803b726e4800fc2a1dd343
previous=timberio/vector@sha256:149c77c09aabf16a3aa543abf9cea2e2152c1d9a7d4a45669fe7ad05f4ed8b27
inspect() { docker container inspect --format "$1" "$vector"; }
if [[ $(inspect '{{.Config.Image}}') == "$previous" ]]; then image=$previous; fi
environment=$(inspect '{{index .Config.Labels "io.portainer.log-export.storage-worker"}}')
volume=$(inspect '{{range .Mounts}}{{if and (eq .Destination "/exports") (eq .Type "volume") (not .RW)}}{{.Name}}{{end}}{{end}}')
if [[ ! $environment =~ ^[1-9][0-9]*$ || ! $volume =~ ^portainer-vector-[0-9a-f-]{36}$ ||
      $(inspect '{{.Image}}') != "$(docker image inspect --format '{{.Id}}' "$image")" ]]; then
  echo "Expected a managed collector with HostWorker enabled and a read-only export volume" >&2
  exit 1
fi
mount="type=volume,source=$volume,target=/exports"
if [[ ${1:-} == init ]]; then
  exec docker run --rm --pull never --network none --read-only --mount "$mount" \
    --entrypoint /bin/sh "$image" -ec 'entries=$(ls -A /exports)
      test -z "$entries" || { echo "Refusing to initialize a nonempty volume" >&2; exit 1; }
      chmod 0700 /exports && chown 65532:65532 /exports'
fi

# When Vector exits the PID namespace goes away. Join its new loopback
# namespace once Docker starts it again, even after a long manual pause.
name="portainer-logstore-${vector:0:12}"
child=
shutdown() {
  docker stop -t 15 "$name" >/dev/null 2>&1 || true
  if [[ -n $child ]]; then
    kill -TERM "$child" 2>/dev/null || true
    wait "$child" || true
  fi
  exit 0
}
trap shutdown TERM INT
while true; do
  if [[ $(inspect '{{.State.Status}}') == running ]]; then
    status=$(docker container inspect --format '{{.State.Status}} {{index .Config.Labels "io.portainer.log-export.exclude"}}' "$name" 2>/dev/null || true)
    if [[ -n $status && $status != "running "* && $status == *" true" ]]; then
      docker rm -f "$name" >/dev/null 2>&1 || true
    fi
    docker run --rm --pull never --name "$name" \
      --network "container:$vector" --pid "container:$vector" \
      --user 65532:65532 --cap-drop ALL --security-opt no-new-privileges:true --read-only \
      --label io.portainer.log-export.exclude=true --log-opt max-size=5m --log-opt max-file=2 --log-driver json-file \
      --mount "$mount" --mount "type=bind,source=$dir/logstore,target=/logstore,readonly" \
      --mount "type=bind,source=$dir/storage.json,target=/etc/portainer/storage.json,readonly" \
      --entrypoint /logstore "$image" -environment "$environment" "$@" &
    child=$!
    wait "$child" || true
    child=
  fi
  sleep 5 &
  wait $! || true
done
