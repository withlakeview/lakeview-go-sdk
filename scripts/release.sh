#!/usr/bin/env bash
#
# Publish a version from this machine: run every check, then push the tag
# v<version>. For a Go module the pushed tag IS the release: the module proxy
# keeps what it fetched for good, so a published version can never be changed
# or taken back, only retracted in a later one. Nothing runs on GitHub.
#
# Usage: scripts/release.sh [-n] <version>   e.g. scripts/release.sh -n 0.1.0
#   -n  dry run: make every check a release makes, then stop. Nothing is
#       tagged or pushed. Run it first.
#
# Run it from a clean checkout of main, with CHANGELOG.md holding the
# version's section under its release date, and Version in client.go set to
# the version. Nothing is published when a check fails.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
die() { echo "release: $*" >&2; exit 1; }
usage="usage: scripts/release.sh [-n] <version>, such as 0.1.0 or 0.2.0-rc1"

dry_run=false
if [ "${1:-}" = "-n" ]; then
  dry_run=true
  shift
fi
[ "$#" -eq 1 ] || die "$usage"
version="$1"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || die "$usage"
tag="v$version"
# From v2 on, Go wants the major version in the module path as well.
[[ "$version" =~ ^[01]\. ]] || die "version $version needs /v${version%%.*} at the end of the module path in go.mod first."

# The checks test the working tree and the tag names a commit, so the two must
# be the same thing, and that thing must be what main holds on GitHub.
git fetch -q origin main --tags
[ -z "$(git status --porcelain)" ] || die "the tree is dirty; release from a clean checkout of main."
sha="$(git rev-parse HEAD)"
[ "$sha" = "$(git rev-parse origin/main)" ] || die "HEAD is not origin/main; check out origin/main first."
if git rev-parse -q --verify "refs/tags/$tag" >/dev/null; then
  die "$tag already exists."
fi
# The tag carries the changelog as it is, for good, so the entry must be
# finished: an "unreleased" in place of the date would be published too.
grep -qE "^## \[${version//./\\.}\] - [0-9]{4}-[0-9]{2}-[0-9]{2}$" CHANGELOG.md \
  || die "CHANGELOG.md needs the heading '## [$version] - YYYY-MM-DD', with the day of the release."
# The version the SDK names in its User-Agent must be the one being published.
grep -qxF "const Version = \"$version\"" client.go \
  || die "Version in client.go is not \"$version\"; set it, commit and push first."

bash scripts/check.sh || die "a check failed; $tag was not published."

if [ "$dry_run" = true ]; then
  echo "release: dry run passed. $tag would be published at ${sha:0:7}; nothing was tagged or pushed."
  exit 0
fi

git tag -a "$tag" -m "$tag" "$sha"
# A tag left behind by a refused push would stop the next run at "already exists".
if ! git push origin "$tag"; then
  git tag -d "$tag" >/dev/null
  die "the push of $tag failed, so the local tag was removed and nothing was published. Fix what stopped the push, then run this again."
fi
# Asking the proxy for the version makes it fetch and keep it, and shows that
# users can get it.
GOFLAGS=-mod=mod GOPROXY=https://proxy.golang.org go list -m "github.com/withlakeview/lakeview-go-sdk@$tag" \
  || echo "release: the tag is pushed, but the module proxy did not answer; check a private repo's visibility, then retry go list."
echo "release: published $tag at ${sha:0:7}"
