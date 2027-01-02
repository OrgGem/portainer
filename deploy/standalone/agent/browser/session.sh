#!/bin/sh
set -eu
umask 077
export HOME=/tmp/browser DISPLAY=:21
export XDG_RUNTIME_DIR="$HOME/runtime" XAUTHORITY="$HOME/.Xauthority"
export GDK_BACKEND=x11 MOZ_CRASHREPORTER_DISABLE=1 NO_AT_BRIDGE=1
mkdir -m 700 "$HOME" "$XDG_RUNTIME_DIR" "$HOME/profile"
mkdir -m 1777 /tmp/.X11-unix
touch "$XAUTHORITY"
cookie=$(mcookie)
xauth add "$DISPLAY" MIT-MAGIC-COOKIE-1 "$cookie"
# Firefox connects by socket path, which libxcb looks up as display 0.
xauth add :0 MIT-MAGIC-COOKIE-1 "$cookie"

# Container network mode shares loopback AND Linux abstract sockets with the
# application. Only filesystem sockets in this worker's private tmpfs are used.
# The clipboard is one way: the administrator can paste into the browser, and
# nothing copied inside it is sent back.
Xtigervnc "$DISPLAY" -auth "$XAUTHORITY" -nolisten tcp -nolisten local \
    -geometry 1280x720 -depth 24 -FrameRate 15 -AcceptSetDesktopSize=0 \
    -rfbport -1 -rfbunixpath "$HOME/rfb.sock" -rfbunixmode 0600 -SecurityTypes None \
    -AcceptCutText=1 -SendCutText=0 -SetPrimary=0 -SendPrimary=0 &
display_pid=$!
trap 'kill "$display_pid" 2>/dev/null || :' EXIT
while [ ! -S "$HOME/rfb.sock" ]; do
    kill -0 "$display_pid" || exit 1
    sleep 0.1
done

# A single ephemeral tab needs no spare content processes, disk cache or
# Firefox onboarding. Keep the default sandbox and site isolation intact.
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
DISPLAY=unix:/tmp/.X11-unix/X21 firefox-esr --no-remote --profile "$HOME/profile" --width 1280 --height 720 --kiosk "$1"
