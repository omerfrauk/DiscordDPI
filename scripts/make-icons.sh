#!/bin/bash
# Rebuilds the committed icon files from packaging/icon/icon.svg. Needs a Mac with Xcode.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
source="$root/packaging/icon"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
swiftc -o "$work/render" "$source/render.swift"

mkdir "$work/icon.iconset" "$work/windows"
for size in 16 32 128 256 512; do
  "$work/render" "$source/icon.svg" "$work/icon.iconset/icon_${size}x${size}.png" "$size"
  "$work/render" "$source/icon.svg" "$work/icon.iconset/icon_${size}x${size}@2x.png" "$((size * 2))"
done
iconutil -c icns -o "$root/macos/DiscordDPI.icns" "$work/icon.iconset"

# Windows icons fill their square, Mac icons have a margin.
sed 's/viewBox="0 0 1024 1024"/viewBox="92 92 840 840"/' "$source/icon.svg" > "$work/windows.svg"
for size in 16 20 24 32 40 48 64 256; do
  "$work/render" "$work/windows.svg" "$work/windows/$size.png" "$size"
done
python3 "$source/windows_resource.py" "$root/probe/cmd/discorddpi/icon_windows_amd64.syso" "$work"/windows/*.png
