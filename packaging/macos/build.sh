#!/bin/bash
# Builds the Mac download on a Mac: universal, for macOS 13 and newer.
#   packaging/macos/build.sh VERSION OUTPUT-FOLDER [SIGNING-IDENTITY]
# Without an identity it is signed for this Mac only: good for a test, not for publishing.
set -euo pipefail
version=$1; mkdir -p "$2"; out=$(cd "$2" && pwd); id=${3:--}
cd "$(dirname "$0")/../.."
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
for arch in arm64 amd64; do
  CGO_ENABLED=0 GOOS=darwin GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$tmp/$arch" .
done
app="$tmp/disk/Install DunneTurnstile.app"; mkdir -p "$tmp/disk"
osacompile -o "$app" packaging/macos/install.applescript
files="$app/Contents/Resources/files"; mkdir -p "$files"
lipo -create "$tmp/arm64" "$tmp/amd64" -output "$files/dunneturnstile"
cp install.sh LICENSE THIRD_PARTY_NOTICES.md "$files/"
plist="$app/Contents/Info.plist"
set_key() { plutil -replace "$1" -string "$2" "$plist"; }
set_key CFBundleIdentifier com.dunnecorp.dunneturnstile.installer
set_key CFBundleName "Install DunneTurnstile"
set_key CFBundleShortVersionString "$version"
set_key CFBundleVersion "$version"
set_key LSMinimumSystemVersion 13.0
set_key NSHumanReadableCopyright "Dunne, Corp. MIT licence"
for key in $(plutil -p "$plist" | sed -n 's/^  "\(NS[A-Za-z]*UsageDescription\)".*/\1/p'); do plutil -remove "$key" "$plist"; done # osacompile asks for everything
xattr -cr "$app"
stamp=--timestamp; [ "$id" != - ] || stamp=--timestamp=none
codesign --force --options runtime $stamp --identifier com.dunnecorp.dunneturnstile -s "$id" "$files/dunneturnstile"
codesign --force --options runtime $stamp -s "$id" "$app"
codesign --verify --strict --deep "$app"
cp LICENSE "$tmp/disk/LICENSE.txt"
dmg="$out/DunneTurnstile-$version-macos-universal.dmg"; rm -f "$dmg"
hdiutil create -quiet -volname "DunneTurnstile $version" -srcfolder "$tmp/disk" -fs HFS+ -format UDZO "$dmg"
[ "$id" = - ] || codesign --force --timestamp -s "$id" "$dmg"
echo "$dmg"
