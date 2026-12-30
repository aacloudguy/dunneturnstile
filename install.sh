#!/bin/bash
# Installs or updates DunneTurnstile on macOS or Linux, for you alone. Needs no administrator rights.
#   ./install.sh [--lan | --no-lan | --uninstall]
# --lan lets other devices on your home network take turns too, such as an iPad. Each still needs a code
# first. --no-lan closes that again. Without either, an update leaves it as it is.
# In a release it installs the program beside it. In a source tree it builds the program first (needs Go).
set -euo pipefail
cd "$(dirname "$0")"
name=dunneturnstile
bin="$HOME/.local/bin/$name"
system=$(uname -s)
case "$system" in
  Darwin)
    label=com.dunnecorp.$name
    plist="$HOME/Library/LaunchAgents/$label.plist"
    data="$HOME/Library/Application Support/DunneTurnstile"
    log="$HOME/Library/Logs/$name.log"
    domain="gui/$(id -u)" ;;
  Linux)
    unit="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user/$name.service"
    data="${XDG_CONFIG_HOME:-$HOME/.config}/$name"
    log="journalctl --user -u $name" ;;
  *) echo "This installer is for macOS and Linux. On Windows use install.ps1." >&2; exit 2 ;;
esac

has_systemd() { command -v systemctl >/dev/null && systemctl --user show-environment >/dev/null 2>&1; }

stop() {
  if [ "$system" = Darwin ]; then
    launchctl bootout "$domain/$label" 2>/dev/null || true
    for _ in $(seq 50); do launchctl print "$domain/$label" >/dev/null 2>&1 || return 0; sleep 0.2; done
    echo "The running service did not stop." >&2; exit 1
  elif has_systemd; then
    systemctl --user stop "$name" 2>/dev/null || true
  fi
}

lan=
case "${1:-}" in
  --lan) lan=on ;;
  --no-lan) lan=off ;;
  --uninstall)
    stop
    if [ "$system" = Darwin ]; then
      rm -f "$plist"
    else
      if has_systemd; then systemctl --user disable "$name" 2>/dev/null || true; fi
      rm -f "$unit"
      if has_systemd; then systemctl --user daemon-reload; fi
    fi
    rm -f "$bin"
    echo "Removed. Your settings are still in $data"
    exit ;;
  "") ;;
  *) echo "Usage: ./install.sh [--lan | --no-lan | --uninstall]" >&2; exit 2 ;;
esac

mkdir -p "$(dirname "$bin")"
if [ -f go.mod ]; then
  command -v go >/dev/null || { echo "Building from source needs Go: https://go.dev/dl/. Or download a release, which needs nothing." >&2; exit 1; }
  CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$bin.new" .
else
  cat "$name" > "$bin.new" # not cp, which would keep the mark that macOS puts on downloads
  chmod 755 "$bin.new"
fi
"$bin.new" version
"$bin.new" prepare --data "$data"   # the settings, the certificate and your key, closed to other accounts before the first start
case "$lan" in
  on) "$bin.new" share --data "$data" ;;
  off) "$bin.new" share --off --data "$data" ;;
esac

if [ "$system" = Darwin ]; then
  mkdir -p "$(dirname "$plist")" "$(dirname "$log")"
  xml() { sed 's/&/\&amp;/g; s/</\&lt;/g' <<<"$1"; }
  cat > "$plist" <<END
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>$label</string>
  <key>ProgramArguments</key><array><string>$(xml "$bin")</string><string>serve</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ProcessType</key><string>Interactive</string>
  <key>StandardErrorPath</key><string>$(xml "$log")</string>
</dict></plist>
END
  plutil -lint -s "$plist"
  stop
  mv -f "$bin.new" "$bin"
  [ ! -f "$log" ] || [ "$(stat -f %z "$log")" -lt 1048576 ] || mv -f "$log" "$log.old"
  launchctl bootstrap "$domain" "$plist"
else
  if ! has_systemd; then
    mv -f "$bin.new" "$bin"
    echo "Installed $bin, but found no systemd for your account, so nothing starts it."
    echo "Start it yourself, or from your own service manager: $bin serve"
    exit
  fi
  mkdir -p "$(dirname "$unit")"
  cat > "$unit" <<END
[Unit]
Description=DunneTurnstile: turns for this computer's cores, RAM and GPU

[Service]
ExecStart="$bin" serve
Restart=always
RestartSec=3
NoNewPrivileges=yes
UMask=0077

[Install]
WantedBy=default.target
END
  stop
  mv -f "$bin.new" "$bin"
  systemctl --user daemon-reload
  systemctl --user enable --now "$name"
fi

for _ in $(seq 25); do
  if "$bin" status 2>/dev/null; then
    case ":$PATH:" in *":$HOME/.local/bin:"*) ;; *)
      echo "Your PATH lacks $HOME/.local/bin, so use the full path $bin, or see Help on the status page." ;;
    esac
    echo "Installed. To open the status page with your controls: $bin open"
    echo "Without them it is at the address after \"listen\" in $data/config.json, normally http://127.0.0.1:7790"
    if [ "$lan" = on ]; then
      echo "To add a device: open the page and click \"Add a device\", or run: $bin pair"
      echo "Other devices reach this computer over https, from your local network only."
      echo "If this computer has a firewall, let your home network reach its TCP port 7790."
    fi
    if [ "$system" = Linux ]; then echo "To keep it running while you are logged out: loginctl enable-linger"; fi
    exit
  fi
  sleep 0.4
done
echo "The service did not answer. If you changed \"listen\", set DUNNETURNSTILE_URL to match. Its log: $log" >&2
exit 1
