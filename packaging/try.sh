#!/bin/bash
# Installs, updates and removes a finished download. For throwaway computers such as GitHub's: it would change a
# real installation.
#   packaging/try.sh FILE.dmg | FILE.tar.gz   VERSION
set -euo pipefail
[ -n "${CI:-}" ] || { echo "Only for a throwaway computer (set CI=1 there)." >&2; exit 2; }
file=$1; version=$2; tmp=$(mktemp -d); url=http://127.0.0.1:7790
bin="$HOME/.local/bin/dunneturnstile"
case "$file" in
  *.dmg)
    data="$HOME/Library/Application Support/DunneTurnstile"
    hdiutil attach -quiet -nobrowse -readonly -mountpoint "$tmp" "$file"
    page="${TMPDIR:-/tmp}/dunneturnstile-setup-page"
    setup() { # an error shows a window that nobody closes here, so it gets a minute
      rm -f "$page"
      DUNNETURNSTILE_SETUP=$1 perl -e 'alarm 60; exec { $ARGV[0] } @ARGV; exit 1' "$tmp/Install DunneTurnstile.app/Contents/MacOS/applet" || { echo "✗ setup $1 (exit $?): $(cat "$page" 2>&1)" >&2; tail -20 "$HOME/Library/Logs/dunneturnstile.log" >&2; exit 1; }
      [ "$1" = uninstall ] || need "the last step opens the page" grep -qx "$url" "$page"
    } ;;
  *)
    data="$HOME/.config/dunneturnstile"
    tar -xzf "$file" -C "$tmp" --strip-components 1
    setup() { "$tmp/install.sh" "--$1"; } ;;
esac
sharing() { "$bin" share --show --data "$data"; }
need() { echo "• $1"; shift; "$@" >/dev/null || { echo "✗ failed" >&2; exit 1; }; }
gone() { ! curl -s -m 3 "$url/status" >/dev/null; }
setup no-lan
need "version" test "$("$bin" version)" = "dunneturnstile $version"
need "closed" test "$(sharing)" = off
if "$bin" pair 2>/dev/null; then echo "✗ a code without sharing" >&2; exit 1; fi
need "claim" "$bin" claim --key kept --work "survives an update" --minutes 5 --cpu 1
setup lan
need "open" test "$(sharing)" = on
need "claim survived" grep -q kept <("$bin" status)
need "the key and the certificate are yours alone" test "$(find "$data" \( -name owner.key -o -name tls.key -o -name config.json \) \( -perm -040 -o -perm -004 \) | wc -l)" -eq 0
need "the owner's page link" grep -q '#unlock=' <("$bin" open --print)
if DUNNETURNSTILE_DATA="$tmp" "$bin" pair 2>/dev/null; then echo "✗ a code without the owner's key" >&2; exit 1; fi
code=$("$bin" pair | sed -nE 's/^Code ([0-9]{4}) ([0-9]{4}) ([0-9]{4}).*/\1\2\3/p')
secure=https://127.0.0.1:7790; client=$(mktemp -d)   # as on another computer; the download itself may be read-only
need "https on the same port" curl -sk -o /dev/null --pinnedpubkey "$(curl -s -H "X-DunneTurnstile-Token: $(cat "$data/owner.key")" "$url/owner/devices" | sed -nE 's/.*"curl_pin": "([^"]+)".*/\1/p')" "$secure/guide"
need "join" env DUNNETURNSTILE_DATA="$client" "$bin" join "$secure" --code "$code" --name try
need "a device takes turns" grep -q try <(DUNNETURNSTILE_DATA="$client" DUNNETURNSTILE_URL="$secure" "$bin" doctor)
need "a code works once" test "$(curl -s -o /dev/null -w '%{http_code}' -d "code=$code" "$url/pair")" = 410
need "the device is listed" grep -q try <("$bin" devices)
need "the device is removed" "$bin" devices remove try
if "$bin" devices | grep -q "  try"; then echo "✗ a removed device is still listed" >&2; exit 1; fi   # from this computer itself it would get in without a token anyway
setup no-lan
need "closed again" test "$(sharing)" = off
need "run" "$bin" run --key job --work check --minutes 1 --cpu 1 -- true
setup uninstall
need "removed" test ! -e "$bin"
need "stopped" gone
need "settings kept" test -f "$data/config.json"
echo "✓ $(basename "$file")"
