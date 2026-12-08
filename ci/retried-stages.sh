#!/bin/sh
# ci/retried-stages.sh — the CI summary's "Retried stages" section (R475),
# rendered from the retried-stages record (tab-separated stage, failed node,
# passed node, first error lines the Jenkinsfile's retriedStagesText writes).
# One renderer, two callers: ci/jenkins-report.sh embeds it in the summary it
# builds, and ci/retried-refresh.sh splices it into the already-published
# summary when the build's LAST node blocks ('retry record' then 'summary
# publish', post cleanup, after Telegram) publish the complete record --
# every recovery of the build, including the post nodes' own, is known by
# then.
#
#   ci/retried-stages.sh <retried-stages.txt>
#
# A missing or empty record renders the "(none)" section: every stage passed
# on its first try.
set -eu
record=${1:?"usage: ci/retried-stages.sh <retried-stages.txt>"}

html_escape() {
    sed -e 's/&/\&amp;/g' -e 's/</\&lt;/g' -e 's/>/\&gt;/g'
}

echo '<h2>Retried stages</h2>'
if [ -s "$record" ]; then
    echo '<p>These stages passed only on their second try, on a different phone (R475); the build stays green.</p>'
    echo '<table><thead><tr><th>stage</th><th>failed on</th><th>passed on</th><th>first error</th></tr></thead><tbody>'
    tab=$(printf '\t')
    while IFS="$tab" read -r stage failed passed firsterr; do
        [ -n "$stage" ] || continue
        printf '<tr><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>\n' \
            "$(printf '%s' "$stage" | html_escape)" \
            "$(printf '%s' "$failed" | html_escape)" \
            "$(printf '%s' "$passed" | html_escape)" \
            "$(printf '%s' "$firsterr" | html_escape)"
    done < "$record"
    echo '</tbody></table>'
else
    echo '<p class="muted">(none: every stage passed on its first try)</p>'
fi
