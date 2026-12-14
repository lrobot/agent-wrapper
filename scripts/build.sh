#!/usr/bin/env bash
# Cross-compile cld and cdx for every supported platform.
#
# Go cross-compiles from any host with two environment variables and needs no
# extra toolchain: CGO is disabled, so the result is a static single binary.
#
# Usage: ./scripts/build.sh [version]
set -euo pipefail

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."

VERSION="${1:-0.0.0-dev}"
OUT="dist"

rm -rf "$OUT"
mkdir -p "$OUT"

# Keep the list in sync with the platforms documented in README.md. Asset names
# are what mise's github backend scores: os name plus architecture, prefixed
# with the repository name.
TARGETS=(
  "linux-x64"
  "linux-arm64"
  "darwin-x64"
  "darwin-arm64"
  "windows-x64"
  "windows-arm64"
)

for suffix in "${TARGETS[@]}"; do
  goos="${suffix%-*}"
  goarch="${suffix##*-}"
  case "$goarch" in
    x64) goarch="amd64" ;;
    arm64) goarch="arm64" ;;
  esac
  case "$goos" in
    darwin) export GOOS="darwin" ;;
    linux) export GOOS="linux" ;;
    windows) export GOOS="windows" ;;
  esac
  export GOARCH="$goarch"
  export CGO_ENABLED=0

  ext=""
  [ "$GOOS" = "windows" ] && ext=".exe"

  # All launchers ship from this repository and share a version.
  for name in agp agusage cld cdx; do
    out="$OUT/$name-$suffix$ext"
    printf '==> %s (%s/%s)\n' "$out" "$GOOS" "$GOARCH"
    go build -trimpath \
      -ldflags "-s -w -X main.version=$VERSION" \
      -o "$out" "./cmd/$name"
  done
done

printf '\n==> built %s\n' "$VERSION"
du -h "$OUT"/* | sort -h
