#!/bin/bash
# Builds build/DiscordDPI-<version>-mac-deneme.zip, a trial package without an Apple signature.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

folder="$work/DiscordDPI"
mkdir "$folder"
"$root/scripts/build-macos-app.sh" "$folder"
cp "$root/packaging/macos/BENIOKU.txt" "$folder/"

version="$(plutil -extract CFBundleShortVersionString raw "$folder/DiscordDPI.app/Contents/Info.plist")"
zip="$root/build/DiscordDPI-$version-mac-deneme.zip"
rm -f "$zip"
ditto -c -k --norsrc --noextattr --keepParent "$folder" "$zip"
shasum -a 256 "$zip"
