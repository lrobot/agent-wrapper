#!/usr/bin/env bash
# Publish the cross-platform archives as a GitHub release, which is what makes
# `mise use -g github:lrobot/agent-wrapper` work on Linux, macOS and Windows.
#
# Usage: ./scripts/release.sh <version>   # e.g. 0.2.0 -> tag v0.2.0
set -euo pipefail

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."

VERSION="${1:?usage: release.sh <version> (e.g. 0.2.0)}"
TAG="v$VERSION"
REPO="${AGENT_WRAPPER_REPO:-lrobot/agent-wrapper}"

if [[ -n "$(git status --porcelain)" ]]; then
  echo "ERROR: work tree is dirty; commit or stash before releasing" >&2
  exit 1
fi

if git rev-parse --quiet --verify "refs/tags/$TAG" >/dev/null; then
  echo "ERROR: tag $TAG already exists" >&2
  exit 1
fi

echo "==> building $VERSION"
./scripts/build.sh "$VERSION"

echo "==> tagging $TAG"
git tag -a "$TAG" -m "agent-wrapper $VERSION"

echo "==> pushing $TAG to $REPO"
git push origin "refs/tags/$TAG"

echo "==> creating GitHub release"
gh release create "$TAG" \
  dist/agent-wrapper-*.tar.gz dist/agent-wrapper-*.zip \
  --repo "$REPO" \
  --title "agent-wrapper $VERSION" \
  --notes "Cross-platform build of agp, agusage, cld, cdx, and agent_server $VERSION.

Install or upgrade with mise:

    mise use -g github:$REPO@$VERSION"

echo "==> done: https://github.com/$REPO/releases/tag/$TAG"
