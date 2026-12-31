#!/usr/bin/env bash
#
# Fail when a file this repo copies from the SDK hub (lakeview-sdks) differs
# from the hub's main branch on GitHub. The files are the ones the hub's
# scripts/shared.sh lists, and conformance/. The pre-push gate runs this.
#
# The hub is the one place these files change, and its sync.sh copies them
# into every SDK. The tests here read the committed copies, so they cannot see
# a copy fall behind. GitHub's checks cannot read the private hub, so this runs
# on a push.
#
# It compares the commit being pushed (HEAD) with the hub's origin/main, which
# it fetches first. What the hub checkout has checked out, and whether it is up
# to date, does not matter. When the fetch fails it says so and fails.
#
# The hub is the `lakeview-sdks` checkout beside this repo's main checkout
# (found through the shared git dir, so it works from any worktree), or
# LAKEVIEW_SDKS_DIR. Without one the check is skipped with a note: a
# contributor who has only this repo can still push.
#
# Copied from the hub by its sync.sh. Change it there, never in an SDK repo.
set -euo pipefail

root="$(git rev-parse --show-toplevel)"
main_checkout="$(dirname "$(git rev-parse --path-format=absolute --git-common-dir)")"
hub="${LAKEVIEW_SDKS_DIR:-$(dirname "$main_checkout")/lakeview-sdks}"
# A git hook exports GIT_DIR for this repo, which would make the commands for
# the hub read this repo instead.
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_COMMON_DIR

if ! git -C "$hub" rev-parse --git-dir >/dev/null 2>&1; then
  echo "check-hub: SKIPPED, no hub checkout at $hub. The files copied from the hub were not compared with it."
  exit 0
fi

git -C "$hub" fetch -q origin main 2>/dev/null || {
  echo "check-hub: could not fetch the hub's main from GitHub into $hub, so nothing was compared; check the network and the git login, then push again." >&2
  exit 1
}

# The list of shared files as the hub's main has it, not as the checkout has it.
files=()
# It only sets variables.
eval "$(git -C "$hub" show origin/main:scripts/shared.sh)"
[ "${#files[@]}" -gt 0 ] || { echo "check-hub: the hub's main lists no shared files in scripts/shared.sh" >&2; exit 1; }

# Equal ids, equal contents. A path missing on either side gives no id.
blob_id() { git -C "$1" rev-parse -q --verify "$2:$3" 2>/dev/null || echo "none"; }
behind=()
for path in "${files[@]}" conformance; do
  [ "$(blob_id "$hub" origin/main "$path")" = "$(blob_id "$root" HEAD "$path")" ] || behind+=("$path")
done

if [ "${#behind[@]}" -gt 0 ]; then
  echo "check-hub: this commit's ${behind[*]} differ from the hub's main. Update the hub checkout (git -C $hub switch main && git -C $hub pull), run $hub/sync.sh $root, commit the copy, and fix what fails." >&2
  exit 1
fi
echo "check-hub: in step with the hub's main ($(git -C "$hub" rev-parse --short origin/main))"
