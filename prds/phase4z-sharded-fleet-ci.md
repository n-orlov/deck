# Phase 4z — deck CI runs as small parallel shards across the phone fleet

## What the operator gets

1. A push build of `deck/ci` finishes in roughly the time of its slowest shard plus a short merge, not the sum of
   the stages. The suite fans out into small, self-contained stages that run at the same time on the postmarketOS
   phone agents (`pmos && docker`: echo, kilo, hotel, foxtrot, golf, november — two executors each), the way
   `ralphd/ci` already does. Baseline to beat, measured on `main` (builds 156, 159): a normal build ≈ 38 min with
   the Suite alone ≈ 36 min; a nightly ≈ 90 min (Suite ≈ 59 min under `-race`, Stability ≈ 30 min). `ralphd/ci`
   green builds run ≈ 11–13 min through ~40 parallel shards.
2. Nothing about what CI proves changes. The same tests run, the same retry-once/flaky policy applies, the same
   coverage and CRAP gates score the same merged unit+features profile, the same reports/badges/release-candidate
   and Telegram message come out. A red build still means a real defect.
3. A stage that fails on one phone and passes on another is retried once there and stays visible as retried; the
   build is green. A stage that fails on both is red.
4. Every node a build allocates leaves no workspace behind (deck-37), while the per-agent caches survive.

## Why (evidence, 2026-12-07, not a deliverable)

`deck/ci` is one sequential pipeline on one phone: CI image → Lint → Suite → Allure smoke → Quality → (nightly)
Stability. The Suite is `go test -p=1 -count=1 ./...` (37 test packages) plus `features/TestFeatures` (112 feature
files, 300+ scenarios) in one process on one agent. `ralphd/ci` proved the alternative on this same fleet: a
Prepare stage, then one parallel map of self-contained shard stages generated from a checked-in plan
(`ci/shard-plan.json`), each on its own `node()`, each stashing its results; a controller unstashes, merges JUnit
and coverage, and prints `N/M shards passed`; every node block retries once on another agent (`twoTries`) and
cleans its workspace; per-node IO slots keep latency-sensitive work off a shared host. This phase ports that
shape to deck's Go suite. The fleet's OP8 runners now carry `ci-docker`/`ci-heavy` tier labels and tolerate heavy
load (homelab-pi services/jenkins README, "Size and CI tier labels", 6 Dec 2026); the structural risk that remains
is intra-phone contention on the sub-second tmux/SQLite deadlines `features/` asserts, which R476 excludes.

The last three nightlies (builds 160–162) failed the Stability stage on contention-shaped scenario flakes
(`preview.feature:278` "--wait --json reports the turn's outcome", and the name-adoption scenario), one run of
three passing. The per-node exclusion (R476) and one-suite-per-phone Stability (R478) are the structural answer;
the sweep still has to be green, and a scenario that fails at root is cured at root, never by weakening it.

## Issues in scope

- **deck-37** (Village Hall): every deck Jenkins pipeline deletes its agent workspace in `post`, per node block,
  caches moved out of the workspace first. R477 is this task; close it with a comment naming the commit and the
  covering `ci/repocheck` node, not a tracked file.

Context, not scope: GH #35 (CI/CD design), `prds/phase4w-nightly-stability.md` (the flake classes and the
no-relaxed-bound rule), `prds/phase4d-backlog-sweep-and-ci.md` Tier 3. **Not in scope:** `deck/release`
(`Jenkinsfile.release`, stays on int21h-ws/amd64); building or publishing a CI image to a registry for
distribution (each node builds its own cached image, as the Stability nodes already do — but it PULLS through the
LAN mirror, R482); any change to the product's behaviour, the hook contract, the schema, or the quality
thresholds; curing the whole open-ended stability-flake domain (phase4w's territory) beyond what the sweep forces
at root.

**The hotel dependency mirror (homelab-pi `services/deps`, trial since 6 Dec 2026).** A pull-through cache runs
on hotel: `mirror.wisent-owl.ts.net` (zot, OCI image mirror) and `deps.wisent-owl.ts.net/go` (nginx cache of
proxy.golang.org). Docker Hub pulls on every CI worker ALREADY go through `mirror.wisent-owl.ts.net` via dockerd
`registry-mirrors` (fleet-wide Ansible config, including `FROM` in `docker build`) — deck inherits that for free,
no repo change. The Go module proxy and the trivy DB mirror are **not yet used by anything**; R482 wires deck's
CI to them. Both are tailnet-only and the trial may end, so every client setting falls back to the public source
on any error (GOPROXY's `|` separator, dockerd's own mirror fallback).

Code to follow (symbols as of `306f9b7921f`; drift is expected and is not a finding — find the current site and
carry on):

- `Jenkinsfile`: the `stages` block, `stabilityRun`, `post { always / success / cleanup }`, the badge/summary
  script, `copyArtifactPermission`.
- `ci/suite.sh`: the unit pass (`DECK_CI_GO_PACKAGES`, `gotestsum --rerun-fails=1`, `-cover -coverpkg=./...
  -args -test.gocoverdir=$unit_covdir`), `run_test_features` (`DECK_GODOG_PATHS`, `DECK_GODOG_ALLURE`,
  `GOCOVERDIR=$covdir`), the per-scenario rerun, `merge_junit`, step 3b (junit2allure), step 4
  (`go tool covdata textfmt`, `coverage_table`).
- `ci/run.sh` (sibling toolchain, `DECK_CI_IMAGE`, `DECK_CI_CACHE_VOLUME`, the `DECK_*` forwarding and tmux
  guard), `ci/jenkins-image.sh`, `ci/stability.sh` (`DECK_STABILITY_FIRST_RUN`), `ci/quality.sh`,
  `ci/jenkins-report.sh`, `ci/summary.sh`, `ci/junitflaky`, `ci/junit2allure`, `ci/covgate`, `ci/crapgate`.
- `ci/repocheck/jenkinsfile_test.go` (pins stage order, extended lane, quality gates, reports, release
  candidate), `ci/suitecheck/`, `ci/qualitycheck/`.
- `features/godog_test.go`: `godogPaths()` (comma-separated `DECK_GODOG_PATHS`, file or `file:line`),
  `defaultTags`. `docs/ci.md`, SPEC §13.2 ("CI runs the same thing").

## Requirements

### Part A — the suite runs as shards

- **R471 (the shard plan is data).** A stdlib-only Go tool `ci/shardplan` reads the merged JUnit of a full suite
  run (`ci-results/junit-merged/junit-go.xml`, `junit-features.xml`) and writes `ci/shard-plan.json`: a list of
  **unit shards** that partition every test package `go list ./...` names (including `features/` for its
  non-`TestFeatures` functions) exactly once, and a list of **features shards** that partition every
  `features/*.feature` file exactly once, each shard cut toward a target of recorded seconds (a flag, default
  ~240 s; the plan records each shard's id, kind, member packages/files, and weight). Output is deterministic for
  the same input. Tests, each failing at the parent:
  1. `ci/shardplan`'s own table tests: a fixture JUnit with known per-package and per-scenario times partitions
     into shards whose members are disjoint and complete, no shard exceeds the target by more than its largest
     single member, and re-running on the same input is byte-identical;
  2. a `ci/repocheck` test that fails if the checked-in `ci/shard-plan.json` omits or duplicates any package
     `go list ./...` currently names, or any `features/*.feature` file currently present — so growing the suite
     forces a regeneration rather than silently dropping coverage.

  Regeneration recipe (Standing rules): from a green build's archived `junit-merged`, or a local
  `ci/run.sh ci/suite.sh ci-results`. The plan is checked in; weights are weights, not a gate — a drifted weight
  is never a finding, only a missing/duplicated member is.
- **R472 (shard selection, whole-suite contract unchanged).** `ci/suite.sh` gains additive selection, and an
  unselected run is byte-for-byte today's behaviour:
  - `DECK_CI_GO_PACKAGES=none` skips the unit pass; a package list (the existing knob) narrows it;
  - `DECK_CI_FEATURES_PATHS=<comma-separated feature files>` narrows pass 2 through `DECK_GODOG_PATHS`;
    `DECK_CI_FEATURES_PATHS=none` skips pass 2; unset runs every file (today);
  - a run with a pass absent writes that pass's artifacts not at all, writes the passes it did run exactly as
    today (per-pass JUnit, `covdata-unit`/`covdata-features`, `allure-results`, flaky list), and skips the
    cross-pass merge steps that need the absent pass. The `DECK_*` scrub still runs; a leaked selector never
    reaches a child.

  Tests in `ci/suitecheck`, each failing at the parent: a unit-only shard produces `junit-go.xml` and
  `covdata-unit/` and no features artifacts; a features-only shard produces `junit-features.xml` and
  `covdata-features/` and no unit artifacts; a narrowed features run executes only the named files (the existing
  `DECK_GODOG_PATHS` proof); the whole-suite invocation's existing tests stay green; a seeded `DECK_*` leak is
  still scrubbed.
- **R473 (the merge is the union, and the gates read it).** A controller-side merge (a `ci/merge.sh` or a
  `ci/suite.sh` merge mode — the run's choice) takes N shard output directories and produces exactly the artifacts
  one whole-suite run produces today: `coverage-merged.out` from `go tool covdata textfmt -i=<every shard's
  covdata-unit and covdata-features dir>`; `junit-merged/` via `ci/junitflaky`; one `allure-results/` (features
  native + unit converted by `ci/junit2allure`); the `coverage-summary.txt` table; the concatenated flaky lists.
  `ci/quality.sh`'s coverage and CRAP gates run on this merged profile and no other. Tests, each failing at the
  parent:
  1. seed two complementary shard covdata fixtures (shard 1 covers package A, shard 2 covers package B): the
     merged profile covers both, and `ci/covgate` passes on it;
  2. drop shard 2's directory from the merge: package B reads 0% and `ci/covgate` fails naming it — a missing
     shard is never silently covered;
  3. the merged JUnit folds a test that failed in one shard and passed on its retry into one flaky-passing
     `<testcase>` (the existing `ci/junitflaky` contract), and the flaky lists concatenate without loss.

### Part B — the pipeline fans out

- **R474 (one parallel map, a fixed stage view).** The `Jenkinsfile` becomes `agent none`: a **Prepare** stage on
  one `pmos && docker` node (checkout, the nightly/`EXTENDED` decision, read `ci/shard-plan.json`, build its own
  CI image), then **one `parallel` map** whose branches are the plan's `unit-NN` and `features-NN` shards, `Lint`,
  `Allure smoke`, and (nightly only) the Stability runs (R478); then a **Merge + Quality** stage and the reports.
  Every shard stage is self-contained: its own `node('pmos && docker')`, `checkout scm`, `git clean -ffdxq`,
  `ci/jenkins-image.sh`, its `ci/run.sh ci/suite.sh` selection, and a `stash` of its results in `finally`. Every
  stage any build can run is declared in one fixed order, `stage()` its first step before it asks for a node; a
  stage outside this build's scope (extended off, `ONLY_STAGES`, Prepare failed) still appears with a body saying
  why it was skipped. An `ONLY_STAGES` parameter (comma/space separated shard ids, selections `unit`/`features`,
  lane ids, groups `gate`/`extended`) runs chosen stages alone. `ci/repocheck/jenkinsfile_test.go` is rewritten in
  the same commit to pin the new shape, naming the covering node. Tests (the rewritten `ci/repocheck` assertions,
  each failing at the parent): the fixed stage order; every plan shard declared; a skipped stage's body names its
  reason; `ONLY_STAGES` selection; no stage relies on another stage's node or workspace.
- **R475 (one retry on another phone).** Every `node()` block of the build runs at most twice (`twoTries`): the
  first try asks its own label; any failure of it (a failed script or test, its bound, a lost agent) runs it once
  more on `(<label>) && !"<failed node>"`, with a bounded wait (`RETRY_AGENT_MINUTES` = 20 on top of the block's
  own bound) that falls back to the plain label and then fails naming the stage and both labels; an abort passes
  through unretried; a first try that never got a node is not retried. A stage that passes only on its second try
  is recorded (stage, failed node, passed node, first error line) and listed in the CI summary and on the build
  page; the build stays green. Tests (`ci/repocheck`, each failing at the parent): every node block is wrapped by
  the retry helper; the second-try label excludes the failed node; the wait is bounded and falls back; the
  retried-stages record reaches the summary and the build page; an abort is not caught as a retryable failure.
- **R476 (per-node contention exclusion).** Ephemeral lockable resources, two slots per node
  (`deck-io-<node>-0`, `deck-io-<node>-1`), shared across builds and jobs alike. A **features shard** and each
  **Stability run** hold both slots of their node at once (exclusive: the sub-second tmux/SQLite deadlines never
  share a phone); a **unit shard**, **Lint** and **Allure smoke** hold one slot, so two unit shards may share a
  phone but a features shard never shares with anything. Tests (`ci/repocheck`, each failing at the parent): the
  slot count is two; the exclusive class (features, stability) takes both slots and the shared class takes one;
  the resources are per-node, never build-wide.
- **R477 (every node block cleans its workspace — deck-37).** Each `node()` block removes its job workspace and
  its `@tmp`/`@2` siblings when it ends, pass or fail or abort; a top-level `post` cleans the controller node. The
  per-agent caches are never removed: the `deck-go-cache-jenkins` Docker volume and `~/.cache/deck-allure` live
  outside the workspace and survive. A cleanup that cannot finish says so and never fails the build. Tests
  (`ci/repocheck`, each failing at the parent): every node block and the top-level post carry the cleanup; the
  deleted paths are the workspace and its siblings, never the cache volume or the allure cache.

### Part C — unchanged contracts, spec, sweep

- **R478 (Stability: three clean-state runs, distinct phones, at the head).** Nightly only: three repetitions
  (`ci/stability.sh 1`, `DECK_STABILITY_FIRST_RUN` 1/2/3, R145 clean-state semantics unchanged — each is a whole
  `-p=1` suite, never sharded), each on its own `pmos && docker` node holding both IO slots, started at the head
  of the parallel map with no dependency on the gate. Each checks out, builds its image, runs, and stashes
  `ci-results/stability/**` back; the Merge stage unstashes all three and the CI summary lists three verdicts and
  one `N/3 passed` line. Tests (`ci/repocheck`, each failing at the parent): three runs; each exclusive on its
  node; head placement; the `N/3` verdict from the unstashed logs; a run's failure marks the build red.
- **R479 (reports, badges, release candidate, Telegram — unchanged contract).** `post { always }` on the
  controller node builds the JUnit result, the Allure report (history carried from the branch's previous build
  via `copyArtifacts`), the CI summary and the README badges from the unstashed merged results, so a red build
  still has them. A fully green `main` build (`SUCCESS`, not unstable) writes and archives
  `ci-results/release-candidate.json` in `post { success }`. One Telegram message in `post { cleanup }`
  (`notifyTelegram`, homelab library) carries the final result; only a red main or red nightly makes a sound.
  `copyArtifactPermission('/deck/release,/deck/ci/*')` unchanged. Tests: the existing `ci/repocheck` assertions
  for the release candidate, the reports, the badges and the Telegram placement stay green, rewritten only where
  the shape moved (naming the covering node).
- **R482 (the fleet pulls through hotel's mirror).** deck's CI uses the LAN dependency cache (homelab-pi
  `services/deps`, on hotel) with a public fallback on any error:
  - **Go modules:** `ci/Dockerfile` sets `GOPROXY=https://deps.wisent-owl.ts.net/go|https://proxy.golang.org|direct`
    in BOTH the tools stage (before the `go install` of golangci-lint/govulncheck) and the final image, so every
    `go` download — the image's tool installs, the gotestsum fetch, the module cache — tries the hotel cache first
    and falls back to the public proxy on ANY error. The separator is `|`, not `,` (comma falls back only on
    404/410, which a tailnet-only mirror that is unreachable off-tailnet would not trigger). `GOSUMDB` is unchanged
    (sum.golang.org direct; the cache answers 404 on `/sumdb/`).
  - **Trivy DB:** the image sets `TRIVY_DB_REPOSITORY=mirror.wisent-owl.ts.net/ghcr/aquasecurity/trivy-db` so the
    quality gate's trivy (which inherits the process env) pulls its vulnerability DB through the LAN mirror,
    including the nightly fresh-DB rescan.
  - Docker Hub image pulls already go through `mirror.wisent-owl.ts.net` via dockerd `registry-mirrors`
    fleet-wide; no repo change for that.

  Tests (`ci/repocheck`, each failing at the parent): the Dockerfile sets `GOPROXY` with the hotel proxy first and
  a `|`-fallback to `proxy.golang.org` then `direct`, in both stages; it sets `TRIVY_DB_REPOSITORY` to the mirror's
  `trivy-db` path; a comma-only `GOPROXY` fallback (no `|`) fails the test.
- **R480 (spec and docs).** SPEC §13.2's "CI runs the same thing" paragraph and `docs/ci.md` state the sharded
  pipeline in present tense — the plan, the parallel gate, the per-node exclusion, the retry, the merge, the
  workspace cleanup, the hotel mirror usage (R482) — in the same commits as the behaviour they describe. No
  paragraph contradicts the live code. A `ci/repocheck`/`ci/qualitycheck` test that pins a doc number (the CRAP
  ceiling) keeps passing.
- **R481 (the sweep).** The last three tasks, in the order given in Standing rules, all at one `origin/main`
  head, each `sweep: true`, committing nothing.

Pre-split into tasks at plan time: R471 tool + plan + coverage test; R472 selection + suitecheck tests; R473 merge
+ union tests; R474 Jenkinsfile parallel map + fixed view + ONLY_STAGES + repocheck rewrite; R475 twoTries +
retried reporting; R476 IO slots; R477 workspace cleanup (deck-37); R478 Stability head + distinct phones; R479
reports/release-candidate/Telegram from merged results; R482 hotel mirror (GOPROXY in both Dockerfile stages +
trivy DB repository); then the three sweep tasks. R480 is done inside each task that changes behaviour. Order:
R471 → R472 → R473 before R474; R474 before R475/R476/R477/R478/R479; R482 any time before the sweep; the sweep
last.

## Materiality rubric

Reject only on substance:

- a requirement's behaviour is absent or wrong in the live code;
- a test the requirement names is missing, red, or asserts the opposite of the requirement;
- the spec contradicts the live code;
- a secret is exposed.

Everything else verifies, with the gap recorded as a residual note: wording, form, provenance, process, and
**any number or claim in prose outside the spec** (commit messages, notes, issue comments, run artifacts). Prose
outside the spec is never a blocking ground.

Working clauses: file the rule, not the example; read the direction of the evidence; a review after a cure pass
confirms the cure landed and does not re-audit the product; judge a hat or router by its contract, not its taste;
a stale sweep is never process.

## Standing rules

- **Test recipes, verbatim:**
  - one package: `ci/run.sh go test -count=1 ./internal/<pkg>/`
  - one scenario file: `DECK_GODOG_PATHS=<file>.feature ci/run.sh go test -count=1 ./features/ -run TestFeatures`
  - the CI tooling: `ci/run.sh go test -count=1 ./ci/repocheck/ ./ci/suitecheck/ ./ci/qualitycheck/`
  - lint: `ci/run.sh ci/lint.sh`; the gates: `ci/run.sh ci/quality.sh`
  - the whole suite: `ci/run.sh ci/suite.sh`, never run in parallel with another heavy command on the same host.
  - regenerate the plan: `ci/run.sh go run ./ci/shardplan -junit ci-results/junit-merged -target 240 -o ci/shard-plan.json`
    (from a green build's archived `junit-merged`, or a local full suite run).
  - Always run from a shell with no `DECK_*` variable set.
- **Only the final sweep runs a whole tier.** Every other task runs the narrowest recipe that covers what it
  touched, plus `ci/run.sh ci/lint.sh` before every push. No task runs the full suite or the extended matrix
  locally; the heavy tiers run in Jenkins.
- **Commits are made per task and pushed to `main`.** Title `<area>: <imperative summary> (task NNN, R###)`.
- **CI is Jenkins, not GitHub Actions.** There are no workflows. `docs/ci.md` describes the pipeline. A push to
  `main` builds the multibranch job `deck/ci` branch `main` through a webhook, with an hourly scan as backstop.
  Jenkins is tailnet-only, at `https://jenkins.wisent-owl.ts.net/`. The API credentials are in
  `/config/creds/jenkins.env` (`JENKINS_URL`, `JENKINS_USER`, `JENKINS_TOKEN`; `set -a; . /config/creds/jenkins.env;
  set +a`). `…` below is `$JENKINS_URL/job/deck/job/ci`. Use them only as curl basic auth
  (`-u "$JENKINS_USER:$JENKINS_TOKEN"`), and never print the file, the token or an auth header. Pass `curl -g`,
  because the `tree=` queries contain brackets. A build lists two `lastBuiltRevision` SHA1s: the homelab shared
  library's checkout and the repo's. A build is of a sha when either of them equals it.
- **After every push**, at the start of the next iteration and before picking a task, find the `deck/ci/main`
  build of that sha and poll it to its result:
  - `GET …/job/main/api/json?tree=builds[number,result,building,actions[lastBuiltRevision[SHA1]]]{0,10}` finds it;
  - `GET …/job/main/<n>/api/json` polls its result;
  - `GET …/job/main/<n>/consoleText` reads its log.

  A build that is not `SUCCESS` is the next task, fixed at its root. If no build for the sha appears within 10
  minutes, trigger one with `POST …/job/main/build` (parameter defaults). While the pipeline is being rewritten,
  a build that fails in Prepare or the gate for a reason the current task is about to fix is expected; a build
  that fails for a reason outside the task's scope is fixed at root before moving on.
- **Waits.** A wait longer than about 85% of the iteration cap is spanned with `deferred`, never by sleeping past
  the cap.
- **The sweep's shape.** The last three tasks run in this order, all at the same `origin/main` head, each marked
  `sweep: true`:
  1. the whole `go test -p=1 -count=1 ./...` tier under `ci/run.sh`, then `go build ./...`, `go vet ./...` and
     `gofmt -l` on the tracked `.go` files;
  2. `ci/run.sh ci/suite.sh ci-results && ci/run.sh ci/quality.sh ci-results`;
  3. confirm the push build at that head is `SUCCESS` and its archived `ci-results/flaky-go.txt` and
     `ci-results/flaky-features.txt` are empty or absent
     (`GET …/job/main/<n>/artifact/ci-results/flaky-go.txt`). Then trigger **one** extended build with
     `POST …/job/main/buildWithParameters?EXTENDED=true`, poll it to its result, and require `SUCCESS` with empty
     flaky files and `stability: 3/3 passed`. A build that never reached the gate (an agent provisioning failure,
     or an API 5xx) is not judged; trigger another.

  Sweep tasks commit nothing. **Nothing is committed after the sweep.** If `origin/main` moved past the swept sha,
  the sweep is stale and re-runs. A stale sweep is never process.
- **Escape hatch.** A requirement the run proves contradictory or impossible is petitioned (not silently dropped),
  with the evidence; review adjudicates the petition.
- **Engine defects to avoid by hand.** The engine cannot be patched by this run: every requirement names its
  finite cases, and so must the tasks; do not signal COMPLETE while tasks are pending; when an approach ends in
  review, read the findings before replanning; after any cure pass, check `tasks.json` for a task that depends on
  itself and repair it by steer.

## Non-negotiables

- **No weakened test.** A test pinning behaviour this phase changes (notably `ci/repocheck/jenkinsfile_test.go`)
  is rewritten in the same commit, naming the covering node it becomes. Nothing else about the suite is retired.
  No scenario assertion, deadline or budget is relaxed to make a shard or a phone pass.
- **No raised timeout, budget, worker count or per-test bound** in the product or its tests. Stage bounds in the
  Jenkinsfile are new infrastructure, set ≤ 30 min for a gate shard/lane (Prepare 30, Merge+Quality 30, Stability
  120, build ceiling 200); they bound the harness, never a test's own assertion.
- **No gate loosened and no exception added** (`ci/quality.json` only ever tightens; the coverage floors and the
  CRAP ceiling hold; the merged profile the gates read is the union of every shard, never a subset).
- **No new required contract field** in a hook or event payload deck receives. **No schema change.**
- **The product's behaviour is identical.** This phase changes CI infrastructure and the `ci/*` tooling only; no
  `internal/` or `cmd/` product behaviour changes except a test rewrite this phase names.
- **No secret** is written to a log line, an artifact, the plan, or a tracked file. The Jenkins token stays in
  `/config/creds/jenkins.env` and is never echoed.

## Budget

300 iterations, 3 approaches, 48 h wall clock, 120-minute iteration cap. Peer plan review and peer verdict gate
on, vigilant, reflect, router task selection, Docker access for the sibling toolchain (`--allow-docker`), host
networking (Jenkins is tailnet-only).