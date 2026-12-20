package stacks

import (
	"context"
	"errors"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
)

// The Agent can be PID 1. Never signal the container, a process name or a
// user-supplied PID. The caller verifies the private PID namespace and mounts.
// Match the executable by inode and carefully preserve argv boundaries when
// checking the config file. Only one Vector daemon may own this data directory.
const externalVectorScript = `binary=$(command -v vector) || exit 40
if [ "$1" = check ]; then
    case "$("$binary" --version)" in "vector "*) ;; *) exit 40 ;; esac
fi
proc=
for p in /proc/[1-9]*; do
    [ "$p/exe" -ef "$binary" ] || continue
    [ -z "$proc" ] || exit 41
    proc=$p
done
[ -n "$proc" ] || exit 41
pid=${proc##*/}
awk '/^Uid:/ && $3 == 0 {ok=1} END {exit !ok}' "$proc/status" || exit 47
tr '\n\000' '\t\n' < "$proc/cmdline" | awk '
function config(path) {
    if (path == "/config/managed.json") managed++
    else if (path !~ /^\/[a-zA-Z0-9._+\/-]+$/ || path == "/config" || path ~ /^\/config\// || path ~ /(^|\/)\.\.?($|\/)|\/\//) bad=1
}
NR == 1 { next }
file { config($0); file=0; next }
value { value=0; next }
/^(-c|--config|--config-json)$/ { file=1; next }
/^(-c|--config|--config-json)=/ { sub(/^[^=]*=/, ""); config($0); next }
/^(-t|-r|-i|--threads|--log-format|--color|--require-healthy|--internal-log-rate-limit|--graceful-shutdown-limit-secs)$/ { value=1; next }
/^(-t|-r|-i|--threads|--log-format|--color|--require-healthy|--internal-log-rate-limit|--graceful-shutdown-limit-secs)=/ { next }
/^(-v+|-q+|--verbose|--quiet|--allow-empty-config|--no-graceful-shutdown-limit|--openssl-no-probe)$/ { next }
{ bad=1 }
END { exit (bad || file || value || managed != 1) }
' || exit 42
if tr '\n\000' '\t\n' < "$proc/environ" | grep -Eiq '^VECTOR_(WATCH_CONFIG=(true|1|yes|on)|CONFIG(_(DIR|JSON|YAML|TOML))?=.)'; then
    exit 42
fi
# The SIGHUP bit must already be set in the process signal handler mask.
grep -Eq '^SigCgt:.*[13579bdf]$' "$proc/status" || exit 43
started() {
    awk '$22 ~ /^[0-9]+$/ {print $22}' "$proc/stat"
}
ticks=$(started)
[ -n "$ticks" ] && [ "$proc/exe" -ef "$binary" ] && kill -0 "$pid" || exit 43
stamp=/var/lib/vector/portainer-process
case "$1" in
    check) ;;
    current)
        [ -f "$stamp" ] && [ ! -L "$stamp" ] && IFS= read -r previous < "$stamp" && [ "$previous" = "$pid $ticks" ] || exit 44
        ;;
    reload)
        umask 077
        tmp=$(mktemp "$stamp.XXXXXX") || exit 45
        trap 'rm -f "$tmp"' EXIT
        printf '%s %s\n' "$pid" "$ticks" > "$tmp" || exit 45
        [ "$ticks" = "$(started)" ] && [ "$proc/exe" -ef "$binary" ] && kill -HUP "$pid" || exit 43
        mv -fT "$tmp" "$stamp" || exit 45
        ;;
    *) exit 46 ;;
esac`

func externalVectorProcess(ctx context.Context, d *client.Client, id string, reload bool) error {
	if reload {
		return runExternalVector(ctx, d, id, "reload")
	}
	return runExternalVector(ctx, d, id, "check")
}

// A supervisor may replace its Vector child without restarting the Agent
// container. The stamp detects that change. The revision ACK is still required
// to prove that the process actually loaded the requested topology.
func externalVectorCurrent(ctx context.Context, d *client.Client, id string) error {
	return runExternalVector(ctx, d, id, "current")
}

func runExternalVector(ctx context.Context, d *client.Client, id, action string) error {
	code, err := collectorExec(ctx, d, id, container.ExecOptions{
		Cmd: []string{"/bin/sh", "-ec", externalVectorScript, "sh", action},
	})
	if err != nil {
		return errors.New("Cannot verify Vector through Docker exec. Check the container and /bin/sh")
	}
	switch code {
	case 0:
		return nil
	case 40:
		return errors.New("The container must provide the vector binary in PATH")
	case 41:
		return errors.New("Expected exactly one running Vector process in this container")
	case 42:
		return errors.New("Start Vector with --config /config/managed.json and disable config watching. Use explicit paths outside /config for additional files")
	case 43:
		return errors.New("Cannot verify the Vector process or its SIGHUP handler")
	case 44:
		return errors.New("Vector process changed since the last reload. Sync again")
	case 47:
		return errors.New("Run Vector as UID 0 inside the container to read private configuration and credential files")
	case 45:
		return errors.New("Cannot record the Vector process in /var/lib/vector")
	default:
		return errors.New("Cannot inspect the Vector process. Check the container shell and /proc access")
	}
}
