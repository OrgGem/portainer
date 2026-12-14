#!/usr/bin/env bash
# Disposable Linux Docker test of run.sh, using the collector image as
# namespace owner. Only the generated volume receives synthetic test files.
set -euo pipefail
export LOGSTORE_DIR
LOGSTORE_DIR=$(mktemp -d)
run=deploy/standalone/logstore/run.sh
image=$(sed -n 's/^image=//p' "$run")
volume=portainer-vector-$(cat /proc/sys/kernel/random/uuid)
runner=
id=
cleanup() {
  if [[ -n $runner ]]; then kill "$runner" 2>/dev/null || true; wait "$runner" || true; fi
  if [[ -n $id ]]; then
    docker rm -fv "portainer-logstore-${id:0:12}" >/dev/null 2>&1 || true
    docker rm -fv "$id" >/dev/null 2>&1 || true
  fi
  docker volume rm "$volume" >/dev/null 2>&1 || true
  rm -rf -- "$LOGSTORE_DIR"
}
docker volume create "$volume" >/dev/null
trap cleanup EXIT
CGO_ENABLED=0 go build -trimpath -mod=readonly -ldflags='-s -w' -o "$LOGSTORE_DIR/logstore" ./api/cmd/logstore
dest=12345678-1234-4321-8432-000000000000
echo '{"EnvironmentID":1,"QuotaMiB":1,"Destinations":{"'"$dest"'":1}}' > "$LOGSTORE_DIR/storage.json"
chmod 755 "$LOGSTORE_DIR" "$LOGSTORE_DIR/logstore"
chmod 644 "$LOGSTORE_DIR/storage.json"
id=$(docker run -d --pull never --network none --label io.portainer.log-export.storage-worker=1 \
  --mount "type=volume,source=$volume,target=/exports,readonly" --entrypoint /bin/sleep "$image" 240)
"$run" "$id" init
"$run" "$id" -manage-retention &
runner=$!
base=http://127.0.0.1:18686
check() {
  for _ in {1..20}; do
    if docker exec "$id" wget -Y off -qO- "$base/status" 2>/dev/null | grep -q "\"RemainingBytes\":$1,"; then
      return 0
    fi
    sleep 1
  done
  echo "Worker did not report $1 bytes remaining" >&2
  return 1
}
# Quota of 1 MiB minus the 8 KiB reserved by -manage-retention.
writable=$(( (1 << 20) - (8 << 10) ))
check "$writable"
docker exec "$id" wget -Y off -qO- --post-data=probe \
  "$base/write/env-1/host-$dest/stack-1/logs/db/rule-6ba7b810-9dad-41d1-80b4-00c04fd430c8/v1/2025/01/01/00.jsonl"
after_probe=$((writable - 6)) # probe and newline
check "$after_probe"
if "$run" "$id" init; then echo "Reinitialization should have failed" >&2; exit 1; fi
# The saved override must survive a replacement worker process. Include the
# policy metadata in the same private volume's byte budget.
request='{"EnvironmentID":1,"Days":7,"DestinationID":"'"$dest"'"}'
preview=$(docker exec "$id" wget -Y off -qO- --post-data="$request" "$base/retention")
confirm=$(python3 -c 'import json,sys
print(json.dumps(dict(json.loads(sys.argv[1]), Confirm=True, PreviewID=json.loads(sys.argv[2])["PreviewID"])))' "$request" "$preview")
docker exec "$id" wget -Y off -qO- --post-data="$confirm" "$base/retention" | grep -q '"Applied":true'
remaining=$(docker exec "$id" wget -Y off -qO- "$base/status" | python3 -c 'import json,sys
print(json.load(sys.stdin)["RemainingBytes"])')
test "$remaining" -lt "$after_probe"
docker stop -t 1 "$id" >/dev/null
sleep 8
docker start "$id" >/dev/null
check "$remaining"
docker restart -t 1 "$id" >/dev/null
check "$remaining"
docker exec "$id" wget -Y off -qO- "$base/status" | grep -q "\"$dest\":7"
echo 'Worker reconnected and preserved quota after manual start and restart'
# A version change replaces the namespace owner. Rebind explicitly to the new
# full ID, keeping the same volume and never initializing it a second time.
if [[ ${TEST_VECTOR_IMAGES:-0} == 1 ]]; then
  previous=$(sed -n 's/^previous=//p' "$run")
  for ref in "$previous" "$image"; do
    kill "$runner"
    wait "$runner"
    runner=
    docker rm -fv "$id" >/dev/null
    id=$(docker run -d --pull never --network none --label io.portainer.log-export.storage-worker=1 \
      --mount "type=volume,source=$volume,target=/exports,readonly" --entrypoint /bin/sleep "$ref" 240)
    "$run" "$id" -manage-retention &
    runner=$!
    check "$remaining"
    docker exec "$id" wget -Y off -qO- "$base/status" | grep -q "\"$dest\":7"
    echo "Rebound worker with unchanged quota and retention on $ref"
  done
fi
