# CI: how it works, and what a maintainer needs to touch

deck's CI is the [`Jenkinsfile`](../Jenkinsfile), run by the multibranch job
`deck/ci` on the operator's homelab Jenkins
(`https://jenkins.wisent-owl.ts.net/`, tailnet only); releases are
[`Jenkinsfile.release`](../Jenkinsfile.release), the job `deck/release`. It replaced GitHub Actions in October 2026: there are no workflows, no
GitHub Pages site. For the design and
rationale read GH #35 (CI/CD); for the acceptance criteria,
`prds/phase4d-backlog-sweep-and-ci.md`'s "Tier 3 -- CI" section (written for
the Actions version; the rules carried over, the mechanics did not). This page
never cites a commit sha or a build's pass/fail counts -- look at the Jenkins
build itself.

## The jobs

Both live in the Jenkins folder `deck/`:

- **`deck/ci`**: multibranch, GitHub branch source `n-orlov/deck`, credential
  `github-n-orlov` (a GitHub token kept in OpenBao, read by Jenkins at use
  time). A push reaches Jenkins through a GitHub webhook and builds that
  branch at once; an hourly branch scan catches anything a missed webhook
  dropped. Tags are not built, and there are no pull requests to build, the
  project takes none: **pull-request discovery on `deck/ci` must stay off**.
  A build of a pull request would run its `Jenkinsfile` with the agent's
  Docker access and the `github-n-orlov` credential, so only trusted branches
  of this repository may be built.
- **`deck/release`**: a parameterized pipeline job running
  `Jenkinsfile.release` from `main`, started by hand. See "Release" below.
- **Agent:** `deck/ci` runs on label `pmos && docker`, the arm64 postmarketOS
  phones that admit `deck/` jobs (eleven at the time of writing, two executors each on all but one,
  shared with other projects' jobs); `deck/release` stays on `linux && amd64 && docker`.
  Either way the agent user can run Docker. That makes the agent
  root-equivalent on its host, which is fine only because every job on it is
  trusted code.
- Every build starts from a clean checkout (`git clean -ffdx`); builds of one
  branch never overlap (`disableConcurrentBuilds`).

## Stages

The pipeline is `agent none`: three top-level stages, then the reports in
`post`. No stage relies on another stage's node or workspace.

| stage | what it does |
|---|---|
| Prepare | One `pmos && docker` phone (through `twoTries`, below): `checkout scm`, `git clean -ffdxq`, then runs `ci/jenkins-image.sh` FIRST (`docker build -t deck-ci:local -f ci/Dockerfile ci`, then makes sure the Go cache volume `deck-go-cache-jenkins` belongs to the agent's uid; the image owns `/go-cache` as 1000:1000, the volume is chowned once) -- the plan reader below runs through `ci/run.sh`, which exits 1 without the image, so a fresh agent must build it before anything else. Then reads `ci/shard-plan.json` through `ci/run.sh go run ./ci/shardplan -print ci/shard-plan.json` (one TSV line per shard: id, kind, comma-separated members -- the CI image carries no JSON parser), validates `ONLY_STAGES` (below) and makes the nightly/`EXTENDED` decision. A Prepare that fails before the plan read still leaves Gate every shard name: Gate falls back to the checked-in plan on the controller (`trustedPlanIds`, no node needed). 30 minutes. |
| Gate | ONE `parallel` map with a **fixed stage view**: every stage any build can run is declared in one order on every build -- the plan's `unit-NN` and `features-NN` shards in plan order, then `Lint`, `Allure smoke`, then one `Stability <shard id>` per shard -- whether or not this build runs it. A stage outside this build's scope (Prepare failed, the extended lane off, `ONLY_STAGES`) still appears, its body echoing why it was skipped (`skipped: not in this build's scope (<reason>)`). `stage()` is every branch's first step, before it asks for a node, so the view never reorders with agent availability. Each running shard branch is self-contained: its own `pmos && docker` node (through `twoTries`, below), `checkout scm`, `git clean -ffdxq`, `ci/jenkins-image.sh`, its `ci/run.sh ci/suite.sh` selection (below) and a `stash` of `ci-results/**` in `finally`, passed or failed. The suite fans out, so the build finishes near its slowest shard plus a short merge instead of the summed sequential runtime. 30 minutes per shard and per lane. |
| Merge + Quality | Its own phone (through `twoTries`, below): unstashes every shard's stash into `shards/<id>/`, unions them with `ci/run.sh ci/merge.sh ci-results <shard dirs...>` (R473), prints `N/M shards passed`, and runs `ci/run.sh ci/quality.sh ci-results` on the merged union (R187; every gate in `ci/quality.json` is on). A shard that never stashed contributes nothing and its packages fail the coverage gate. Both scripts' exits are captured without setting a build result (`sh` `returnStatus`): the attempt's available diagnostics are stashed under `merged` and any nonzero exit is then raised to `twoTries`, so a transient script failure retries on another phone (below) and a failure that persists leaves the build red with the final attempt's diagnostics; aborts and timeouts keep their cause classification. Extended only: unstashes the three stability logs and prints `stability: N/3 passed` (the CI summary lists the three verdicts and the same one N/3 line from those logs), and drops the cached trivy and govulncheck databases before the gates (R190). Skipped with a reason, before asking for a node, when Prepare failed or `ONLY_STAGES` selects a partial build -- the gates read the union of every shard, so a partial build never merges or gates. 30 minutes. |

The lanes inside the map:

- **Lint** -- `ci/run.sh ci/lint.sh`: `gofmt -l`, `go vet ./...`, `go mod tidy`
  drift, then golangci-lint (R188), on its own node like every branch, in
  parallel with the suite shards -- no ordering dependency between them. A
  red lint fails the build; separately, the `golangci` gate in Merge +
  Quality re-runs the same golangci invocation on the merged union. The
  lane runs no `ci/suite.sh` selection and stashes no results -- those
  belong to the suite shards.
- **Allure smoke** -- runs the Godog Allure formatter fixture in the CI image
  and `ci/allure-smoke.sh` over it (R196): the pinned Allure CLI must still
  render its steps and `@gh-61` link. Like Lint, it runs no `ci/suite.sh`
  and stashes no results. 15 minutes.
- **Stability `<shard id>`** (extended only, R145, R478) -- three clean-state
  runs of that one shard: `ci/stability.sh 3` with the shard's selection
  (below), `-p=1` and no rerun of a failed test, so a flaky one shows. It
  takes whichever phone is free, with its own checkout, clean and CI image,
  and stashes `ci-results/stability/` back in `finally`; a failure reruns
  this shard alone. It runs on the agent itself because the
  script starts its own `ci/run.sh` siblings. 60 minutes. Merge + Quality
  unstashes every shard's logs and `ci/stability-verdicts.sh` adds them up
  into three whole-suite verdicts: run N passes only when every shard of the
  plan passed its run N, and a FAIL names the shards that failed or left no
  log. The CI summary shows the three verdicts and `stability: N/3 passed`; a
  failed run makes the build red.

Stage bounds are infrastructure: they cap the harness, never a test's
assertion -- at most 30 minutes per gate shard/lane and on Prepare and
Merge + Quality, 60 on a Stability branch, and a 200-minute ceiling on the whole
build. Each block's bound lives inside `twoTries`' node block: it counts from
the moment a try has a phone, so a wait for a busy fleet makes a build slower,
never red. It applies to each try separately; no stage timeout encloses the helper, so an outer bound can
never cut the retry's own queue window and execution bound short.

**One retry on another phone (R475):** every node block of the build --
Prepare, each shard and lane, each Stability branch, Merge + Quality and the
four `post` nodes -- runs through the one `twoTries` helper: at most two
tries, and a try that acquired a node and failed runs the block once more on
a DIFFERENT phone (the second try's label is `(pmos && docker) && !"<first
try's node>"`, built by `nodeLabel`), so one phone with a broken network or a lost agent cannot
fail the same block twice. A user abort is never retried, and a first try
that never acquired a node fails without a second try. Jenkins raises
`FlowInterruptedException` for a user abort, a step timeout and a lost agent
alike, so the helper tells them apart by the interruption's cause: a timeout
(`TimeoutStepExecution.ExceededTimeout`) and a lost agent
(`ExecutorStepExecution.RemovedNodeCause`) are retried, a user abort passes
through unretried. `getCauses()` is not whitelisted in the default Groovy
sandbox, so the cause is read through `getMessage()` -- which
`FlowInterruptedException` overrides to join its causes' short descriptions
-- matching the retryable causes' fixed descriptions ("Timeout has been
exceeded", "Agent was removed", "Timeout waiting for agent to come back").
The first error line is recorded before the abort decision, so a lost-agent
retry still carries it into the record.

The second try's wait for a node has its own deadline: `RETRY_AGENT_MINUTES`
= 20 of queue wait, independent of the block's execution bound. A
queue-deadline branch races the node ask (`parallel`, `failFast`): its
timeout wraps only the wait for the node, never the body, so an
unschedulable label falls back after exactly the queue window -- never
queue-plus-execution. The exclusion label is tried first; if it cannot be
scheduled in that window the helper falls back once to the plain
`pmos && docker` label, and if that cannot be scheduled either it fails
naming the stage and both labels -- no second-try node wait is unbounded.
Once a node is acquired the body runs under the block's own bound
(`blockBoundMinutes`), on top of the queue window. An `acquired` flag tells
a schedule timeout (the try never got a node) from a body that ran past the
bound, so only the former falls back. An interruption whose tries are spent
(the second try's body running past its bound, or a lost agent) becomes a
normal block failure like the first try's conversion: it fails that block,
never aborts the build; only a user abort passes through as an interruption.

The second try's stash replaces the first's under the same name, so Merge +
Quality reads the last try's results. Merge + Quality's own scripts
(`ci/merge.sh`, `ci/quality.sh`) are retryable the same way: their exits are
captured with `sh` `returnStatus` -- no inner `catchError` swallows a failure
or sets a build result on the first attempt -- the attempt's diagnostics are
stashed, and a nonzero exit is raised to the helper as a normal failure.
The reports node's `ci/jenkins-report.sh` is retryable the same way: its exit
is captured with `sh` `returnStatus` -- no inner `catchError` sets a build
result on the first attempt -- the attempt's HTML reports, badges and
archives are produced before a nonzero exit is raised to the helper, so a
transient report failure retries on another phone and an otherwise-green
build stays successful, while a persistent one is exposed only after the
retry with the final attempt's diagnostics archived.
A stage that passes only on its second
try is recorded once, when that try succeeds (stage, failed node, passed
node, first error line), echoed to the console (`deck retry: <name> passed
on its second try on <node> after failing on <node>`) and added to the build
page. The CI summary's "Retried stages" section has one renderer,
`ci/retried-stages.sh` (it reads `ci-results/retried-stages.txt`), embedded
by `ci/summary-page.sh`. The reports node (`post { always }`) builds the
Allure report, the summary inputs (`ci-summary/summary.md`,
`ci-summary/counts.txt`) and the badges, writes and archives the retry record
as it stands at reports time, and stashes `ci-summary`. The build's LAST node
block -- `twoTries('CI summary')` in `post { cleanup }`, after Telegram --
renders the CI summary page once from the settled record (every other node
block, including the post nodes, has finished by then), archives the settled
record and publishes the page with `publishHTML`. The published CI summary
carries every recovery of the build, including the publishing block's own:
`twoTries` hands the second try's body that recovery as its argument, and the
CI summary node writes it into the record it renders and archives
(`retriedStagesText(ownRetry)`); the record list itself is appended once, when
the try succeeds. When the publishing machinery fails on both tries, the build
page and the reports node's archived record still carry the recoveries; the
CI summary may lack them. A recovery itself never reds the build.

**Final result, notification and release candidate agree (R479).** The Telegram
message and the CI summary are the build's final reporting nodes, in
`post { cleanup }` after the release candidate's `post { success }`. A failure
of either -- a script failure, or an execution timeout or lost agent on a
spent try, which `twoTries` raises as a normal block failure, never an
interruption -- is reported on the console only (the `catchError` message) and
never changes the build result (`catchError` with `buildResult: 'SUCCESS'`; a
user abort still passes through). The build page carries a successful retry's
recovery (stage, failed node, passed node, first error line), never a failure
of these two nodes. Nothing after `post { success }` can worsen the result, so the
result is final before the candidate's eligibility is decided and before the
Telegram message is sent: the one notification always carries the final result,
and a release candidate is archived only for a build whose final result is fully
green -- even when the summary work cannot run or complete. The reports node
(`post { always }`) and the release-candidate node still red the build on a
persistent failure, but both run before that final result is fixed.

**Test files in memory (R476):** `ci/run.sh` mounts a tmpfs on the
container's `/tmp` (3 GB by default, `DECK_CI_TMPFS_SIZE`), where every test
keeps its databases, sockets and built binaries. On a phone's flash one
`fsync` can take several seconds while another container writes, and deck
commits to SQLite before its first frame, so a neighbour's image build used to
fail tests that wait 500 ms to 5 s. With the files in memory, shards share a
phone with each other and with other projects' jobs, and no stage locks one.

**Per-node workspace cleanup (R477, deck-37):** every node block leaves no
workspace behind, and never touches another block's. Both `twoTries` node
bodies wrap the stage body in `try`/`finally`, and the `finally` calls
`cleanWorkspace`, which deletes only this block's own allocation:
`$WORKSPACE` is exactly the workspace Jenkins leased to it (the base name,
or `@2`/`@3` when a concurrent block on the same agent holds the base), so a
block whose own lease is `@2` already has it in `$WORKSPACE`. One `sh` step
removes the `$WORKSPACE@libs` sibling, then `deleteDir()` removes the
workspace itself and `dir(env.WORKSPACE + '@tmp') { deleteDir() }` the `@tmp`
sibling -- file operations, after the shell step has completed, because the
durable-task controller fails any running `sh` step whose workspace directory
disappears mid-step. It never deletes `$WORKSPACE@2` or `$WORKSPACE@2@tmp`:
on a shared agent that sibling is another concurrent node block's live
workspace. This runs on pass, failure and abort alike, after the body's own
`finally` has stashed or archived everything the merge and the reports read.
That covers every node the build allocates: Prepare, each shard and lane,
each Stability branch, Merge + Quality, and the four `post` nodes (reports,
release candidate, Telegram, CI summary) -- the controller nodes of the build, cleaned
the same way through the same helper. The per-agent caches are never
removed: the `deck-go-cache-jenkins` Docker volume and `~/.cache/deck-allure`
live outside the workspace and survive. A cleanup that cannot finish (an
abort interrupts even the cleanup step) echoes `deck cleanup: <name> could
not clean its workspace (...)` and never fails the build; a successful one
echoes `deck cleanup: removed <workspace> and its @tmp/@libs siblings`.

**Extended lane (nightly):** `main` is built every day at 03:17 (`cron`, on
`main` only) in the extended lane, and any build started with the `EXTENDED`
parameter (off by default) -- or an `ONLY_STAGES` naming `extended` or a
stability lane -- is too: Prepare sets `DECK_CI_GO_EXTRA_FLAGS=-race`
pipeline-globally, so every shard's suite run inherits it; Merge + Quality
drops the vulnerability databases and the Stability branches run.
Its build description says "extended".

**`ONLY_STAGES` (run chosen stages alone):** a string parameter, empty by
default, comma or space separated. Each name selects the stages that answer
to it:

- a shard id (`unit-02`, `features-01`) -- that one shard;
- a selection, `unit` or `features` -- every shard of that kind;
- a lane id: `lint`, `allure-smoke`, `stability-<shard id>`
  (`stability-unit-02`), or `stability` (all of those);
- a group: `gate` (every plan shard plus Lint and Allure smoke) or
  `extended` (every Stability branch; naming it turns the extended lane
  on, as `EXTENDED` does).

Prepare always runs. A name no stage answers to fails the build in Prepare,
naming it and the known names. Every unselected stage still appears in the
fixed view with its skip reason. A partial build never merges or gates (the
gates read the union of every shard) and never writes
`ci-results/release-candidate.json`, however green it ends; its reports show
"not run" where no merged results exist. Example:
`ONLY_STAGES=lint` runs Lint alone.

**Docs-only push:** a push to `main` whose every changed file is on a closed
list skips the Gate map and Merge + Quality; Prepare, the reports and the
notification still run, and the build description says "docs only". The list is
`prds/**/*.md` and lives in `ci/docs-only.sh`. Nothing under `docs/` is on it,
because tests read `docs/ci.md` and `docs/spikes/captures/**`.

- The comparison is with the last commit that passed every stage, not with the
  previous commit: a green `main` build archives it as
  `ci-results/tested-commit.txt`, and a docs-only build passes it on.
- The build before must be `SUCCESS`. After a red or aborted one, or when the
  commits cannot be compared, everything runs.
- A build started by hand, by the timer or by a replay, an `EXTENDED` or
  `ONLY_STAGES` build and every other branch never skip this way.
- A docs-only build is not a release candidate. To release when the tip of
  `main` is one, start `deck/ci` `main` by hand first.

**Release candidate:** a `main` build that ends `SUCCESS` (not unstable, not
failed), with `ONLY_STAGES` empty and not docs-only, writes and archives
`ci-results/release-candidate.json` --
`{"commit": …, "build_url": …, "build_number": …}` -- in `post { success }`,
which runs after the reports; the final reporting nodes (Telegram, CI summary)
never change the build result, so nothing can turn the build unstable or red
after the file is written. Only `deck/release` reads it (`copyArtifactPermission`
allows `/deck/release`, and `/deck/ci/*` for the Allure history).

**Telegram:** every build posts one message to the homelab notifier
(`https://notify.wisent-owl.ts.net/notify`) through `notifyTelegram` from the homelab
shared library (`@Library('homelab')`, github.com/n-orlov/jenkins-library), in
`post { cleanup }` so it carries the final result. The message has the
result (FIXED after a red build), branch, build link, failed stage, commit,
test counts and duration. Only a red (failed, unstable or aborted) build of
`main`, or a red nightly, makes a sound; other branches and green builds
arrive silently. `deck/release` posts every result, with sound.

## The shard planner (`ci/shardplan`, R471)

`ci/shardplan` is a stdlib-only Go tool that turns a recorded whole-suite run
into a shard plan. Run from the repository root:

```
ci/run.sh go run ./ci/shardplan -junit ci-results/junit-merged -target 90 -o ci/shard-plan.json
```

Its flags:

| flag | meaning |
|---|---|
| `-junit <dir>` | the merged JUnit directory of a full suite run; it reads `junit-go.xml` and `junit-features.xml` from it. Both files must exist. |
| `-target <seconds>` | the target recorded weight of one shard; default 90. Must be positive. |
| `-o <file>` | the JSON plan file it writes. |
| `-print <file>` | reads a plan JSON and prints one TSV line per shard (`id`, `kind`, comma-separated members) instead of planning. The Jenkinsfile's Prepare stage reads the checked-in plan this way -- the CI image carries no JSON parser -- and a malformed or empty plan fails Prepare loudly. |
| `-tests <package>#<i>/<n>` | prints the `go test -run` pattern of one part of a package (below) instead of planning. |

The plan's `shards` each carry an `id` (`unit-NN` / `features-NN`), a `kind`, a
`weight` in recorded seconds (rounded to milliseconds) and their `members`:
unit shards partition every package `go list ./...` names (including
`features/`, for its non-`TestFeatures` functions), and features shards
partition every `features/*.feature` file present. Weights come from the
JUnit testsuite times: `junit-go.xml` names its suites by package path, while
godog names its suites by the `Feature:` title line, so each feature file is
matched to its suite through its own `Feature:` title. A package or file the
JUnit never saw is still placed, with weight 0.

A package heavier than the target is split into `ceil(weight/target)` parts,
written `<package>#<i>/<n>`, each alone in its own shard. The plan does not list
a part's tests: `ci/suite.sh` and `ci/stability.sh` ask `-tests` when the shard
runs, which reads the package's test files, sorts the test names and deals them
round-robin over the parts. So a test added after the plan was made is always in
exactly one part, and the plan needs no regeneration for it.

The rest of each kind is cut toward the target by longest-processing-time-first greedy
assignment into `ceil(total/target)` shards (at most one per member), so no
shard exceeds the target by more than its largest single member. Equal-load
ties go to the shard with the fewest members, so weight-0 members spread
over the still-empty shards and every shard in the plan is nonempty. The
output is deterministic for the same input: a second run on the same JUnit
is byte-identical.

The plan is checked in as `ci/shard-plan.json`, generated at `-target 90`
from the archived `ci-results/junit-merged/` of a green `deck/ci` main push
build, and the Jenkinsfile's Prepare stage reads it on every build: the Gate
parallel map declares one branch per shard it names, never a hand-written
stage list. To regenerate it, download that build's `junit-go.xml` and
`junit-features.xml` artifacts (under `ci-results/junit-merged/` on the
build's artifact page) into the gitignored `ci-results/junit-merged/` and
run the command above; the same input reproduces the file byte-for-byte.
The `ci/repocheck` shard-plan test pins the plan to the live repository:
every package `go list ./...` names and every `features/*.feature` file
present must appear exactly once in the plan of its kind (a split package as
all of its parts, once each), and a member the
repository does not have is rejected. Weights are scheduling estimates,
never a gate; only a missing or duplicated member is a defect.

## Shard selection (`ci/suite.sh`, R472)

`ci/suite.sh` accepts two additive selectors, both captured before the
`DECK_*` scrub and both optional -- with neither set the script runs the
whole suite exactly as before:

| selector | effect |
|---|---|
| `DECK_CI_GO_PACKAGES` | narrows the unit pass's package list (the existing knob); one package part `<package>#<i>/<n>` runs that part's tests alone; the literal value `none` skips the unit pass entirely. |
| `DECK_CI_FEATURES_PATHS` | a comma-separated list of feature files, handed verbatim to the features pass as `DECK_GODOG_PATHS` (paths are interpreted by `features/godog_test.go` relative to `features/`, e.g. `session_groups.feature`); the literal value `none` skips the features pass. |

A skipped pass writes none of its own artifacts: no per-pass JUnit
(`junit-go.xml` / `junit-features.xml`, raw or under `junit-merged/`), no
`covdata-unit/` / `covdata-features/`, no `flaky-go.txt` /
`flaky-features.txt`, no legacy `coverage-unit.out` /
`coverage-features.out`, and no Allure entries for that pass. The
cross-pass outputs that need both passes -- `coverage-merged.out` and the
two-column `coverage-summary.txt` -- are skipped with it: a shard's union
is the controller-side merge's job (R473), and the coverage/CRAP gates
read that union, never a shard's own partial profile. The run-level
`allure-results/environment.properties` and `executor.json` are written
either way. Selecting out both passes is a misconfiguration: the script
says so and exits non-zero. The merge and Allure-conversion steps are
gated on pass execution, so a stale JUnit file of a skipped pass left in
the output directory (raw, merged, or the synthetic aborted marker) is
never merged into `junit-merged/` or converted into Allure results -- a
shard reports only the passes it actually ran.

The `DECK_*` scrub still runs after the selectors are captured and
before any workload child is spawned -- the default `go list ./...`
package discovery included -- so a leaked `DECK_GODOG_PATHS` (or any
other `DECK_*`) from the caller's shell never reaches a child; the
captured selection is passed per invocation instead. The scrub is a plain
in-process `unset` of every identifier-shaped `DECK_*` name: digit-leading
suffixes (`DECK_9SELECTOR`) and the empty suffix (`DECK_`) included.
`ci/merge.sh` and `ci/quality.sh` scrub with
the same mechanism. `ci/suitecheck`'s
selection tests (`selection_test.go`, against
`testdata/selectfixture/`) pin all of this: the unit-only and features-only
artifact sets, a narrowed features run executing only the named files,
seeded stale JUnit files of a skipped pass ignored by the merge and Allure
steps, and a seeded `DECK_*` leak scrubbed alongside a selection. The
workload-child scrub tests (`scrubdiscovery_test.go`, same fixture) put a
recording `go` wrapper ahead of the real toolchain on `PATH` and pin that
every `go` invocation -- default package discovery, both gotestsum passes
and the children underneath them -- sees no inherited `DECK_*`, while an
explicit selection reaches only its own pass. The name-shape cases pin
digit-leading, empty and purely numeric suffixes alongside ordinary
names, and `ci/merge.sh`'s and `ci/quality.sh`'s own scrub tests
(`ci/suitecheck`'s merge test, `ci/qualitycheck`'s e2e cases) pin the same
rule for their workload children.

`ci/stability.sh` takes the same two selectors for a Stability branch; with
neither set every run is the whole suite.

## Controller-side merge (`ci/merge.sh`, R473)

`ci/merge.sh <outdir> <shard-dir>...` takes N shard output directories (each
written by a selected `ci/suite.sh` run) and produces exactly the artifact
set one whole-suite run produces, so every downstream consumer reads a
whole-suite-equivalent union:

| artifact | how the merge builds it |
|---|---|
| `coverage-merged.out` | one `go tool covdata textfmt -i=<dirs>` call over **every** shard's `covdata-unit` and `covdata-features` directory (the tool's own per-block de-duplication, never a concatenation of legacy profiles). No covdata at all, or a merged profile with no blocks, exits non-zero. |
| `coverage-unit.out` / `coverage-features.out` | the same union restricted to each pass's covdata dirs, bridged to the legacy text format; a pass no shard ran gets a mode-only profile. |
| `junit-merged/` | `ci/junitflaky` over the union of every shard's own `junit-merged/junit-go.xml` / `junit-features.xml`, in shard order. The shard already folded its retries and chose its features fallback; re-folding the union is idempotent on a folded case and recounts the totals. A pass no shard ran writes no merged file. |
| `allure-results/` | every shard's native features results copied in, plus the merged unit JUnit converted **once** by `ci/junit2allure -group unit`. A shard's own unit conversion is dropped first (its results carry the compact label `{"name":"parentSuite","value":"unit"}`), so the merged conversion never duplicates it; `environment.properties` and `executor.json` are written fresh for the whole build. |
| `coverage-summary.txt` | the same two-column package table `ci/suite.sh` prints. |
| `flaky-go.txt` / `flaky-features.txt` | the shards' flaky lists concatenated in shard order, without loss. |

A shard directory that does not exist is a usage error, and a shard that is
simply not passed contributes nothing: its packages read 0% (or go missing)
and `ci/covgate` fails naming them -- a dropped shard is never silently
covered. Like `ci/suite.sh` and `ci/quality.sh`, the script scrubs every
leaked `DECK_*` variable after capturing its own `DECK_CI_*` report settings.
`ci/suitecheck`'s merge tests (`merge_test.go`, against
`testdata/mergefixture/`) pin the union with the real `ci/covgate`: two
complementary shards pass the gate, dropping one leaves its package at 0%
and fails the gate naming it, and a test that failed in one shard and passed
on its retry is one flaky-passing `<testcase>` in the merged JUnit with both
shards' flaky lists intact.

`ci/quality.sh`'s coverage and CRAP gates read **only** this merged
`coverage-merged.out` -- in a sharded build the one `ci/merge.sh` writes --
never a shard's own partial profile.

## Reports

Everything is on the Jenkins build page. The reports node (`post { always }`,
through `twoTries`) builds them from the unstashed merged results
(`unstash 'merged'` -- what Merge + Quality stashed; a build that never
merged has no such stash, and the unstash's absence is tolerated), so a red
build has them too; the CI summary page is rendered once by the build's last
node block (`post { cleanup }`, after Telegram) from those inputs:

- **Test Result**: the merged JUnit (`ci-results/junit-merged/*.xml`), with
  per-test history. It never marks a build unstable on its own: the shard's
  suite run decides.
- **Allure**: `ci/jenkins-report.sh` runs `ci/allure-report.sh` on the agent
  (Allure needs a JRE, which the agent has and `ci/Dockerfile` does not). The
  report's `history/` is archived as `allure-history/` and copied into the next
  build of the same branch (`copyArtifacts`, last completed build), so trends
  carry over per branch. `ci/allure-report.sh` verifies the Allure CLI archive
  against a pinned SHA-256 (changing `ALLURE_VERSION` needs a new
  `ALLURE_SHA256`), downloads with one `curl` attempt, and caches the verified
  archive in `~/.cache/deck-allure` on the agent (`ALLURE_CACHE_DIR`), re-verified
  before every use.
- **CI summary**: `ci/summary.sh`'s counts, flaky tests, slowest packages and
  coverage table, the nightly stability verdicts (three runs, one
  `stability: N/3 passed` line from `ci/stability-verdicts.sh`; a run with a
  shard that left no log is a FAIL) and the
  quality gate report,
  rendered as HTML by `ci/summary-page.sh` -- once, in the build's last node
  block (`twoTries('CI summary')`, `post { cleanup }` after Telegram), from
  `ci/jenkins-report.sh`'s inputs and the settled retried-stages record
  (which carries that block's own second-try recovery too, the argument
  `twoTries` hands its body):
  headline tiles, tables, and one
  collapsible section per gate (open when it failed). The counts read only
  the merged JUnit union (`junit-merged/`, what the unstash brings): the raw
  per-pass JUnit files are one pass's (one shard's) partial results and are
  never counted -- no merged union means no JUnit counts.
- **Build page summary line** (badge plugin `addSummary`): pass/fail/skip/flaky
  counts and unit coverage, linking to both reports.
- **README badges** (`embeddable-build-status`): `build` (the plugin's own),
  and `tests`, `coverage`, `quality`, which `post { always }` declares on every
  build with `addEmbeddableBadgeConfiguration` ("not run" until the build fills
  them in). Jenkins stays on the tailnet; the homelab's public nginx proxies
  `https://int21h.mooo.com/jenkins-static/deck/ci/<branch>/<id>.svg` to the
  badge endpoint, because the `deck` folder grants anonymous `Job/ViewStatus`
  (badges only, no build pages). The README shows `main`'s, each linked to
  its report in the last completed build (`build` to the run, `tests` to
  Allure, `coverage` and `quality` to the CI summary); the links open on the
  tailnet only. Link per build (`lastCompletedBuild/<report>/`): with
  `keepAll` the job-level report URL has no files and errors.
- **Artifacts**: the `ci-results/` text, XML and coverage files, the CI summary
  and `allure-history/`.

The HTML reports need Jenkins' default Content-Security-Policy relaxed (Allure
runs JavaScript); the controller is configured that way.

`install.sh` downloads over `--proto =https` only; its `checksums.txt` comes
from the same release as the binary, so the check catches a corrupt download,
not tampering.

## Lint

`.golangci.yml` (golangci-lint v2, the version pinned in `ci/Dockerfile`) is the
lint configuration (R188): the `standard` linters plus gosec, revive, gocritic,
errorlint, misspell, unconvert, unparam, bodyclose, copyloopvar and nolintlint
(`require-specific`, `require-explanation`); gocognit is not enabled, CRAP is the
complexity gate. Its only exclusions are two `_test.go`-scoped rules (gosec
G204/G304/G301/G302/G306, and errcheck on `Close`), each with its reason in the
file; production code has none, and golangci's default skip of files with a
"generated" header is turned off (`exclusions.generated: disable`).
`ci/lintcheck/golangci_test.go` runs the real binary to prove a seeded unchecked
error (also under a generated-file header), a `//nolint` without a linter name or
a reason, and an empty package list each fail. It is a required gate at zero
findings: `ci/golangci.sh` is the one invocation (`golangci-lint run ./...`
from the repository root, tests included), run by `ci/lint.sh` (the Lint lane
of the Gate's parallel map, alongside the suite shards with no ordering
dependency) and by `ci/quality.sh`'s `golangci` gate in Merge + Quality on the
merged union -- two distinct gates sharing one invocation, so they cannot
disagree. `gofmt`, `go vet` and `go mod tidy` stay only in `ci/lint.sh`
(golangci's formatters are off). `ci/repocheck/lintgate_test.go` fails if
the Lint stage stops reaching the linter, the quality gate is off, or those three
checks appear in a second place; `ci/repocheck/lintdocs_test.go` fails if any
of these passages reintroduces a Lint-vs-suite ordering claim or drops the
lane/gate distinction; `ci/repocheck/jenkinsfile_test.go` pins the
stage order, the extended lane, the quality gates, the reports, the release
candidate and `Jenkinsfile.release`'s rules.

`go.mod` carries a `toolchain go1.N.P` line matching the `deck-ci` image's Go
(`ci/Dockerfile`), so `go install` and local builds use the patched release
rather than the `go 1.25.0` floor. CI and release builds use the image's Go.
`ci/repocheck` fails if the line is removed or names a floor release; bump it
together with the image's Go. Both `FROM` lines of `ci/Dockerfile` are pinned
by `@sha256` digest (`ci/repocheck/dockerfiledigest_test.go`).

The image pulls Go modules through hotel's LAN dependency cache first
(R482): both `ci/Dockerfile` stages set
`GOPROXY=https://deps.wisent-owl.ts.net/go|https://proxy.golang.org|direct`
(the tools stage's ENV before its `go install` of golangci-lint/govulncheck),
and the final image sets
`TRIVY_DB_REPOSITORY=mirror.wisent-owl.ts.net/ghcr/aquasecurity/trivy-db` so
the quality gate's trivy pulls its vulnerability DB through the LAN OCI
mirror, including the nightly fresh-DB rescan. The `|` separator falls back
on ANY error -- the mirror is tailnet-only, so off-tailnet or down it must
fall back to the public proxy; a comma would fall back only on 404/410,
which an unreachable mirror never returns. `GOSUMDB` is unchanged (never
set: sum.golang.org direct; the cache answers 404 on `/sumdb/`).
`ci/repocheck/mirror_test.go` pins both settings per stage and rejects a
comma-only fallback. Docker Hub image pulls already go through
`mirror.wisent-owl.ts.net` via dockerd `registry-mirrors` fleet-wide; no
repo change for that.

## Retry-once / flaky rule

A test (or, for `features/`, a scenario) that fails once and then passes on
an immediate retry is recorded as **flaky**, not failed: the check stays
green, but the flaky result surfaces in the CI summary and in Allure. A
test that fails twice in a row fails the check.

- The ordinary Go package matrix (`ci/suite.sh`, pass 1) uses gotestsum's own
  `--rerun-fails=1`, which reruns exactly the failed test function.
- `features/` (pass 2) is the single Go test function `TestFeatures`, which
  fans out into every Godog scenario via `godog.TestSuite`. Handing that to
  `--rerun-fails` would rerun the *entire* package on any one scenario's
  failure, so `ci/suite.sh` instead: runs `TestFeatures` once, parses Godog's
  own pretty-formatter "Failed steps" summary for each failed scenario's
  `<file>:<line>`, and reruns only that scenario
  (`DECK_GODOG_PATHS=<file>:<line>`). A scenario that passes on that solo
  rerun is flaky; one that fails again fails the check.
- `ci/junitflaky` then folds each retried-but-ultimately-passing test into
  one passing JUnit `<testcase>` carrying its earlier failures as
  `<rerunFailure>`/`<rerunError>` -- the Allure JUnit plugin's own flaky
  convention -- so a retry-recovered test reads as flaky in the report
  rather than as an ordinary failure.
- No flake is advisory. A retry keeps one build usable, but the test it
  recovered is a defect to find the cause of, and never cured by loosening the
  test's own assertion or deadline. Three causes came up often enough to have
  a standing answer:
  - **A slow phone disk.** `ci/run.sh` keeps `/tmp` in memory, because an
    fsync on a flash disk that other builds are writing to can take seconds.
  - **"text file busy".** A test that writes a program and runs it uses
    `testexec.WriteFile`, which keeps other goroutines' forks out while the
    file is open; `ci/repocheck` refuses a plain `os.WriteFile` for it.
  - **A step that takes the first sign for the settled state** (tmux clipping
    a frame before the agent redraws it, a client counted as attached before
    its window has a size). Wait for the state the next step relies on.

## Race builds and wall-clock budgets

SPEC.md §3.1 gives `_hook` a wall-clock budget (store write < 20 ms,
uncontended) that is asserted "for a normal build ... not [on] a `-race`
build", and §13.2 repeats it as one of the things that keeps a red `main`
run a true positive: "a wall-clock budget ... is asserted on normal builds
only, never on the `-race` build". The extended (nightly or `EXTENDED`) build
is the only one that ever runs with `-race` (`DECK_CI_GO_EXTRA_FLAGS`
is set to `-race` only for those; `ci/suite.sh`
switches its `-covermode` to `atomic` automatically whenever that variable
mentions `-race`, and hands the same mode to the features pass as `DECK_FEATURES_COVERMODE` so the black-box deck binary is built with a matching `-covermode`; mixed `set`/`atomic` covdata cannot be merged into `coverage-merged.out`) -- so any test asserting a wall-clock budget has to know,
from inside the test binary itself, whether it is presently running under
`-race`, without CI having to pass it anything extra.

`internal/racebuild` is that signal: a build-tagged package exposing one
constant, `racebuild.Enabled` -- `false` in `racebuild_norace.go` (build tag
`!race`), `true` in `racebuild_race.go` (build tag `race`). A budget
assertion consults it directly (for example, `features/`'s
`hookStoreDurationBelow` and `sessionsCreatedGapWithinBudget` helpers) and
skips the wall-clock comparison whenever it is `true`, rather than loosening
the budget's own numeric threshold -- so the nightly `-race` run, several
times slower by design, never turns a real budget into a flaky or
permanently-red assertion, and the assertion still runs at full strength on
every other build, which never sets `-race`. A *deadline* (a
test waiting on an external, polled event, e.g. a pty frame or a process
exit) is a different kind of assertion from a *budget* (a bound on this
binary's own uncontended work) and is never exempted the budget's way --
skipping the comparison outright would let the awaited condition go
unchecked. Instead a race build only WIDENS how long a deadline polls for
the condition to become true; it never skips the wait or weakens what is
being checked. `features/`'s `reconcileIntervalPollDeadline` and
`r150LiveOuterDeadline` helpers consult `racebuild.Enabled` this way, so
both budget assertions and race-widened deadlines consult
`racebuild.Enabled` -- the two differ in what they do with it (skip the
comparison vs. widen the bound), not in whether they consult it at all.

## Coverage

- The ordinary Go matrix does not use `-coverprofile` directly. gotestsum's
  own `--rerun-fails=1` reruns a failed test with a *second*, separate `go
  test` invocation, and each `go test` call -- retry included -- writes a
  `-coverprofile` path from scratch rather than merging into whatever is
  already there; the moment any test anywhere needed a retry, that retry's
  own invocation would clobber the whole profile with only its own (one
  package, one test) coverage, deleting every other package's data. So the
  unit pass instead runs with `-cover` and `-args -test.gocoverdir=<dir>`:
  every invocation (the initial run and every gotestsum retry) writes its
  own uniquely-named counter files into that one shared directory, so
  counters from every attempt -- including packages/tests that were never
  retried at all -- accumulate instead of clobbering each other.
- `features/` drives a built `deck` binary out-of-process, so neither
  `-coverprofile` nor `-cover` on the `go test` invocation itself would
  report anything for the code those scenarios exercise. The binary is
  instead built with `go build -cover` and run with `GOCOVERDIR` set to its
  own counter directory, for the same retry-safe reason: every scenario's
  spawned deck process, and every solo scenario rerun, gets its own
  uniquely-named counter files in that directory rather than overwriting a
  shared one.
- Both counter directories are converted with `go tool covdata textfmt`
  into the same legacy text format `go tool cover` understands, so one
  small package-by-package aggregator can read both without needing two
  unrelated summarizers.
- The unit pass also runs with `-coverpkg=./...`, so its counters cover
  every package in the module, not only the package each test lives in.
  Both counter directories are then merged by one `go tool covdata textfmt
  -i=<unit>,<features>` call into `<outdir>/coverage-merged.out`, and
  `ci/suite.sh` exits non-zero when that merged profile has no blocks.
  This cross-pass merge happens only when both passes ran: a single-pass
  shard run writes no `coverage-merged.out` at all (see Shard selection
  above); the union of every shard's covdata is the controller-side merge's
  job (`ci/merge.sh`, above), and the coverage and CRAP gates read that
  union and no other profile.
- `ci/suite.sh [<outdir>]` takes its output directory as an optional first
  argument (`DECK_CI_OUT` is still honoured when it is absent). After
  reading its own `DECK_CI_*` settings (including `DECK_CI_GO_EXTRA_FLAGS`,
  captured first so `-race` still reaches both passes, and the shard
  selectors `DECK_CI_GO_PACKAGES`/`DECK_CI_FEATURES_PATHS`), it unsets every
  `DECK_*` variable in its environment before launching any workload child
  -- the default `go list ./...` package discovery included -- so a
  leaked `DECK_GODOG_PATHS`/`DECK_HOME` from the caller's shell never
  reaches discovery or the tests; the `DECK_GODOG_*` values the script sets itself are
  passed per invocation.
- `ci/suite.sh` prints a per-package coverage table (`unit` column vs
  `features/ (black-box)` column) plus a `TOTAL` row. That table is
  surfaced in two places: the build's "CI summary" page (`ci/summary.sh`
  cats it under a `#### coverage` heading; its unit `TOTAL` is also on the
  build page's summary line) and the build's archived artifacts
  (`coverage-summary.txt`, both per-pass legacy-format profiles and
  `coverage-merged.out`). The
  Allure report does not display it. The coverage gate (`ci/covgate`, R189,
  below) is what gates on it.

## CRAP scoring (`ci/crapgate`, R187)

`go run ./ci/crapgate -profile <coverprofile> -max <ceiling> [-filter
<pkg-dir>[:<file,...>]]` is a stdlib-only (no `golang.org/x/tools/cover`, no
third-party module of any kind) CRAP scorer. `ci/quality.sh`'s crap gate
(below) drives it over the whole module; its own rules are locked by its
own table tests (`ci/run.sh go test -count=1 ./ci/crapgate/`):

- McCabe complexity via `go/ast`: `cc = 1 + if + for + range + case +
  comm-case + && + ||`. A `default:`/`case` with no `List` (the `select`
  equivalent, a `CommClause` with a nil `Comm`) adds nothing. A closure
  (`FuncLit`) defined inside a named function is walked into, not skipped --
  its branches count into the enclosing function's score, and a closure is
  never scored as a function of its own.
- `CRAP = cc² × (1 − cov)³ + cc`. A function with zero top-level statements
  (an empty body) is defined as 100% covered, so its CRAP collapses to its
  own `cc` regardless of what the profile does or does not say about it.
- Coverage per function comes from the profile's own blocks (the same
  `name:startLine.startCol,endLine.endCol numStmt count` format `go test
  -coverprofile`/`go tool covdata textfmt` both emit), summed over whichever
  blocks fall inside that function's line range. A function present in
  source whose file has no matching block anywhere in the profile at all
  (never built under the profile's own `-coverpkg`/package selection) is
  scored at 0% -- never silently skipped.
- `-filter` takes either a bare package directory (every non-test `.go` file
  directly inside it) or `<pkg-dir>:<file,...>` (only the named files); with
  no `-filter` the whole module (found by walking up from the working
  directory for `go.mod`) is scanned.
- Exit codes: `0` nothing over `-max`; `1` one or more functions over it,
  named in the report by `file:line`, `cc`, `cov` and `CRAP`; `2` a
  usage/input error -- a missing or empty profile, or a scan that found zero
  scored functions (a typo'd `-filter` must never read as a clean bill of
  health).

## The coverage gate (`ci/covgate`, R189)

`go run ./ci/covgate -config <ci/quality.json> -profile <merged coverprofile>`
is a stdlib-only scorer over the merged unit + features profile
(`coverage-merged.out`), counting statements (a block listed twice counts once,
covered if any run covered it):

- the **product total** must reach `coverage.total_floor` (85) and **every
  product package** must reach `coverage.package_floor` (80). The `ci/*` Go
  tools count as product; the `cmd/fake-*` fixtures are left out of the product
  total and each must reach `coverage.fixture_floor` (50) instead;
- a package is a directory with a non-test `.go` file (hidden and `_` dirs,
  `vendor`, `testdata`, `ci-results` and nested modules are not part of the
  set). A package with no statements in the profile fails -- a package that
  was never built under the profile must never read as covered -- unless it is
  named, by exact path, in `zeroStatementPackages` in `ci/covgate/main.go`.
  That commented list holds `internal/racebuild` (constants only) and the
  doc-only `internal/notify`, `internal/search`, `internal/unit`. Naming a
  package that does have statements, or whose source is gone, fails too, so
  the list cannot become a hiding place; it is never a glob;
- a package (or the total) that beats its floor by 1 pp or more is named in a
  `tighten:` prompt: raise that floor in `ci/quality.json`;
- exit codes: `0` every floor met, `1` a floor missed (each miss named with its
  percentage and statement counts), `2` bad input -- a missing, empty or
  mode-only profile, a floor outside (0, 100], or a profile with no product
  statements.

`ci/covgate`'s own tests seed a 79% package, an 84% total and an empty profile
and require each to fail; `ci/qualitycheck`'s tests drive the on gate over this
repository's real package set.

## The quality gates (`ci/quality.sh`, `ci/quality.json`, R187)

`ci/quality.sh [<suite-outdir>] [<config-path>]` is the one entry point for
every quality gate (`ci/run.sh ci/quality.sh`, defaulting `<suite-outdir>` to
`ci-results` -- the same directory `ci/suite.sh ci-results` writes
`coverage-merged.out` into -- and `<config-path>` to the checked-in
`ci/quality.json`). Like `ci/suite.sh`, it scrubs every `DECK_*` variable
from its own environment before running anything, so a variable leaked from
the caller's shell can never reach a gate subprocess. It is the
Jenkinsfile's Merge + Quality stage, gating the merged union of every shard.

`ci/quality.json` is the single thresholds file -- every gate reads its
threshold from here and nowhere else:

```json
{
    "coverage": {
        "enabled": true, "total_floor": 85, "package_floor": 80, "fixture_floor": 50
    },
    "crap": {
        "enabled": true, "ceiling": 10, "fixture_ceiling": 10
    },
    "trivy": {
        "enabled": true, "severity": "HIGH,CRITICAL"
    },
    "govulncheck": {
        "enabled": true
    },
    "golangci": {
        "enabled": true
    }
}
```

- `coverage` (R189) is on: `ci/quality.sh` runs `go run ./ci/covgate -config
  ci/quality.json -profile <outdir>/coverage-merged.out`. See "The coverage
  gate" below for what it scores. Floors never go down (the loosening test
  covers the three floors and the flag).
- `crap` (R191; 30, then 20 under R192, now 10 under R193) is on at ceiling 10 for
  product and `cmd/fake-*` alike, with no allow-list and no exempted function: `ci/quality.sh` runs `go run ./ci/crapgate
  -profile <outdir>/coverage-merged.out -max 10` over the whole module. The gate
  is only valid on the merged unit + features profile (a unit-only profile
  scores every feature-covered function low). Its own tests seed a function
  over the checked-in ceiling and require the gate to fail and name it.
- `crap.ceiling` is the CRAP gate's ceiling (`ci/crapgate -max`), ratcheted
  30 -> 20 -> 15 -> 10 by R191-R193. `crap.fixture_ceiling` is carried as
  its own field even though R187 sets it equal to `ceiling` ("the same CRAP
  ceiling as product") -- a separate field is what lets a loosening test
  catch either one being loosened on its own. The gate itself always scans
  the whole module in one pass (no `-filter`), so the two thresholds only
  diverge in the config, never in enforcement, for as long as they stay
  equal.
- `trivy` (R190) runs `trivy fs` over the repository root with
  `--scanners vuln,secret,misconfig`, `--severity HIGH,CRITICAL`,
  `--ignore-unfixed` and `--exit-code 1`. `severity` must keep both `HIGH`
  and `CRITICAL` (the gate refuses anything else, and the loosening test
  fails if a level is dropped or the gate switched off). The DB cache is
  `/go-cache/trivy` (the existing volume, so a warm run is fast); outside the
  image `ci/quality.sh` falls back to a temp dir, and `TRIVY_CACHE_DIR`
  overrides both. Skipped, by exact path with the reason in
  `ci/qualitycheck/trivy.go`: the 11 MB stability log
  `docs/reports/phase3g-812-stability10/summary.log`, and `ci-results/`
  (the suite's own generated output, not repo content). Also skipped, by
  exact (glob-escaped) path: whatever git itself reports in the scan target
  as untracked AND ignored (`git ls-files --others --ignored
  --exclude-standard --directory`) -- a checkout's local leftovers such as an
  agent's `.claude/` scratch tree, a `.spike-preview/` clone or `bin/`, which
  a clean CI checkout never has, so the gate's verdict is the same on a
  developer's checkout as in CI. A tracked file is never skipped (even one
  matching an ignore pattern), nor an untracked file git would commit; outside
  a git work tree, or if git cannot run, nothing extra is skipped (the
  stricter scan). The gate fails on an
  empty or wrong scan target (no files, or no `go.mod`) without running
  trivy, because trivy itself exits 0 on an empty directory.
  When trivy's output names a failed vulnerability-database download (a
  mirror 404 or registry outage, which says nothing about the tree), the gate
  tries again, three attempts in all with a 20 s pause; a finding or any other
  failure is never retried, and a database that never arrives still fails the
  gate.
  Exceptions live only in `.trivyignore`, one per line, in the form
  `<ID> review-by:YYYY-MM-DD # <reason>`: a line with no reason, no date, or a
  date before today (UTC) fails the gate and
  `TestTrivyIgnore_CheckedInFileIsValid`. `golang.org/x/text` is at v0.39.0
  (fixing CVE-2026-56852), so there are no exceptions at present.
- `govulncheck` (R190) runs `govulncheck ./...` from the repository root with
  `GOTOOLCHAIN=local` (the image's pinned binary, v1.8.0), failing on a
  vulnerability whose vulnerable function the code actually calls (exit 3);
  an imported-but-uncalled finding does not fail it. Two guards keep it from
  passing vacuously: the running `go version` must not be older than
  `go.mod`'s `toolchain` line (the `go` line when there is none), and the
  target must hold a `go.mod` and Go files -- an empty or wrong target fails
  without running govulncheck. Its vulnerability-database cache follows
  `XDG_CACHE_HOME`, which `ci/quality.sh` points at `/go-cache/xdg-cache` in
  the image. Switching it off is a loosening the threshold test rejects. Its
  tests (`ci/qualitycheck/govulncheck_test.go`) run the real govulncheck
  against a vendored vulnerable-module fixture with a local `file://`
  database, so they need no network.
- `golangci` (R188) runs `ci/golangci.sh`, the same single invocation as
  `ci/lint.sh`'s last stage, and has no threshold: any finding, a missing
  script or a linter that cannot run fails it. Switching it off is a loosening
  the threshold test rejects (`ci/qualitycheck/golangci_test.go`).
- Every gate in the file is on. R187 shipped them all `enabled: false` ("no
  gate on yet"); each was switched on only once the product passed it
  locally, and switching one back off is a loosening the threshold test
  rejects.

`ci/qualitycheck` (`go run ./ci/qualitycheck -config <path> -profile
<path>`) does the actual gate work behind `ci/quality.sh`: it reads
`ci/quality.json`, runs every gate whose flag is on, prints one `=== <gate>
gate ===` report section per on gate (top offenders, then a "what to do"
line), and exits non-zero if any on gate failed -- `0` if every on gate
passed (or none are on), `1` if at least one failed, `2` on a usage/input
error (a missing/malformed config, or a profile a gate needed but did not
get). Its own tests (`ci/run.sh go test -count=1 ./ci/qualitycheck/`) drive
the real `ci/quality.sh` end to end: one seeds a failing crap gate (a
ceiling of 0 against a profile with no real coverage data, so every scanned
function in the whole repo is over it) and asserts the non-zero exit; another
seeds a `DECK_*` variable and a `go` wrapper on `PATH` that records every
`DECK_*` variable any invocation of `go` sees, and fails if that log is ever
non-empty.

**The loosening test (`TestThresholdsNotLoosened`, task 085, R187).** The
same package's `TestThresholdsNotLoosened` compares the checked-in
`ci/quality.json` against the base-branch copy, resolved exactly as R187
specifies: `git merge-base HEAD origin/main`, falling back to `HEAD~1` on a
shallow clone, with a clear error naming both failures if even that
fallback cannot resolve a ref. It fails if any floor dropped, any ceiling
rose, or a gate switched from on to off relative to base; tightening (or an
unchanged copy) always passes. The comparison and the "resolve the base
copy" step are split apart (`looserThresholds`, `checkThresholdsNotLoosened`,
`loadBaseConfig`/`resolveBaseRef`) so a dedicated unit test can stub the
resolver to simulate "no base copy resolves" and assert the result is a
returned error, never a skip -- there is no code path in
`checkThresholdsNotLoosened` that calls `t.Skip`. Other unit tests seed a
loosened copy (a lower floor, a raised ceiling, a gate switched off) against
a fixed base and assert the comparison fails, and a tightened copy against
the same base and assert it passes.

## Gate reference (R198)

Every gate is run by `ci/quality.sh` (locally: `ci/run.sh ci/quality.sh`,
after `ci/run.sh ci/suite.sh ci-results` has written the merged profile the
coverage and CRAP gates read), and every threshold lives in one file,
`ci/quality.json`. Each on gate prints one `=== <gate> gate ===` section: the
tool's own report (top offenders, each named by `file:line` or module), then a
single `what to do:` line (`nothing -- ...` when it passed). The run exits `1`
if any on gate failed. To read a failure: find the first `=== ... gate ===`
section whose body is not `what to do: nothing`, fix what it names, and re-run
that one tool (the commands below) rather than the whole suite.

Where the report appears: `ci/quality.sh` prints the report on stdout (so a
local run shows exactly the text CI shows) and also writes the same text to
`<suite-outdir>/quality-report.txt` (`ci-results/quality-report.txt`). That file
is what crosses the `ci/run.sh` sibling boundary: the sibling bind-mounts the
checkout, so the reports node (`ci/jenkins-report.sh`, in the Jenkinsfile's
`post { always }`) reads it back for the build's "CI summary" page
(`ci/summary-page.sh`), whether the gates
passed or failed. Merge + Quality wraps the gates in `catchError`, so a red
gate fails the build without stopping the later stages or the reports. A run
that died before printing any section leaves a one-line report saying so. The
file is also archived with the build. `ci/qualitycheck`'s
`TestQualityShWritesReport*` fail if the script stops writing it.

| Gate | Threshold (`ci/quality.json`) | A failure names | Run it alone |
| --- | --- | --- | --- |
| coverage | `coverage.total_floor` 85, `package_floor` 80, `fixture_floor` 50 | each package or total under its floor, with percentage and statement counts | `go run ./ci/covgate -config ci/quality.json -profile ci-results/coverage-merged.out` |
| CRAP | `crap.ceiling` and `crap.fixture_ceiling` | each function over the ceiling: `file:line`, `cc`, `cov`, `CRAP` | `go run ./ci/crapgate -profile ci-results/coverage-merged.out -max 10` |
| golangci-lint | none: zero findings | each finding, as golangci prints it | `ci/golangci.sh` |
| govulncheck | none: no reachable vulnerability | the vulnerable module/standard-library symbol and its fixed version | `go run ./ci/qualitycheck -config ci/quality.json -profile ci-results/coverage-merged.out` with only `govulncheck` on |
| trivy | `trivy.severity` `HIGH,CRITICAL` | each vulnerability, secret or misconfiguration with its fixed version, or a bad `.trivyignore` line | same, with only `trivy` on |

All five run through `ci/run.sh` in the `deck-ci` image so local and CI results
agree; the coverage and CRAP gates are only meaningful on the merged unit +
features profile, never a unit-only one.

**The CRAP stage that is on.** The ceiling is ratcheted 30 -> 20 -> 15 -> 10
(R191-R193), one stage per commit, each only once the whole tree was clean at it.
The ceiling `ci/quality.json` holds at this commit: **CRAP ceiling 10** (the
fixture ceiling is 10 as well). `TestDocsCiMdStatesTheCheckedInCrapCeiling`
(`ci/qualitycheck`) fails if this paragraph's number differs from
`ci/quality.json`, so changing one means changing the other in the same commit.

**Adopting or tightening a ratchet.**

- Tightening: measure first (run the gate alone at the lower number over the
  merged profile of a green build, or the `tighten:` prompt for a coverage
  floor), cure every named offender at its root (lift a helper, add a behaviour
  test), and only then lower the number in `ci/quality.json`, in the same
  commit that updates this file and renames the ceiling test. If the next stage
  cannot be reached cleanly, stay at the last clean stage and list what is left;
  a half-done stage is never committed as on.
- Adopting a new gate: add it to `ci/quality.json` with `enabled: false`, make
  the product pass it locally, then switch it on. A seeded-failure test proves
  it fails when it should.
- Loosening is refused: `TestThresholdsNotLoosened` fails the build when a floor
  drops, a ceiling rises or a gate goes from on to off against the base branch.
  There is no override; a ratchet only moves toward stricter.

**Exceptions policy.**

- `.trivyignore` is the only place a trivy finding may be waived: one line per
  exception, `<ID> review-by:YYYY-MM-DD # <reason>`. A missing reason or date,
  or a date already passed, fails the gate; waivers are for findings with no
  fixed version, and the date forces a re-review. There are none at present.
- `//nolint` is allowed only as `//nolint:<linter> // <reason>` (nolintlint
  enforces both parts) on the single line concerned, for a case where the lint
  is wrong for that line (for example `gosec` G304 on a path that is a
  command-line argument by design). No file- or package-wide exclusion is
  added for production code, and no function is exempted from the CRAP or
  coverage gates.

**Native Allure results (R195-R196).** `features/` writes native Allure 2
results when `DECK_GODOG_ALLURE=<dir>` is set (feature, scenario and one step
per Gherkin step, with status, duration and attachments); `ci/suite.sh` sets it
for the `TestFeatures` run and every solo rerun into one
`<outdir>/allure-results/`, the unit tests are converted into the same
directory by `ci/junit2allure`, and `ci/allure-report.sh` builds the single
report with its history carried forward. The Allure smoke check and where the
report lives are described under "Reports" above.

## The pre-release security review (R194)

This is a process, not a gate, and nothing about a review is tracked in the
repository beyond this section.

- **When:** before a release tag is cut, the operator asks Claude Code for a
  security review of everything since the last reviewed tag.
- **How:** separate review agents cover the hook input (`deck _hook` stdin),
  tmux command construction and quoting, the filesystem and permissions under
  `DECK_HOME`, env and secret handling, the Jenkinsfile and the build
  agent's trust boundary, and dependencies. Each finding is adversarially
  verified before it is reported.
- **Output:** each confirmed finding goes to the maintainer's backlog, a
  short summary goes to Telegram, and the release's tag message or notes
  carry "security review: <range>, N findings, all resolved/filed".
- **Blocking:** a confirmed HIGH or CRITICAL finding blocks the release. Lower
  findings are filed and do not block.
- **Rejected alternatives:** the scheduled `claude-code-security-review` Action
  (it is PR-oriented and needs a model API key stored as a repo secret); a
  periodic ralphd security job (costlier than asking when a release is near);
  and a session cron (it fires only while a session is alive).

## Release

Run `deck/release` with **Build with Parameters**:

| parameter | meaning |
|---|---|
| `VERSION` | required, `vMAJOR.MINOR.PATCH` with an optional `-pre` suffix (`^v\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`); the tag must not exist yet |
| `CI_BUILD` | the `deck/ci` `main` build to release; empty means the last successful one. Its commit must be the tip of `main` |
| `DRY_RUN` | build and archive everything, but do not publish |

**Only the tip of `main` is released.** The candidate commit must be the tip of
`main` when the release checks it out; any other commit, an older one of `main`
included, is refused with `<sha> is not the tip of main`. The candidate file is
written on a CI agent, so it does not get to choose which commit of `main`
ships. After a push to `main`, wait for that commit's `deck/ci` build to end
green, then release it.

Stages (`Jenkinsfile.release`):

1. **Candidate** -- copies `ci-results/release-candidate.json` from
   `deck/ci/main` (build `CI_BUILD`, or the last stable one). A build without
   that file was not a fully green whole-suite build -- red, unstable, an
   `ONLY_STAGES` partial build or a docs-only push -- and the release stops there. Its commit must
   be a full 40-hex sha, or the stage fails.
2. **Checkout** -- checks out `main`, refuses a candidate commit that is not the
   tip of `origin/main`, and detaches at that commit. Everything after this runs
   that commit's own scripts and `ci/Dockerfile`.
3. **Version check** -- `gh api repos/n-orlov/deck/git/matching-refs/tags/$VERSION`
   lists the tags with that prefix and picks out the exact one: the tag must
   not exist, and a lookup that fails stops the release rather than passing
   it. `gh` reads the `github-n-orlov` token from `GH_TOKEN` in its own
   environment; no step expands it, so it is never in a URL or any command's
   arguments, and never in the `sh -x` trace Jenkins writes to the agent's
   raw build log (which is not masked). The repository's
   immutable-releases setting must be on (`gh api
   repos/n-orlov/deck/immutable-releases` answers `"enabled": true`); off, or
   no answer, stops the release, because `deck update` refuses a release that
   is not immutable by default.
4. **Build** -- `ci/run.sh ci/release-build.sh "$VERSION"` in the CI image
   builds the four archives (`deck_{linux,darwin}_{amd64,arm64}.tar.gz`,
   `CGO_ENABLED=0`, `-trimpath`, the version stamped into `main.version`) and
   `checksums.txt`, and smoke-checks that `deck --version` prints `deck
   <version> linux/amd64`. It tags the commit `VERSION` in the local
   checkout only (never pushed; removed again on exit) so that Go stamps
   `VERSION` into each binary's build info as its module version, and checks
   every binary with `go version -m`: `deck update` refuses a staged binary
   whose embedded version is not the release tag (SPEC.md, "Update staged
   version"), and without the tag Go would stamp a pseudo-version.
5. **Publish** (skipped on `DRY_RUN`) -- `gh release create "$VERSION" dist/*
   --repo n-orlov/deck --target <commit> --title "$VERSION" --generate-notes
   --draft` (plus `--prerelease` for a `-pre` version) creates the tag at that
   commit and a draft release with every asset uploaded; no tag is pushed from
   the agent. Only then is the draft published by its id (`PATCH
   releases/<id>` with `draft=false`, `make_latest` true for a stable version,
   false for a pre-release). Immutable releases freeze a release when it is
   published, so publishing a half-uploaded release would freeze it
   incomplete. The stage then reads the release back and fails unless it is
   published, `immutable` and carries exactly the files in `dist/`.

The release builds on its own Go cache volume, `deck-release-$BUILD_NUMBER`,
and runs its own CI image tag, `deck-ci:release-$BUILD_NUMBER`, so it never
uses the cache volume `deck/ci` shares across builds or the `deck-ci:local`
tag a concurrent build on the same daemon could move. The volume's name is
predictable, so the Build stage removes it by that exact name before the
image build (a volume left by a crashed build or pre-created by another job
goes; one that cannot be removed stops the release). `ci/jenkins-image.sh`
then builds the image named by `DECK_CI_IMAGE` and creates the volume, and
`ci/run.sh` runs that image on it. `post { always }` removes the volume and
the image tag, again by exact name. `deck/ci` sets no `DECK_CI_IMAGE` and
keeps `deck-ci:local`.

The build is named after the version, archives `dist/*`, and its summary
names the version, the commit, the `deck/ci` build and the release link. The
commit and the build URL come from the candidate file: the commit is kept only
once it has passed the full-sha check (a build that fails it has no such
summary). The URL is HTML-escaped there, and it is a link only when
`JENKINS_URL` starts with `https://` and the URL starts with `JENKINS_URL`
ending in exactly one `/` (added if it has none, so
`https://jenkins.example.evil/` does not pass for `https://jenkins.example`);
otherwise (including an unset `JENKINS_URL`) it is shown as plain text.

**Integrity check.** Releases carry no build attestation (GitHub's needs an
Actions OIDC token). `install.sh` and `deck update` verify the archive's
SHA-256 checksum against the release's `checksums.txt` and nothing else; a
mismatch aborts with nothing installed (SPEC.md, "Update download"). A
`DECK_UPDATE_URL` mirror serves both files, so its checksum catches corruption
only; a mirror has no release API, so `deck update` refuses it unless
`DECK_REQUIRE_IMMUTABLE=0` is set.

**Operator step -- protect the `v*` tags.** A published release's tag must
never move or disappear. The release job never applies this; the maintainer runs it once with an account
that administers the repository. It blocks deleting, force-moving or updating
any `v*` tag, with the repository admin role allowed to bypass:

```sh
gh api \
  --method POST \
  -H "Accept: application/vnd.github+json" \
  -H "X-GitHub-Api-Version: 2022-11-28" \
  repos/n-orlov/deck/rulesets \
  --input - <<'JSON'
{
  "name": "protect-release-tags",
  "target": "tag",
  "enforcement": "active",
  "conditions": {
    "ref_name": { "include": ["refs/tags/v*"], "exclude": [] }
  },
  "rules": [
    { "type": "deletion" },
    { "type": "non_fast_forward" },
    { "type": "update" }
  ],
  "bypass_actors": [
    { "actor_id": 5, "actor_type": "RepositoryRole", "bypass_mode": "always" }
  ]
}
JSON
```

`actor_id` 5 is the built-in repository admin role. Check the result with `gh api
repos/n-orlov/deck/rulesets`.
