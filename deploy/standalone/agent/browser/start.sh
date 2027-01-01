#!/bin/sh
# The Server validates the destination and grants one private session to an
# administrator. Keep the absolute deadline here even if the Agent disconnects.
set -eu
[ "$(id -u)" = 10001 ] && [ "$#" = 2 ] || exit 64
case "$1" in
    http://*|https://*) ;;
    *) exit 64 ;;
esac
case "$2" in
    ''|*[!0-9]*|0*|?????*) exit 64 ;;
esac
[ "$2" -le 3600 ] || exit 64
exec timeout --kill-after=2s "${2}s" /app/browser-session "$1"
