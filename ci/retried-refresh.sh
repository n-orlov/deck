#!/bin/sh
# ci/retried-refresh.sh — refresh the published CI summary's "Retried stages"
# section from the FINAL retried-stages record (R475). The Jenkinsfile's last
# node blocks ('retry record' then 'summary publish', post { cleanup }, after
# Telegram) run this once every other node block of the build -- including
# the post nodes and themselves -- has finished, so the record is complete:
# the reports node's summary was written before the later post nodes ran and
# cannot carry their recoveries. The section between <h2>Retried stages</h2>
# and <h2>Quality gates</h2> (or </body> when that marker is absent) is
# replaced with ci/retried-stages.sh's rendering of the final record; every
# other part of the summary is left byte-for-byte as the reports node built
# it. A summary with no section marker (a report run that died mid-page) gets
# the section appended, so the record is never silently dropped.
#
#   ci/retried-refresh.sh <ci-summary dir> <retried-stages.txt>
#
# A missing index.html (the reports node failed on both tries before it
# produced a summary) is CREATED when the record is nonempty: a minimal page
# carrying the final retry record, so the build's recoveries are still
# published even though the reports never ran to completion. An empty record
# with no summary stays a no-op: there is no recovery to publish and nothing
# to refresh.
set -eu
dir=${1:?"usage: ci/retried-refresh.sh <ci-summary dir> <retried-stages.txt>"}
record=${2:?"usage: ci/retried-refresh.sh <ci-summary dir> <retried-stages.txt>"}
here=$(cd "$(dirname "$0")" && pwd)

index="$dir/index.html"
if [ ! -f "$index" ]; then
    [ -s "$record" ] || exit 0
    mkdir -p "$dir"
    {
        echo '<!doctype html><html><head><meta charset="utf-8"><title>CI summary</title></head><body>'
        echo '<h1>CI summary</h1>'
        echo '<p>The reports node produced no summary (it failed on both tries); this page carries the final retry record.</p>'
        sh "$here/retried-stages.sh" "$record"
        echo '</body></html>'
    } > "$index"
    exit 0
fi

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
    /<\/body>/ { skip = 0 }
    !skip {
        if (!done && $0 ~ /<\/body>/) emit()
        print
    }
    END { if (!done) emit() }
' "$index" > "$index.new"
mv "$index.new" "$index"
rm -f "$section"