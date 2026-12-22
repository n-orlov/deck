#!/bin/sh
# ci/stability-verdicts.sh <outdir> <shard-plan.json> -- add the nightly
# stability shards up into three whole-suite verdicts (R478).
#
# Each plan shard ran `ci/stability.sh 3` and left its log in
# <outdir>/stability/<shard id>/deck-stability.*/summary.log. Run n of the
# suite passed only if run n passed in EVERY shard of the plan; a shard that
# wrote no verdict for it counts as a failure and is named. The verdicts go
# to <outdir>/stability/total/summary.log, in ci/stability.sh's own form,
# where ci/summary-page.sh reads them. Always exits 0 on readable input: a
# failed shard has already made the build red.
set -eu

if [ "$#" -ne 2 ]; then
    echo "usage: ci/stability-verdicts.sh <outdir> <shard-plan.json>" >&2
    exit 2
fi
outdir=$1
ids=$(sed -n 's/^ *"id": "\([a-z]*-[0-9]*\)",*$/\1/p' "$2")
if [ -z "$ids" ]; then
    echo "ci/stability-verdicts.sh: $2 names no shards" >&2
    exit 2
fi

total="$outdir/stability/total"
mkdir -p "$total"
: > "$total/summary.log"
passed=0
for n in 1 2 3; do
    shards=0
    bad=""
    for id in $ids; do
        shards=$((shards + 1))
        verdict=$(cat "$outdir/stability/$id"/*/summary.log 2>/dev/null | grep -E "^=== RUN $n: (PASS|FAIL) " | head -n 1 || true)
        case "$verdict" in
        "=== RUN $n: PASS "*) ;;
        "=== RUN $n: FAIL "*) bad="$bad${bad:+, }$id" ;;
        *) bad="$bad${bad:+, }$id: no results" ;;
        esac
    done
    if [ -z "$bad" ]; then
        passed=$((passed + 1))
        echo "=== RUN $n: PASS ($shards shards) ===" >> "$total/summary.log"
    else
        echo "=== RUN $n: FAIL ($bad) ===" >> "$total/summary.log"
    fi
done
cat "$total/summary.log"
echo "stability: $passed/3 passed"
