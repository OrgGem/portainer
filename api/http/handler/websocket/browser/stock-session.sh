# Session for the unmodified jlesage/firefox-esr image. The Server passes this
# script and its arguments to the worker, so nothing is added to the image.
# $1 is the validated loopback URL, $2 the Firefox enterprise policies.
# $3 and $4 are the server-validated resolution and frame rate.
set -eu
[ "$(id -u)" = 10001 ] && [ "$#" = 4 ] || exit 64
umask 077
export HOME=/tmp/browser
export XDG_RUNTIME_DIR="$HOME/runtime" GDK_BACKEND=x11 MOZ_CRASHREPORTER_DISABLE=1 NO_AT_BRIDGE=1
mkdir -m 700 "$HOME" "$XDG_RUNTIME_DIR" "$HOME/profile"
mkdir -m 1777 /tmp/.X11-unix
mkdir /etc/firefox/policies
printf '%s' "$2" > /etc/firefox/policies/policies.json

# Container network mode shares loopback AND Linux abstract sockets with the
# application. Only filesystem sockets in this worker's private tmpfs are used.
# This image's Xvnc has a separate security setting for Unix socket clients.
# The clipboard is one way: the administrator can paste into the browser, and
# nothing copied inside it is sent back.
Xvnc :21 -nolisten tcp -nolisten local -geometry "$3" -depth 24 -FrameRate "$4" -AcceptSetDesktopSize=0 \
    -rfbport=-1 -rfbunixpath="$HOME/rfb.sock" -rfbunixmode=0600 \
    -SecurityTypes=None -InternalConnectionSecurityTypes=None \
    -AcceptCutText=1 -SendCutText=0 -SetPrimary=0 -SendPrimary=0 &
display_pid=$!
while [ ! -S "$HOME/rfb.sock" ]; do
    kill -0 "$display_pid" || exit 1
    sleep 0.1
done

# The image has no socat. Its nginx and openssl can join the Docker exec's
# stdin and stdout to the VNC socket: TLS exists only because s_client requires
# it, and both ends of this relay stay inside the worker.
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 1 -subj /CN=relay \
    -keyout "$HOME/relay.key" -out "$HOME/relay.crt" 2>/dev/null
cat > "$HOME/nginx.conf" <<CONF
daemon off;
master_process off;
pid $HOME/nginx.pid;
error_log stderr crit;
events { worker_connections 16; }
stream {
    server {
        listen unix:$HOME/relay.sock ssl;
        ssl_certificate $HOME/relay.crt;
        ssl_certificate_key $HOME/relay.key;
        proxy_pass unix:$HOME/rfb.sock;
        proxy_timeout 1h;
    }
}
CONF
/opt/base/sbin/nginx -e stderr -p "$HOME/" -c "$HOME/nginx.conf" &
relay_pid=$!
while [ ! -S "$HOME/relay.sock" ]; do
    kill -0 "$relay_pid" || exit 1
    sleep 0.1
done

cat > "$HOME/profile/user.js" <<'PREFS'
user_pref("browser.aboutwelcome.enabled", false);
user_pref("browser.cache.disk.enable", false);
user_pref("browser.newtabpage.enabled", false);
user_pref("browser.privatebrowsing.autostart", true);
user_pref("browser.startup.page", 0);
user_pref("browser.shell.checkDefaultBrowser", false);
user_pref("dom.ipc.processPrelaunch.enabled", false);
user_pref("network.captive-portal-service.enabled", false);
user_pref("network.connectivity-service.enabled", false);
PREFS
# A socket path, not ":21": libxcb tries the abstract socket first for ":21",
# and the application could listen there and take over the browser's display.
DISPLAY=unix:/tmp/.X11-unix/X21 firefox-esr --no-remote --profile "$HOME/profile" --width "${3%x*}" --height "${3#*x}" --kiosk "$1"
