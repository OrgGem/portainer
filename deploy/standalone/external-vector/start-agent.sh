#!/bin/sh
# Keep Agent reachable while Vector recovers from a bad operator configuration.
# A Docker stop should still give both processes a chance to drain.
set -u
/app/agent &
agent=$!
(
    child=
    trap 'if [ -n "$child" ]; then kill -TERM "$child" 2>/dev/null; wait "$child"; fi; exit 0' TERM INT
    while :; do
        vector "$@" &
        child=$!
        wait "$child"
        child=
        sleep 5
    done
) &
supervisor=$!
trap 'kill -TERM "$supervisor" "$agent" 2>/dev/null; wait; exit 0' TERM INT
wait "$agent"
status=$?
kill -TERM "$supervisor" 2>/dev/null
wait "$supervisor"
exit "$status"
