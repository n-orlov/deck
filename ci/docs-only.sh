#!/bin/sh
# ci/docs-only.sh -- decides whether this checkout changes nothing but plain
# documents since a commit the whole suite already passed on.
#
#   ci/docs-only.sh <file holding the last fully tested commit>
#
# Exit 0: HEAD descends from that commit and every file changed between them is
# on the closed list below, so the heavy stages would test the same code again.
# Any other exit: run everything. Whatever cannot be compared (no file, a
# malformed sha, an unknown commit, rewritten history) is never docs-only.
#
# The closed list is prds/**/*.md. Nothing under docs/ is on it: tests read
# docs/ci.md and docs/spikes/captures/**. Add a path only after checking that
# no test, gate or build step reads it (ci/repocheck pins the list).
set -eu

file=${1:?"usage: ci/docs-only.sh <file holding the last fully tested commit>"}

full() {
    echo "docs-only: no ($1); running everything"
    exit 1
}

[ -f "$file" ] || full "no tested commit from the previous build"
base=$(cat "$file")
case $base in
*[!0-9a-f]* | "") full "the previous build's tested commit is not a sha" ;;
esac
[ "${#base}" -eq 40 ] || full "the previous build's tested commit is not a full sha"
git merge-base --is-ancestor "$base" HEAD 2>/dev/null ||
    full "$base is not an ancestor of this commit"
if git diff --quiet "$base" HEAD --; then
    full "nothing changed since $base"
fi
# The exclusion is by path, so a file moved into prds/ still counts through
# the path it left.
git diff --quiet "$base" HEAD -- . ':(exclude,top,glob)prds/**/*.md' ||
    full "files outside prds/**/*.md changed since $base"
echo "docs-only: yes, only prds/**/*.md changed since $base"
