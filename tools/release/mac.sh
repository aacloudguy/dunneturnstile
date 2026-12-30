#!/bin/bash
# The Mac download for a release: signed with the Developer ID in this Mac's keychain, notarised by Apple and
# checked as Gatekeeper checks it. See RELEASE.md.
#   tools/release/mac.sh [--untagged | --attach]
# --untagged is for a test build of any clean commit. --attach adds the file to the draft release on GitHub.
# Needs a notarytool profile, by default dunnelearn-notary (NOTARY_PROFILE). Nothing here prints a password.
set -euo pipefail
cd "$(dirname "$0")/../.."
profile="${NOTARY_PROFILE:-dunnelearn-notary}"
fail() { echo "✗ $*" >&2; exit 1; }
[ -z "$(git status --porcelain)" ] || fail "the working tree isn't clean"
version=$(sed -nE 's/^## ([0-9]+\.[0-9]+\.[0-9]+).*/\1/p' CHANGELOG.md | head -1)
out="$HOME/DunneTurnstile-Releases/$version"
if [ "${1:-}" = --untagged ]; then out="$HOME/DunneTurnstile-Releases/test-$(git rev-parse --short HEAD)"
else git tag --points-at HEAD | grep -qx "v$version" || fail "HEAD isn't tagged v$version"; fi
tools/release/check-public.sh --need-words
id=$(security find-identity -v -p codesigning | awk '/Developer ID Application/ {print $2; exit}')
[ -n "$id" ] || fail "no Developer ID Application certificate in the keychain"
dmg=$(packaging/macos/build.sh "$version" "$out" "$id" | tail -1)
tools/release/check-built.sh --need-words "$dmg"
echo "Notarising (a few minutes)"
answer=$(xcrun notarytool submit "$dmg" --keychain-profile "$profile" --wait)
echo "$answer" | grep -q "status: Accepted" || { echo "$answer"; fail "Apple didn't accept it"; }
xcrun stapler staple -q "$dmg"; xcrun stapler validate -q "$dmg"
spctl -a -t open --context context:primary-signature -v "$dmg" 2>&1 | grep -q accepted || fail "Gatekeeper refuses the disk image"
mnt=$(mktemp -d); hdiutil attach -quiet -nobrowse -readonly -mountpoint "$mnt" "$dmg"
verdict=$(spctl -a -t exec -vv "$mnt/Install DunneTurnstile.app" 2>&1 || true); hdiutil detach -quiet "$mnt"
echo "$verdict" | grep -q "source=Notarized Developer ID" || fail "Gatekeeper refuses the installer: $verdict"
if [ "${1:-}" = --attach ]; then
  gh release download "v$version" -p SHA256SUMS -D "$out" --clobber
  (cd "$out" && name=$(basename "$dmg") && grep -v -F "$name" SHA256SUMS > sums || true; shasum -a 256 "$name" >> sums; mv sums SHA256SUMS)
  gh release upload "v$version" "$dmg" "$out/SHA256SUMS" --clobber
fi
echo "Done: $dmg"
