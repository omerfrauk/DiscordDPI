#!/bin/bash
# Builds DiscordDPI.app for Intel and Apple silicon Macs, without an Apple signature.
# Usage: build-macos-app.sh [output folder], build/ by default.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
app="${1:-$root/build}/DiscordDPI.app"
helpers="$app/Contents/Helpers"
resources="$app/Contents/Resources"
export MACOSX_DEPLOYMENT_TARGET=13.0

CFLAGS="-arch arm64 -arch x86_64" LDFLAGS="-arch arm64 -arch x86_64" "$root/scripts/build-byedpi.sh"

rm -rf "$app"
mkdir -p "$app/Contents/MacOS" "$helpers" "$resources"

slices=()
for arch in arm64 x86_64; do
  options=(--package-path "$root/macos" --scratch-path "$root/macos/.build/$arch" -c release --triple "$arch-apple-macosx13.0")
  swift build "${options[@]}" --product DiscordDPI
  slices+=("$(swift build "${options[@]}" --show-bin-path)/DiscordDPI")
done
lipo -create "${slices[@]}" -output "$app/Contents/MacOS/DiscordDPI"
# Debug symbols contain the paths of the Mac that built them.
strip -S -x "$app/Contents/MacOS/DiscordDPI"

for arch in arm64 amd64; do
  (cd "$root/probe" && CGO_ENABLED=0 GOOS=darwin GOARCH=$arch \
    go build -trimpath -ldflags "-s -w" -o "$helpers/probe-$arch" ./cmd/probe)
done
lipo -create "$helpers/probe-arm64" "$helpers/probe-amd64" -output "$helpers/probe"
rm "$helpers/probe-arm64" "$helpers/probe-amd64"

cp "$root/third_party/byedpi/ciadpi" "$helpers/"
cp "$root/macos/Info.plist" "$app/Contents/"
cp "$root/shared/strategies.json" "$root/macos/DiscordDPI.icns" "$resources/"
cp "$root/third_party/byedpi/LICENSE" "$resources/ByeDPI-LICENSE.txt"
go_license="$(go env GOROOT)/LICENSE"
# Homebrew keeps the license one level above GOROOT.
[ -f "$go_license" ] || go_license="$(go env GOROOT)/../LICENSE"
cp "$go_license" "$resources/Go-LICENSE.txt"

for item in "$helpers/ciadpi" "$helpers/probe" "$app/Contents/MacOS/DiscordDPI"; do
  lipo "$item" -verify_arch arm64 x86_64
done
for item in "$helpers/ciadpi" "$helpers/probe" "$app"; do
  codesign --force --sign - "$item"
done
codesign --verify --deep --strict "$app"
echo "$app"
