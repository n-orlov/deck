#!/bin/sh
# ci/merge.sh — the controller-side merge of N shard output directories
# (task 004, R473). The parallel pipeline (R474) fans the suite out into
# shards, each of which runs ci/suite.sh with a selection (R472) and writes
# ONLY the artifacts of the passes it ran. This script takes those shard
# output directories and produces exactly the artifact set one whole-suite
# ci/suite.sh run produces today, so every downstream consumer
# (ci/quality.sh's coverage and CRAP gates, ci/summary.sh, ci/allure-report.sh,
# the badges and the release candidate) reads a whole-suite-equivalent union
# and never a single shard's partial view:
#
#   ci/merge.sh <outdir> <shard-dir>...     # one or more shard output dirs
#
#   coverage-merged.out   `go tool covdata textfmt` over EVERY shard's
#                         covdata-unit AND covdata-features dir, in one call
#                         (the tool's own per-block de-duplication, never a
#                         naive cat of legacy profiles). A shard that is not
#                         passed simply contributes nothing: its packages
#                         read 0% (or go missing) and ci/covgate fails naming
#                         them -- a dropped shard is never silently covered.
#   coverage-unit.out /   the same union restricted to each pass's covdata,
#   coverage-features.out bridged to the legacy text format, feeding the
#                         two-column coverage-summary.txt table.
#   junit-merged/         ci/junitflaky over the union of every shard's own
#                         junit-merged/junit-go.xml / junit-features.xml (the
#                         shard already folded its retries and chose its
#                         features fallback; the merge re-folds and recounts
#                         the union, which is idempotent on a folded case).
#   allure-results/       every shard's native features results copied in,
#                         plus the merged unit JUnit converted once by
#                         ci/junit2allure -group unit. A shard's OWN unit
#                         conversion is dropped first (it would duplicate the
#                         merged one); environment.properties/executor.json
#                         are written fresh for the whole build.
#   coverage-summary.txt  the package-by-package unit/features table.
#   flaky-go.txt /        the shards' flaky lists concatenated, in shard order,
#   flaky-features.txt    without loss.
#
# Like ci/suite.sh and ci/quality.sh this script scrubs every leaked DECK_*
# variable from its own environment (after capturing the handful of DECK_CI_*
# report settings it honours), so a stray selector from the caller's shell
# never reaches `go tool covdata`, ci/junitflaky or ci/junit2allure.
set -eu

# DECK_* environment entries whose names are not valid shell identifiers
# (e.g. DECK_FOO-BAR, planted through env(1) rather than a shell export)
# cannot be removed by the `unset` scrub below: the shell refuses the name.
# Drop them by re-execing this script once through `env -u`, before any
# setting is captured or any child spawned. CI_SCRUB_REEXEC is the one-shot
# loop guard, bound to this process's own PID: `exec` preserves the PID
# across the `env -u` re-exec, so the re-exec'd pass recognises its own
# marker -- but a marker INHERITED from the caller (any value, e.g. a
# leaked CI_SCRUB_REEXEC=1) can never equal this fresh process's own PID,
# so it cannot skip the drop. The inherited marker is unset
# unconditionally, before any child is spawned, so no workload child ever
# sees it. The original arguments ride along unchanged; names are read one
# per line so a name containing spaces survives intact. Identical
# mechanism to ci/suite.sh's own drop.
deck_scrub_guard=${CI_SCRUB_REEXEC:-}
unset CI_SCRUB_REEXEC
if [ "$deck_scrub_guard" != "$$" ]; then
    deck_invalid_names=$(mktemp "${TMPDIR:-/tmp}/deck-scrub.XXXXXX")
    env | sed -n 's/^\(DECK_[^=]*\)=.*/\1/p' | sort -u \
        | grep '[^A-Za-z0-9_]' > "$deck_invalid_names" || true
    if [ -s "$deck_invalid_names" ]; then
        deck_argc=$#
        while IFS= read -r deck_name; do
            set -- "$@" -u "$deck_name"
        done < "$deck_invalid_names"
        rm -f "$deck_invalid_names"
        set -- "$@" "CI_SCRUB_REEXEC=$$" sh "$0"
        while [ "$deck_argc" -gt 0 ]; do
            deck_head=$1
            shift
            set -- "$@" "$deck_head"
            deck_argc=$((deck_argc - 1))
        done
        exec env "$@"
    fi
    rm -f "$deck_invalid_names"
fi

repo_root=$(cd "$(dirname "$0")/.." && pwd)
cd "$repo_root"

# outdir is the first positional argument; every remaining argument is one
# shard output directory. At least one shard is required, and every named
# shard directory must exist -- passing a path that is not there is a
# misconfiguration, not an empty shard, and fails loudly rather than merging
# a silent subset.
outdir=${1:-}
if [ -z "$outdir" ]; then
    echo "usage: ci/merge.sh <outdir> <shard-dir>..." >&2
    exit 2
fi
shift
if [ "$#" -eq 0 ]; then
    echo "ci/merge.sh: no shard directories given (need at least one)" >&2
    exit 2
fi
for shard in "$@"; do
    if [ ! -d "$shard" ]; then
        echo "ci/merge.sh: shard directory $shard does not exist" >&2
        exit 2
    fi
done
mkdir -p "$outdir"
outdir=$(cd "$outdir" && pwd)
echo "ci/merge.sh: merging $# shard(s) into $outdir"

# Report settings, captured before the DECK_* scrub (same as ci/suite.sh).
ci_sha=${DECK_CI_SHA:-}
ci_run_url=${DECK_CI_RUN_URL:-}
ci_build_name=${DECK_CI_BUILD_NAME:-deck CI}
go_extra_flags=${DECK_CI_GO_EXTRA_FLAGS:-}

# Scrub leaked DECK_* environment (identical mechanism to ci/suite.sh): every
# DECK_CI_* setting this script reads was captured above, so any DECK_* still
# present came from the caller's shell and must not reach a child process.
# The pattern covers EVERY valid shell identifier with the DECK_ prefix --
# digit-leading suffixes and the empty suffix (DECK_) included;
# non-identifier entries were already dropped by the env -u re-exec at the
# top.
for deck_var in $(env | sed -n 's/^\(DECK_[A-Za-z0-9_]*\)=.*/\1/p' | sort -u); do
    unset "$deck_var"
done

# --- 1. coverage: the union of every shard's covdata directories ---
# Collect the per-pass covdata dirs that actually exist across the shards. A
# shard that ran only one pass contributes only that pass's dir; a pass no
# shard ran contributes none (its legacy profile is then mode-only, and the
# summary table shows "-" for it).
unit_dirs=""
features_dirs=""
all_dirs=""
for shard in "$@"; do
    if [ -d "$shard/covdata-unit" ]; then
        unit_dirs="$unit_dirs,$shard/covdata-unit"
        all_dirs="$all_dirs,$shard/covdata-unit"
    fi
    if [ -d "$shard/covdata-features" ]; then
        features_dirs="$features_dirs,$shard/covdata-features"
        all_dirs="$all_dirs,$shard/covdata-features"
    fi
done
unit_dirs=${unit_dirs#,}
features_dirs=${features_dirs#,}
all_dirs=${all_dirs#,}

# ensure_legacy_profile <path>: guarantee a "mode:" header even when textfmt
# wrote nothing (an empty input set exits 0 with a zero-byte file), so the awk
# table's FNR==1 file-boundary detection never misattributes a header.
ensure_legacy_profile() {
    if [ ! -s "$1" ]; then
        printf 'mode: set\n' > "$1"
    fi
}

# bridge <dirs-csv> <out-profile> <label>: textfmt one pass's union (or write a
# mode-only profile when no shard ran that pass).
bridge() {
    if [ -z "$1" ]; then
        printf 'mode: set\n' > "$2"
        return
    fi
    if ! go tool covdata textfmt -i="$1" -o="$2" 2>"$outdir/covdata-$3-textfmt.log"; then
        echo "ci/merge.sh: could not bridge $3 coverage ($1) into $2 (see $outdir/covdata-$3-textfmt.log)" >&2
        exit 1
    fi
    ensure_legacy_profile "$2"
}

bridge "$unit_dirs" "$outdir/coverage-unit.out" unit
bridge "$features_dirs" "$outdir/coverage-features.out" features

# The merged profile is the union of BOTH passes across EVERY shard. No
# covdata at all means nothing was measured -- fail, never pass vacuously.
merged_coverprofile="$outdir/coverage-merged.out"
if [ -z "$all_dirs" ]; then
    echo "ci/merge.sh: no shard contributed any covdata directory; nothing to merge" >&2
    exit 1
fi
if ! go tool covdata textfmt -i="$all_dirs" -o="$merged_coverprofile" 2>"$outdir/covdata-merged-textfmt.log"; then
    echo "ci/merge.sh: could not merge shard coverage into $merged_coverprofile (see $outdir/covdata-merged-textfmt.log)" >&2
    exit 1
fi
ensure_legacy_profile "$merged_coverprofile"
merged_blocks=$(($(wc -l < "$merged_coverprofile") - 1))
if [ "$merged_blocks" -le 0 ]; then
    echo "ci/merge.sh: merged coverage profile $merged_coverprofile has no blocks (every shard's covdata was empty)" >&2
    exit 1
fi

# --- 2. junit-merged/: ci/junitflaky over the union of the shards' merged JUnit ---
# Each shard's junit-merged/junit-<pass>.xml is its own folded, authoritative
# per-pass result (retries folded, features fallback already chosen). The
# merge unions them in shard order and re-folds/recounts; a pass no shard ran
# has no input and writes no merged file (a features-only build has no
# junit-go.xml, exactly as a whole features-only run would not).
merged_dir="$outdir/junit-merged"
mkdir -p "$merged_dir"
for pass in go features; do
    inputs=""
    for shard in "$@"; do
        f="$shard/junit-merged/junit-$pass.xml"
        [ -f "$f" ] && inputs="$inputs $f"
    done
    if [ -z "$inputs" ]; then
        continue
    fi
    # shellcheck disable=SC2086 # one word per shard path
    if ! go run ./ci/junitflaky -o "$merged_dir/junit-$pass.xml" $inputs; then
        echo "ci/merge.sh: could not merge junit-$pass.xml from$inputs" >&2
        exit 1
    fi
done

# --- 3. allure-results/: features native copied, unit converted once ---
allure_dir="$outdir/allure-results"
mkdir -p "$allure_dir"
# Copy every shard's Allure files EXCEPT (a) the run-level environment/executor
# (rewritten fresh below) and (b) the shard's own unit-converted results, which
# the merged unit conversion below replaces. ci/junit2allure writes each result
# as compact JSON whose first label is {"name":"parentSuite","value":"unit"};
# that exact marker identifies a unit conversion (native features results and
# the features fallback carry parentSuite "features" instead).
unit_marker='"name":"parentSuite","value":"unit"'
for shard in "$@"; do
    [ -d "$shard/allure-results" ] || continue
    for f in "$shard/allure-results"/*; do
        [ -f "$f" ] || continue
        base=$(basename "$f")
        case "$base" in
            environment.properties|executor.json) continue ;;
        esac
        case "$base" in
            *-result.json)
                if grep -Fq "$unit_marker" "$f"; then
                    continue
                fi
                ;;
        esac
        cp "$f" "$allure_dir/$base"
    done
done
# Convert the merged unit JUnit once into the same directory (parentSuite
# "unit"), keeping the historyId Allure's trend already carries.
if [ -s "$merged_dir/junit-go.xml" ]; then
    go run ./ci/junit2allure -group unit -o "$allure_dir" "$merged_dir/junit-go.xml" || {
        echo "ci/merge.sh: could not convert $merged_dir/junit-go.xml to Allure results" >&2
        exit 1
    }
fi

# environment.properties / executor.json: the whole build's, same shape as
# ci/suite.sh writes for a single run.
case " $go_extra_flags " in
    *' -race '*) race_mode=yes ;;
    *) race_mode=no ;;
esac
{
    printf 'go.version=%s\n' "$(go env GOVERSION 2>/dev/null || echo unknown)"
    printf 'tmux.version=%s\n' "$(tmux -V 2>/dev/null || echo unknown)"
    printf 'git.sha=%s\n' "${ci_sha:-$(git rev-parse HEAD 2>/dev/null || echo unknown)}"
    printf 'race=%s\n' "$race_mode"
} > "$allure_dir/environment.properties"
if [ -n "$ci_run_url" ]; then
    printf '{"name":"Jenkins","type":"jenkins","buildName":"%s","buildUrl":"%s","reportName":"deck CI"}\n' "$ci_build_name" "$ci_run_url" > "$allure_dir/executor.json"
else
    printf '{"name":"local run","type":"local","buildName":"local suite run","reportName":"deck CI"}\n' > "$allure_dir/executor.json"
fi

# --- 4. flaky lists: concatenated in shard order, without loss ---
: > "$outdir/flaky-go.txt"
: > "$outdir/flaky-features.txt"
for shard in "$@"; do
    [ -f "$shard/flaky-go.txt" ] && cat "$shard/flaky-go.txt" >> "$outdir/flaky-go.txt"
    [ -f "$shard/flaky-features.txt" ] && cat "$shard/flaky-features.txt" >> "$outdir/flaky-features.txt"
done

# --- 5. coverage-summary.txt: the two-column table (mirrors ci/suite.sh) ---
# coverage_table <unit-profile> <features-profile>: one package-by-package
# table (plus a TOTAL row) with a column per pass. A package present in only
# one profile prints "-" in the other column, so "not exercised by this pass"
# stays distinct from "exercised, zero coverage".
coverage_table() {
    awk '
    function pkgof(f) {
        sub(/:.*/, "", f)
        n = split(f, parts, "/")
        pkg = parts[1]
        for (i = 2; i < n; i++) pkg = pkg "/" parts[i]
        return pkg
    }
    FNR == 1 { section++; next }
    {
        pkg = pkgof($1)
        numstmt = $2 + 0
        count = $3 + 0
        seen[pkg] = 1
        if (section == 1) {
            u_total[pkg] += numstmt
            if (count > 0) u_cov[pkg] += numstmt
            gu_total += numstmt
            if (count > 0) gu_cov += numstmt
        } else {
            f_total[pkg] += numstmt
            if (count > 0) f_cov[pkg] += numstmt
            gf_total += numstmt
            if (count > 0) gf_cov += numstmt
        }
    }
    END {
        printf "%-55s %10s %18s\n", "package", "unit", "features/ (black-box)"
        for (p in seen) {
            ustr = (p in u_total) ? sprintf("%.1f%%", (u_total[p] > 0 ? u_cov[p] * 100.0 / u_total[p] : 0)) : "-"
            fstr = (p in f_total) ? sprintf("%.1f%%", (f_total[p] > 0 ? f_cov[p] * 100.0 / f_total[p] : 0)) : "-"
            printf "%-55s %10s %18s\n", p, ustr, fstr
        }
        ut = (gu_total > 0) ? sprintf("%.1f%%", gu_cov * 100.0 / gu_total) : "0.0%"
        ft = (gf_total > 0) ? sprintf("%.1f%%", gf_cov * 100.0 / gf_total) : "0.0%"
        printf "%-55s %10s %18s\n", "TOTAL", ut, ft
    }' "$1" "$2"
}
coverage_table "$outdir/coverage-unit.out" "$outdir/coverage-features.out" | tee "$outdir/coverage-summary.txt"

echo "ci/merge.sh: done (coverage_merged=$merged_coverprofile, junit_merged=$merged_dir, allure=$allure_dir, flaky_go=$outdir/flaky-go.txt, flaky_features=$outdir/flaky-features.txt)"
exit 0
