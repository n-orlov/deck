#!/bin/sh
# ci/retried-refresh.sh — refresh the published CI summary's "Retried stages"
# section from the FINAL retried-stages record (R475). The Jenkinsfile's last
# node block ('retry record', post { cleanup }, after Telegram) runs this once
# every other node block of the build -- including the post nodes and itself
# -- has finished, so the record is complete: the reports node's summary was
# written before the later post nodes ran and cannot carry their recoveries.
# The section between <h2>Retried stages</h2> and <h2>Quality gates</h2> is
# replaced with ci/retried-stages.sh's rendering of the final record; every
# other part of the summary is left byte-for-byte as the reports node built
# it. A summary with no section marker (a report run that died mid-page) gets
# the section appended, so the record is never silently dropped.
#
#   ci/retried-refresh.sh <ci-summary dir> <retried-stages.txt>
#
# A missing index.html (the reports node never produced a summary) is left
# missing: there is nothing to refresh, and the record itself is still
# archived by the caller.
set -eu
dir=${1:?"usage: ci/retried-refresh.sh <ci-summary dir> <retried-stages.txt>"}
record=${2:?"usage: ci/retried-refresh.sh <ci-summary dir> <retried-stages.txt>"}
here=$(cd "$(dirname "$0")" && pwd)

index="$dir/index.html"
[ -f "$index" ] || exit 0

section="$dir/.retried-section"
sh "$here/retried-stages.sh" "$record" > "$section"
awk -v sf="$section" '
    function emit(   line) {
        while ((getline line < sf) > 0) print line
        close(sf)
        done = 1
    }
    /<h2>Retried stages<\/h2>/ { emit(); skip = 1; next }
    /<h2>Quality gates<\/h2>/ { skip = 0 }
    !skip {
        if (!done && $0 ~ /<\/body>/) emit()
        print
    }
    END { if (!done) emit() }
' "$index" > "$index.new"
mv "$index.new" "$index"
rm -f "$section"
