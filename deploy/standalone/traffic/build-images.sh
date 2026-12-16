#!/usr/bin/env bash
# Build the pilot images locally on a Debian amd64 builder. No registry push.
set -euo pipefail
cd "$(dirname "$0")/../../.."
[[ "$(uname -sm)" == "Linux x86_64" ]] || { echo "Linux amd64 required" >&2; exit 1; }

work="$(mktemp -d)"
trap 'rm -rf -- "$work"' EXIT
download() {
  if [[ -n "${TRAFFIC_DOWNLOAD_DIR:-}" ]]; then
    cp "$TRAFFIC_DOWNLOAD_DIR/$1" "$work/$1"
  else
    curl --fail --location --retry 3 --proto '=https' --output "$work/$1" "$2"
  fi
  echo "$3  $work/$1" | sha256sum -c -
}

download hap.deb https://deb.debian.org/debian/pool/main/h/haproxy/haproxy_3.4.9-1_amd64.deb \
  67c5b7271e8b993359cb8922815714c943743014a8489519b21d3f9ccf74c109
download dpa.tgz https://github.com/haproxytech/dataplaneapi/releases/download/v3.4.9/dataplaneapi_3.4.9_linux_x86_64.tar.gz \
  a2bc8b97529a29ba0d694d87de1790b661f19276cf94a69e6a1973acfabaa771

dpkg-deb -x "$work/hap.deb" "$work/deb"
root="$work/runtime"
mkdir -p "$root"/{usr/sbin,conf,bridge,ctl,tmp,etc/ssl/certs} "$work/tool"
install -m 755 "$work/deb/usr/sbin/haproxy" "$root/usr/sbin/"
if [[ -f /etc/ssl/certs/ca-certificates.crt ]]; then
  install -m 644 /etc/ssl/certs/ca-certificates.crt "$root/etc/ssl/certs/ca-certificates.crt"
fi
ldd "$root/usr/sbin/haproxy" > "$work/libs"
if grep -q 'not found' "$work/libs"; then
  cat "$work/libs" >&2
  exit 1
fi
while read -r lib; do
  dest=/lib/x86_64-linux-gnu
  [[ "$lib" == /lib64/* ]] && dest=/lib64
  install -D -m 755 "$lib" "$root$dest/$(basename "$lib")"
done < <(awk '$2 == "=>" && $3 ~ /^\// {print $3} $1 ~ /^\// && $1 !~ /:$/ && $2 ~ /^\(0x/ {print $1}' "$work/libs")

CGO_ENABLED=0 go build -trimpath -mod=readonly -ldflags='-s -w' -o "$work/tool/helper" ./api/cmd/traffic-helper
image() {
  tar --owner=0 --group=0 --numeric-owner -C "$1" -cf - . | docker import - "$2"
}
image "$work/tool" orggem/traffic-helper:1
image "$root" orggem/portainer-haproxy:3.4.9
tar -xzf "$work/dpa.tgz" -C "$work" dataplaneapi
install -m 755 "$work/dataplaneapi" "$root/usr/sbin/"
image "$root" orggem/portainer-dpa:3.4.9
