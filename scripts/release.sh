#!/usr/bin/env bash
#
# Publish a version from this machine: run every check, then push the tag
# v<version>. For a Go module the pushed tag IS the release: the module proxy
# keeps what it fetched for good, so a published version can never be changed
# or taken back, only retracted in a later one. Nothing runs on GitHub.
# Usage: scripts/release.sh <version>   e.g. scripts/release.sh 0.1.0
#
# Run it from a clean checkout of main, with CHANGELOG.md already holding the
# version's section. Nothing is published when a check fails.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
die() { echo "release: $*" >&2; exit 1; }

version="${1:-}"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || die "usage: scripts/release.sh <version>, such as 0.1.0 or 0.2.0-rc1"
tag="v$version"
# From v2 on, Go wants the major version in the module path as well.
[[ "$version" =~ ^[01]\. ]] || die "version $version needs /v${version%%.*} at the end of the module path in go.mod first."

# The checks test the working tree and the tag names a commit, so the two must
# be the same thing, and that thing must be what main holds on GitHub.
git fetch -q origin main --tags
[ -z "$(git status --porcelain)" ] || die "the tree is dirty; release from a clean checkout of main."
sha="$(git rev-parse HEAD)"
[ "$sha" = "$(git rev-parse origin/main)" ] || die "HEAD is not origin/main; check out origin/main first."
git rev-parse -q --verify "refs/tags/$tag" >/dev/null && die "$tag already exists."
grep -q "^## \[\?$version\]\?" CHANGELOG.md || die "CHANGELOG.md has no section for $version."

bash scripts/check.sh || die "a check failed; $tag was not published."

git tag -a "$tag" -m "$tag" "$sha"
git push origin "$tag"
# Asking the proxy for the version makes it fetch and keep it, and shows that
# users can get it.
GOFLAGS=-mod=mod GOPROXY=https://proxy.golang.org go list -m "github.com/withlakeview/lakeview-go-sdk@$tag" \
  || echo "release: the tag is pushed, but the module proxy did not answer; check a private repo's visibility, then retry go list."
echo "release: published $tag at ${sha:0:7}"
