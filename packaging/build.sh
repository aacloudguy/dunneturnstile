#!/bin/bash
# Builds the downloads for Windows and Linux. Runs on Linux, needs Go and NSIS (makensis).
#   packaging/build.sh VERSION OUTPUT-FOLDER
set -euo pipefail
version=$1; mkdir -p "$2"; out=$(cd "$2" && pwd)
cd "$(dirname "$0")/.."
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
export CGO_ENABLED=0
flags="-s -w -X main.version=$version"
texts="LICENSE THIRD_PARTY_NOTICES.md README.md SECURITY.md"

for arch in amd64 arm64; do
  label=$arch; [ "$arch" = arm64 ] || label=x64
  folder="$tmp/DunneTurnstile-$version-linux-$label"
  mkdir -p "$folder"
  GOOS=linux GOARCH=$arch go build -trimpath -ldflags "$flags" -o "$folder/dunneturnstile" .
  cp install.sh $texts "$folder/"
  tools/release/check-built.sh "$folder"
  tar -C "$tmp" --owner=0 --group=0 --numeric-owner -czf "$out/$(basename "$folder").tar.gz" "$(basename "$folder")"
done

win="$tmp/windows"; mkdir -p "$win"
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$flags" -o "$win/dunneturnstile.exe" .
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$flags -H=windowsgui -X main.mode=tray" -o "$win/dunneturnstile-tray.exe" .
cp install.ps1 $texts "$win/"
tools/release/check-built.sh "$win"
makensis -V2 -WX "-DVERSION=$version" "-DFILES=$win" "-DOUT=$out/DunneTurnstile-$version-windows-x64-setup.exe" packaging/windows/setup.nsi
ls -l "$out"
