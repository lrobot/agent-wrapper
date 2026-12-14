#!/usr/bin/env bash
# Publish the cross-platform binaries as a GitHub release, which is what makes
# `mise use -g github:lrobot/cld` work on Linux, macOS and Windows.
#
# Usage: ./scripts/release.sh <version>   # e.g. 0.1.0 -> tag v0.1.0
set -euo pipefail

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."

VERSION="${1:?usage: release.sh <version> (e.g. 0.1.0)}"
TAG="v$VERSION"
REPO="${CLD_REPO:-lrobot/cld}"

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
git tag -a "$TAG" -m "cld $VERSION"

echo "==> pushing $TAG to $REPO"
git push origin "refs/tags/$TAG"

echo "==> creating GitHub release"
gh release create "$TAG" \
  dist/agp-* dist/agusage-* dist/cld-* dist/cdx-* \
  --repo "$REPO" \
  --title "agent-wrapper $VERSION" \
  --notes "Cross-platform build of agp, agusage, cld, and cdx $VERSION.

Install or upgrade with mise:

    mise use -g github:$REPO@$VERSION"

echo "==> done: https://github.com/$REPO/releases/tag/$TAG"
