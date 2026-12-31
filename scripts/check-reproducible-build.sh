#!/usr/bin/env bash

set -euo pipefail

# Rebuild the release targets with a fresh build cache and compare them with a
# reference build. The release workflow runs this script against dist/ right
# after make build-matrix, so the reference holds only the build-matrix output.
# The script exits 1 when a file set or a file byte differs, so the release
# gate fails on an unexpected binary difference. It removes its temporary
# directory on every path.
#
# usage: check-reproducible-build.sh [--self-test] [reference-dir]
#
# The reference directory is relative to the repository root and defaults to
# dist. VERSION selects the version of the rebuild and defaults to the source
# version of internal/version/version.txt. The rebuild uses the same checkout
# as the reference build, so both builds carry the same VCS stamp.

repository_root="$(git rev-parse --show-toplevel)"
cd "$repository_root"

usage() {
  printf 'usage: %s [--self-test] [reference-dir]\n' "$0" >&2
  exit 2
}

# compare_dirs reports one line per difference on stderr and returns 1 when
# the two directories do not hold the same entries with the same bytes. The
# listing covers every entry below the top directory, so a subdirectory on
# either side is compared. Two directories compare through their entries,
# not through cmp.
compare_dirs() {
  local left="$1" right="$2"
  local left_list right_list name
  left_list="$(cd "$left" && find . -mindepth 1 -print | LC_ALL=C sort)"
  right_list="$(cd "$right" && find . -mindepth 1 -print | LC_ALL=C sort)"
  if [ "$left_list" != "$right_list" ]; then
    printf 'file sets differ between %s and %s:\n' "$left" "$right" >&2
    diff <(printf '%s\n' "$left_list") <(printf '%s\n' "$right_list") >&2 || true
    return 1
  fi
  local status=0
  while IFS= read -r name; do
    # The herestring of an empty list still reads one empty line.
    [ -n "$name" ] || continue
    if [ -d "$left/$name" ] && [ -d "$right/$name" ]; then
      continue
    fi
    if ! cmp -s "$left/$name" "$right/$name"; then
      printf 'differs: %s\n' "$name" >&2
      status=1
    fi
  done <<< "$left_list"
  return "$status"
}

# self_test proves that the comparison accepts identical directories, two
# empty directories, and identical subdirectories, and refuses a byte
# difference, a missing file, an extra file, a nested byte difference, and a
# missing subdirectory.
self_test() {
  local tmp
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT
  mkdir -p "$tmp/a" "$tmp/b"
  printf 'same\n' > "$tmp/a/one"
  printf 'same\n' > "$tmp/b/one"
  printf 'same\n' > "$tmp/a/two"
  printf 'same\n' > "$tmp/b/two"
  if ! compare_dirs "$tmp/a" "$tmp/b"; then
    printf 'self-test failed: identical directories compared unequal\n' >&2
    exit 1
  fi
  printf 'changed\n' > "$tmp/b/one"
  if compare_dirs "$tmp/a" "$tmp/b" 2>/dev/null; then
    printf 'self-test failed: a byte difference passed the comparison\n' >&2
    exit 1
  fi
  printf 'same\n' > "$tmp/b/one"
  rm "$tmp/b/two"
  if compare_dirs "$tmp/a" "$tmp/b" 2>/dev/null; then
    printf 'self-test failed: a missing file passed the comparison\n' >&2
    exit 1
  fi
  printf 'same\n' > "$tmp/b/two"
  printf 'extra\n' > "$tmp/b/three"
  if compare_dirs "$tmp/a" "$tmp/b" 2>/dev/null; then
    printf 'self-test failed: an extra file passed the comparison\n' >&2
    exit 1
  fi
  rm "$tmp/b/three"
  # Two empty directories hold the same empty set of entries.
  mkdir -p "$tmp/empty-a" "$tmp/empty-b"
  if ! compare_dirs "$tmp/empty-a" "$tmp/empty-b"; then
    printf 'self-test failed: two empty directories compared unequal\n' >&2
    exit 1
  fi
  # Identical subdirectories compare equal, byte for byte.
  mkdir -p "$tmp/a/sub" "$tmp/b/sub"
  printf 'nested\n' > "$tmp/a/sub/file"
  printf 'nested\n' > "$tmp/b/sub/file"
  if ! compare_dirs "$tmp/a" "$tmp/b"; then
    printf 'self-test failed: identical subdirectories compared unequal\n' >&2
    exit 1
  fi
  # A nested byte difference is a difference.
  printf 'changed\n' > "$tmp/b/sub/file"
  if compare_dirs "$tmp/a" "$tmp/b" 2>/dev/null; then
    printf 'self-test failed: a nested byte difference passed the comparison\n' >&2
    exit 1
  fi
  # A subdirectory on one side only is a difference.
  printf 'nested\n' > "$tmp/b/sub/file"
  rm -rf "$tmp/b/sub"
  if compare_dirs "$tmp/a" "$tmp/b" 2>/dev/null; then
    printf 'self-test failed: a missing subdirectory passed the comparison\n' >&2
    exit 1
  fi
  rm -rf "$tmp"
  trap - EXIT
  printf 'self-test ok\n'
}

case "${1:-}" in
  --self-test)
    self_test
    exit 0
    ;;
  -h|--help)
    usage
    ;;
esac
if [ "$#" -gt 1 ]; then
  usage
fi

reference="${1:-dist}"
if [ ! -d "$reference" ]; then
  printf 'no reference directory: %s\n' "$reference" >&2
  exit 2
fi
version="${VERSION:-$(make -s print-version)}"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

printf 'rebuilding the release targets with a fresh build cache\n'
GOCACHE="$tmp/gocache" make build-matrix DIST="$tmp/dist" VERSION="$version"

if compare_dirs "$reference" "$tmp/dist"; then
  printf 'reproducible build: every target matches %s\n' "$reference"
else
  printf 'reproducible build failed: the clean rebuild differs from %s\n' "$reference" >&2
  exit 1
fi
