#!/usr/bin/env bash
# Builds build/DiscordDPI.exe for 64-bit Windows with the official ByeDPI binary inside.
set -euo pipefail

readonly url="https://github.com/hufrea/byedpi/releases/download/v0.17.3/byedpi-17.3-x86_64-w64.zip"
readonly digest="70d2c94147193cb915f9c6eb5144b8d404dacbcfa90bda2383b6b211afafa456"

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
assets="$root/probe/cmd/discorddpi/assets"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

curl -fsSL -o "$work/byedpi.zip" "$url"
# macOS has shasum, Git for Windows has sha256sum.
check=(shasum -a 256)
command -v shasum >/dev/null || check=(sha256sum)
(cd "$work" && echo "$digest  byedpi.zip" | "${check[@]}" -c -)
mkdir "$work/byedpi"
# bsdtar opens zip files; Windows has it next to the GNU tar of Git.
tar=tar
[ -z "${SYSTEMROOT:-}" ] || tar="$SYSTEMROOT/System32/tar.exe"
(cd "$work/byedpi" && "$tar" -xf ../byedpi.zip)

mkdir -p "$assets" "$root/build"
cp "$(find "$work/byedpi" -name 'ciadpi*.exe' | head -1)" "$assets/ciadpi.exe"
cp "$root/shared/strategies.json" "$root/packaging/windows/LISANSLAR.txt" "$assets/"

cd "$root/probe"
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H windowsgui" \
  -o "$root/build/DiscordDPI.exe" ./cmd/discorddpi
echo "$root/build/DiscordDPI.exe"
