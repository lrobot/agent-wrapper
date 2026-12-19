#!/usr/bin/env bash
# Cross-compile agp, agusage, cld, cdx, and agent_server for every supported
# platform and package one archive per platform so
# `mise use -g github:lrobot/agent-wrapper` installs all binaries in one step.
#
# Usage: ./scripts/build.sh [version]
set -euo pipefail

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."

VERSION="${1:-0.0.0-dev}"
OUT="dist"

printf '==> building agent_server web UI\n'
(
  cd cmd/agent_server/web
  if [ ! -d node_modules ]; then
    pnpm install --frozen-lockfile || pnpm install
  fi
  pnpm build
)

rm -rf "$OUT"
mkdir -p "$OUT"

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

  stage="$OUT/stage-$suffix"
  mkdir -p "$stage"

  for name in agp agusage cld cdx agent_server; do
    out="$stage/$name$ext"
    printf '==> %s (%s/%s)\n' "$out" "$GOOS" "$GOARCH"
    go build -trimpath \
      -ldflags "-s -w -X main.version=$VERSION" \
      -o "$out" "./cmd/$name"
  done

  if [ "$GOOS" = "windows" ]; then
    archive="$OUT/agent-wrapper-$suffix.zip"
    (cd "$stage" && zip -q "../$(basename "$archive")" ./*)
  else
    archive="$OUT/agent-wrapper-$suffix.tar.gz"
    tar -czf "$archive" -C "$stage" .
  fi
  rm -rf "$stage"
done

printf '\n==> built %s\n' "$VERSION"
du -h "$OUT"/* | sort -h
