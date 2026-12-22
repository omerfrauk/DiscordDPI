#!/usr/bin/env bash
# Builds ByeDPI (ciadpi) from source at the commit pinned in third_party/byedpi.commit.
set -euo pipefail

readonly tag="v0.17.3"
readonly repo="https://github.com/hufrea/byedpi"

fail() {
  echo "build-byedpi: $*" >&2
  exit 1
}

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
src="$root/third_party/byedpi"
expected="$(tr -d '[:space:]' < "$root/third_party/byedpi.commit")"

if [ ! -d "$src/.git" ]; then
  [ ! -e "$src" ] || fail "$src exists but is not a git checkout; remove it and retry"
  git -c advice.detachedHead=false clone --depth 1 --branch "$tag" "$repo" "$src"
fi

actual="$(git -C "$src" rev-parse HEAD)"
[ "$actual" = "$expected" ] || fail "commit mismatch: expected $expected, got $actual"

changes="$(git -C "$src" status --porcelain --untracked-files=no)"
[ -z "$changes" ] || fail "tracked files in $src were modified"

# Without this, make keeps a newer ciadpi or object file from somewhere else.
make -C "$src" clean
make -C "$src"
