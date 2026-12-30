#!/bin/bash
# Refuses built files that hold the builder's own details: home folders, disks, home addresses, private words.
#   tools/release/check-built.sh [--need-words] <program | folder | .dmg>
# The Windows setup is compressed, so packaging/build.sh checks the files that go into it. The name on the
# Apple certificate is fine: every signed program shows it.
set -euo pipefail
. "$(cd "$(dirname "$0")" && pwd)/private-words.sh"
need=0; [ "${1:-}" != --need-words ] || { need=1; shift; }
item="${1:?give the built file or folder}"
tmp=$(mktemp -d); mounted=
trap '[ -z "$mounted" ] || hdiutil detach -quiet "$tmp/dmg"; rm -rf "$tmp"' EXIT
dir=$item
case "$item" in *.dmg) mkdir "$tmp/dmg"; hdiutil attach -quiet -nobrowse -readonly -mountpoint "$tmp/dmg" "$item"; mounted=1; dir="$tmp/dmg" ;; esac
export LC_ALL=C
find "$dir" -type f -exec cat {} + > "$tmp/all"
[ -s "$tmp/all" ] || { echo "✗ nothing in $item" >&2; exit 1; }
tr -d '\000' < "$tmp/all" > "$tmp/all16" # Windows' UTF-16
fail=0
hits=$(cat "$tmp/all" "$tmp/all16" | grep -a -o -i -E -e '/User[s]/[a-z0-9._-]+' -e '/Volume[s]/[a-z0-9._-]+' -e '/home/[a-z0-9._-]+/' -e '[a-z]:\\User[s]\\[a-z0-9._-]+' \
  -e '(^|[^0-9.])10\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}([^0-9.]|$)' | sort -u || true)
[ -z "$hits" ] || { echo "✗ paths or addresses in $item:"; echo "$hits" | head -10; fail=1; }
need_words "$need"
signer=
if command -v codesign >/dev/null; then
  app=$(find "$dir" -maxdepth 1 -name '*.app' | head -1)
  [ -z "$app" ] || signer=$(codesign -dvv "$app" 2>&1 | sed -nE 's/^Authority=[^:]+: (.+) \([A-Z0-9]+\)$/\1/p' | head -1)
fi
private_words built | { grep -v -x -F -e "${signer:-(unsigned)}" || true; } > "$tmp/words"
if [ -s "$tmp/words" ] && cat "$tmp/all" "$tmp/all16" | grep -a -q -i -F -f "$tmp/words"; then echo "✗ a private word in $item"; fail=1; fi
[ "$fail" = 0 ] || exit 1
echo "✓ nothing private in $(basename "$item")"
