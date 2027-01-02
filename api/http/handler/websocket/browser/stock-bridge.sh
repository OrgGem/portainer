# Non-TTY Docker exec carries raw RFB through stdin/stdout. No network listener.
set -eu
[ "$(id -u)" = 10001 ] || exit 64
tries=0
while [ ! -S /tmp/browser/relay.sock ]; do
    tries=$((tries + 1))
    [ "$tries" -le 150 ] || exit 1
    sleep 0.1
done
exec openssl s_client -quiet -nocommands -unix /tmp/browser/relay.sock 2>/dev/null
