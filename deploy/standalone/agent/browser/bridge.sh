#!/bin/sh
# Non-TTY Docker exec carries raw RFB through stdin/stdout. No network listener.
set -eu
[ "$(id -u)" = 10001 ] || exit 64
exec socat STDIO UNIX-CONNECT:/tmp/browser/rfb.sock,retry=150,interval=0.1
