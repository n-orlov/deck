# Phase 4ze: a pane uses the same deck as you do

Target release: v0.2.34. The operator cuts the release. This run does not tag, publish or trigger `deck/release`.

## What the operator gets

1. **Deck inside a pane reads your config.** Today a `deck -ctl new` typed in a deck pane, and every hook, silently
   ignores `~/.config/deck/.../config.toml` and uses defaults, so a session can start with the wrong provider and
   account. (deck-63)
2. **A new tmux server starts clean.** Today a tmux server first started from a pane of another
   profile keeps that pane's variables for every later session. (deck-63)
3. **`deck help` prints help**, and a script is never shown a question it cannot answer. (deck-61)
4. **Four small security fixes.** (#222 to #225)

## Evidence (read before the matching task; not a deliverable)

Symbols are as of `fb19e9faf49`. Where one has moved, find it and carry on.

- **Why the config is missed.** Every pane carries `DECK_HOME`, the data root (`sessionContextEnv`,
  `internal/service/session_context.go`). On a normal install that is `~/.local/share/deck`. `resolvePaths`
  (`internal/config/config.go`) treats any `DECK_HOME` as an isolated root, so in a pane it looks for the config, the
  log and the update cache under `~/.local/share/deck`, where no `config.toml` exists. A missing file means defaults,
  with no message. State is right, because the data root is the same in both layouts.
- **Why tests did not see it.** Almost every scenario sets `DECK_HOME` to an isolated root, where both layouts agree.
  `scenarioRunsOnRealInstallXDGLayout` (`features/config_reload_test.go`) is the precedent for the real layout.
- **The server environment.** A tmux server keeps the environment of the process that started it. `Bootstrap`
  (`internal/tmux/tmux.go`) starts it with the whole environment of the calling deck. On the operator's machine the
  servers of two profiles hold a pane's `DECK_HOME`, `DECK_PROFILE`, `DECK_SESSION_*`, `DECK_LAUNCH_GENERATION`,
  variables from a third profile's `[env]`, and that pane's `CLAUDECODE` and `CLAUDE_CODE_*` variables.
- **tmux facts, checked on 3.6b.** `set-environment -gu NAME` exits 0 when the name is not set. `show-environment -gs`
  prints values shell-quoted, so a value that holds a newline can be read back; plain `show-environment -g` cannot
  tell such a value from two variables.

## Requirements

Each requirement is a behaviour and the test that fails without it. The task that changes a behaviour changes its
`SPEC.md` paragraph (and `README.md`, where it describes the behaviour) in the same commit.

The **pane variables** below are exactly these twelve: `DECK_HOME`, `DECK_PROFILE`, `DECK_LAUNCH_GENERATION`,
`DECK_SESSION_ID`, `DECK_SESSION_NAME`, `DECK_SESSION_SLUG`, `DECK_SESSION_CWD`, `DECK_SESSION_AGENT`,
`DECK_SESSION_GROUP`, `DECK_SESSION_PROFILE`, `DECK_SESSION_CONVERSATION_ID`, `DECK_SESSION_LAUNCH_KIND`.

### Deck inside a pane (deck-63)

- **R523 (the same paths inside a pane).** When `DECK_HOME`, after `filepath.Clean`, equals the data root deck would
  use with `DECK_HOME` unset (`$XDG_DATA_HOME/deck`, else `~/.local/share/deck`), deck resolves every path as if
  `DECK_HOME` were unset: config, data, log, update cache and lock, and the shared `themes/` directory, for the default
  and for a named profile. Any other `DECK_HOME` is an isolated root, exactly as today, and so is every `DECK_HOME`
  when the home directory is needed for the comparison and cannot be found. A user who sets `DECK_HOME` to that very
  directory by hand gets the normal layout too. SPEC §3.4, §4 and §13.1 say today that only an unset `DECK_HOME` does
  this, and change with the code. A pane keeps the variables it has today, with the same values, so a pane that is
  already open is right as soon as the binary it runs has been updated in place. *Tests:* a table test on the resolver:
  default and named profile; `XDG_*` set and unset; `DECK_HOME` equal, equal with a trailing slash, and different; no
  home directory. The existing path tests that forbid a home lookup when `DECK_HOME` is set change with it: they keep
  the paths they expect.
- **R524 (proof from inside a pane).** On the real-install layout, with a profile whose `config.toml` sets an `[env]`
  key and the top-level keys `pre_launch`, `event_hook`, `event_hook_default = true`, `event_hook_events = ["idle"]` and
  `adopt_harness_names = false`, and run by a process that has the environment of a
  live deck pane:
  1. `-ctl new` starts a session whose process has the `[env]` key and ran the `pre_launch`;
  2. `-ctl resume` of a stopped session does the same;
  3. a `Stop` hook that carries a usable `session_title`, for a live Claude session with a derived name, records idle,
     runs the event-hook command and leaves the name; with `adopt_harness_names = true` the same hook adopts the title;
  4. the audit lines of 1 to 3 are in the state directory's `log/deck.jsonl`, and no `deck.jsonl`, `config.toml` or
     `update-install.lock` appears in the data root.

  1, 2 and 4 run for the default and for a named profile; 3 for either. *Tests:* features or Go tests that run the real
  binary, one for each numbered line.
- **R525 (a broken config does not stop status).** Because of R523 a hook now reads the user's real config, which may be
  half-edited. When `config.toml` exists and cannot be read or parsed, `_hook` goes on with the defaults and the
  environment overrides: it still records the status, runs no event-hook script (its liveness pass included), adopts no
  name, whatever the session's own adoption setting is, and prints one line on stderr that names the file and quotes
  nothing from it. A hook that otherwise succeeds exits 0. A missing file stays normal and silent. Every other error of
  `_hook` keeps its exit code, a bad `DECK_CLOCK` included, and every other command treats a broken config as today.
  *Tests:* a hook run against an unparsable config, for a session with adoption switched on, records the status and
  exits 0, with no script run and no name adopted; the same config with a bad `DECK_CLOCK` fails as today.
- **R534 (event hooks started from a pane are safe).** Because of R523 the event-hook script now also runs from hooks in
  panes. Two rules that SPEC §10.1 already states must hold there:
  1. *A relative script path is never run.* When `notify.RelativeScript` is true for the loaded `event_hook`, no
     process is spawned, attached or detached, from a hook or from the TUI, because the path would name a file in the
     agent's directory. The config still loads, the health warning stays, and the status is recorded.
  2. *No session's env values reach the script.* When a hook in session A's pane records the death of session B and the
     script runs for B, the filter and the redaction cover the stored env values of both A and B, also where they share
     a key.

  *Tests:* an executable `./hook.sh` in the agent's directory is not run by an attached and by a detached dispatch; for
  the second rule, a secret in A's session env, and a copy of it under another name, reach neither the script of B's
  death nor its stored output.
- **R526 (a clean server environment).** This is about the environment of a tmux server that deck starts, and nothing
  else.
  - A deck that does **not** run in a deck pane starts the server with its own environment, minus the pane variables.
  - A deck that runs **in a deck pane** (`DECK_SESSION_ID` and `TMUX` are both set and not empty) starts it with the
    global environment of the tmux server that `TMUX` names, minus the pane variables. So nothing that the pane's
    profile, its `pre_launch` or its agent added reaches the new server. When that environment cannot be read, the
    launch is refused with one line that says so and prints no value; the pane's own environment is never used instead.
    A launch on a server that is already running does not read it.
  - On a server that is already running, a launch first removes the pane variables from its global environment.
    Nothing else is removed from a running server, and no running session is touched.
  - Two lookups fall back today to deck's own environment: `paneEnv` (`internal/service/agent.go`) when no server runs,
    and `resolveTranscriptKey` (`internal/service/resume.go`), which decides between resuming and relaunching, also when
    a running server lacks the key. After the session env and the config `[env]`, both answer from the environment the
    server has, or will get when the launch starts it; a key that is not there is absent. SPEC §9.1 changes with it. The
    same environment goes to every tmux command of the launch that could start the server, `new-session` included.
  - `DECK_TMUX_SOCKET` in a new server is always the launching deck's own, or absent when it has none, so that a hook in
    the new pane finds its own server. Every other `DECK_*` variable (`DECK_CLOCK`, the test controls) is inherited
    like an ordinary variable.

  *Tests,* against a private tmux server: a server started from a pane of another profile holds neither the pane
  variables, nor a key of that profile's `[env]`, nor a variable exported by its `pre_launch`, and does hold a variable
  of the first server's environment whose value has a newline, a quote and a `$`; an unreadable first server refuses the
  launch and starts no server; a running server with leftover pane variables loses them at the next launch and keeps an
  unrelated variable; two servers with different `DECK_TMUX_SOCKET` values, where a hook in the second finds the second;
  and, with `CLAUDE_CONFIG_DIR` set only in the calling pane, the resume of a Claude session without a transcript, which
  relaunches with the same id.

### Command line (deck-61)

- **R527 (`deck help`).** `deck help`, `deck --help` and `deck -h` print the top-level usage on stdout and exit 0. It
  names the forms `deck [<profile>]`, `-ctl` (and `-ctl help`), `new`, `update`, `help`, `--version`, `--profiles`
  and `--create-profile`. Like `--version` it is answered before the config is loaded and before tmux is
  looked for, and it creates nothing. A further argument is a usage error, exit 2, except that `deck help -ctl …` still
  means the profile named `help`, which is otherwise reached with `DECK_PROFILE=help deck`, as for `update` (SPEC §3.4).
  *Tests:* the three spellings on a machine state with no config and no tmux; the extra argument; the profile `help` by
  both ways.
- **R528 (no question without a terminal).** When the profile does not exist and stdin is not a terminal, the refusal
  has no question in it. It is one line that names the profile, the known profiles and the command
  `deck --create-profile <name>`, and it exits 1 and creates nothing, as today. This covers `deck <name>`,
  `DECK_PROFILE=<name> deck` and `deck new …`. On a terminal the question and its answer stay as they are, and `-ctl`
  keeps its message and exit code. `deck --create-profile <name>` creates the profile exactly as the answer `y` does,
  prints one line, opens no TUI, never asks and exits 0. For a profile that exists it says so, changes nothing and
  exits 0. An invalid name, a missing name or a further argument exits 2 and creates nothing. *Tests:* one for each
  sentence.

### Security

- **R529 (hook reasons carry no control characters, #222).** The values of `source`, `notification_type`,
  `error_type`, `reason` and `stopReason`, and qwen's `error` text, are cleaned as `tool_name` is (`cleanToolName`)
  where they become a row's status reason or an event's reason, and the same fields are cleaned in the stored event
  payload (as `withCleanToolName` does for `tool_name`). Deck still decides what an event means from the value as it
  came, so cleaning never turns an unknown value into a known one. A payload without control characters is stored as
  today. The last assistant message is not one of these values and keeps its line breaks. *Tests:* a marker escape
  sequence and a C1 control in each of these values, through the receiver, reach neither the stored reason nor the
  stored payload; for one of them, nor the drawn footer, detail view and event log; and a `SessionEnd` whose `reason` is
  `clear` with a control character in it is handled as today.
- **R530 (three smaller fixes, #223 to #225).**
  1. **agy folder trust is read only from its own dialog.** The probe's `folder trust` rule and `TrustDialog` for agy
     require, going up from the `↑/↓ Navigate` hint: the options, each on one line that starts `Yes, ` or `No, ` after
     the cursor mark; the paragraph that starts `Antigravity CLI requires permission`; the paragraph
     `Do you trust the contents of this project?`. The two paragraphs may be wrapped by a narrow pane. A pane without
     this block is judged as if the wording were not on it. *Tests:* the real capture still
     reads as folder trust with its two options; the agy permission capture with its header cut and the trust wording
     quoted above it gives the verdict it gives without the quoted wording and offers no option, and `-ctl answer` exits
     4 and sends no key.
  2. **The bundled skill says what trust unlocks.** The folder-trust paragraph of `internal/skill/deck/SKILL.md` says
     that trust lets the folder's own settings, hooks and MCP servers run, so for a repository the user did not write (a
     fresh clone, a download) the agent asks the user first; and it shows the `No, exit` answer beside the `Yes` one.
     *Test:* the skill's existing test names both.
  3. **The release summary links only to Jenkins.** `Jenkinsfile.release` makes `CI_BUILD_URL` a link only when
     `env.JENKINS_URL` starts with `https://` and `CI_BUILD_URL` starts with `env.JENKINS_URL`; otherwise it is escaped
     plain text. *Test:* a `ci/repocheck` test like `TestJenkinsfileReleaseEscapesBuildURL`, which is updated with it.

### Issues and CI

- **R531 (a new flaky test is filed, not chased).** A flaky test that this run did not write or change gets one GitHub
  issue in `n-orlov/deck`, titled `Flaky test: <name>`, with the build and the failure message, unless an open issue
  names it. It is not a task and not a blocking ground. A flaky test this run wrote or changed is this run's defect.
  So is a **regression**: an unchanged test that fails because of a commit of this run, which shows as a failure that
  repeats at this run's head and not at `fb19e9faf49`, or that the failure message ties to the change.
- **R532 (closing issues).** The run closes #222 to #225, each when a commit satisfies it, with a comment
  naming the commit and the covering test. The comment is the only record. Every other issue stays open.
- **R533 (CI is green at the final head).** The **protected tests** are the tests this run wrote or changed, and any
  test that shows a regression (R531). The last two tasks, both `sweep: true`, run at one `origin/main` head and commit
  nothing:
  1. **Push build.** The full push build of that head is `SUCCESS`, and its flaky files name no
     protected test. A protected test that failed or was retried re-opens its task, also when the build is `SUCCESS`.
     When the build fails **only on other** tests, they are filed by R531 and one more full build runs at the same sha.
     If that one also fails only on other tests, this step is satisfied.
  2. **Extended build.** Trigger **one** extended build, and judge it against the protected tests.
     - `SUCCESS` with `stability: 3/3 passed` and none of them failing or retried satisfies this step.
     - One of them failing or retried re-opens its task.
     - A failure that names **only other** tests is filed by R531, and **one** more extended build is triggered at the
       same sha. If that build again fails only on other tests, they are filed and this step **is satisfied**. There is
       no third build, and nobody is asked.
     - Both steps also read the record of retried stages (`docs/ci.md`). A protected test that failed in an attempt
       later retried on another node counts as failing.
     - Neither step counts a partial build: `ONLY_STAGES` is empty, and the merge and quality stages ran.
     - When the record does not name the test that failed in such an attempt, look in the build's console log. When that
       does not name it either, the build is inconclusive and is not judged.
     - A build that never reached the gate (agent provisioning, an API 5xx) is not judged either. Trigger another build
       for one that is not judged, at most three times for each step; then petition with the build numbers.

## Order and tasks

Pre-split at plan time, in this order, one task per bullet:

1. R523.
2. R525. It depends on 1.
3. R534. It depends on 1.
4. R526.
5. R524. It depends on 1 to 4.
6. R527.
7. R528. It depends on 6.
8. R529.
9. R530, three tasks.
10. The two sweep tasks, which depend on all the others.

A stuck task never holds up a task that does not need it.

## Not in scope

Moving a session to another profile (deck-60) and addressing one across profiles (deck-62); removing anything but the
pane variables from a tmux server that is already running; deleting stray files an older deck left in the data root;
rows already stored with control characters; a pane whose own `HOME` or `XDG_*` variables differ from those of the deck
that started it; a tmux server that goes away in the middle of a launch; what else
an event-hook script inherits from the agent's process (a `pre_launch` export, or an env value edited since the launch);
the `PATH` a launch records from its caller (SPEC §6.3); changing the names or values of the variables a pane gets; the
open `Flaky test:` issues; a database `VACUUM`; GitHub #158 and #176; signed releases and the release trust chain.

## Materiality rubric

Reject only on substance:

- a requirement's behaviour is absent or wrong in the live code;
- a test the requirement names is missing, red, or asserts the opposite of the requirement;
- the spec contradicts the live code;
- a secret is exposed.

Everything else verifies, with the gap recorded as a residual note: wording, form, provenance, process, and
**any number or claim in prose outside the spec** (commit messages, notes, issue comments, run artifacts). Prose
outside the spec is never a blocking ground.

Working clauses:

- File the rule, not the example.
- Read the direction of the evidence.
- A review after a cure pass confirms the cure landed and does not re-audit the product.
- Judge a hat or router by its contract, not its taste.
- A stale sweep is never process.
- **The pane variables, R529's values and R530's block are closed lists.** An addition to one is a residual note.
- **`docs/spikes/captures/agy/` is the whole evidence about agy's dialogs.** A guess about another wording is a residual
  note.
- **R524's numbered lines are the whole proof from inside a pane.** Another verb that resolves paths through the same
  function is a residual note.
- **The stress recipes are the whole proof of determinism.** A failure under a load shape or repetition count they do
  not use is a residual note.
- A failure of a test that is not protected (R533) is never a blocking ground. A regression (R531) is one.
- **The CI builds at the head prove the whole tiers.** A local whole-tier run is never required.

## Standing rules

- **Test recipes, verbatim:**
  - one package: `ci/run.sh go test -count=1 ./internal/<pkg>/` (or `./cmd/<cmd>/`, `./features/`)
  - one Go test, stressed: `ci/run.sh go test -race -count=50 -run '^<Name>$' ./<pkg>/`,
    four times, all passing
  - one Go test, loaded: `ci/run.sh sh -c 'go test -race -c -o /tmp/t ./<pkg>/ && for i in 1 2 3 4 5 6 7 8; do
    taskset -c 0 yes >/dev/null & done; taskset -c 0 /tmp/t -test.count=50 -test.run "^<Name>$"; s=$?;
    kill $(jobs -p); exit $s'`
  - one scenario file: `DECK_GODOG_PATHS=<file>.feature ci/run.sh go test -count=1 ./features/ -run TestFeatures`
  - one scenario, stressed: the scenario-file recipe narrowed to the scenario by its line (`<file>.feature:<line>`)
    with `-count=10`, then again with `-race -count=10`.
  - lint: `ci/run.sh ci/lint.sh`
  - Always run from a shell with no `DECK_*` variable set (except `DECK_GODOG_PATHS` in the recipes above).
- **No task runs a whole tier locally**: not the full Go tier, `ci/suite.sh`, `ci/quality.sh` or `ci/stability.sh`.
  Every task runs the narrowest recipe that covers what it touched, plus `ci/run.sh ci/lint.sh` before every push.
- **Commits are made per task and pushed to `main`**, except by the two sweep tasks. Title `<area>: <imperative summary>
  (task NNN, R###)`.
- **CI is Jenkins, not GitHub Actions.**
  - `docs/ci.md` describes the pipeline. A push to `main` builds the multibranch job `deck/ci` branch `main`
    through a webhook, with an hourly scan as backstop.
  - Jenkins is tailnet-only, at `https://jenkins.wisent-owl.ts.net/`. The API credentials are in
    `/config/creds/jenkins.env` (`JENKINS_URL`, `JENKINS_USER`, `JENKINS_TOKEN`); load them with
    `set -a; . /config/creds/jenkins.env; set +a`.
  - `…` below is `$JENKINS_URL/job/deck/job/ci`.
  - Use the credentials only as curl basic auth (`-u "$JENKINS_USER:$JENKINS_TOKEN"`). Never print the file, the
    token or an auth header.
  - Pass `curl -g`, because the `tree=` queries contain brackets.
  - A build lists two `lastBuiltRevision` SHA1s: the shared library's and the repo's. A build is of a sha when
    either of them equals it.
- **After every push**, at the start of the next iteration and before picking a task, find the `deck/ci/main`
  build of that sha and poll it to its result:
  - `GET …/job/main/api/json?tree=builds[number,result,building,actions[lastBuiltRevision[SHA1],parameters[name,value]]]{0,10}` finds it;
  - `GET …/job/main/<n>/api/json` polls its result.

  A red build that names a protected test (R533) goes back to that task.
  A red build that names only other flaky tests is filed by R531. A build broken by a commit of this run is
  the next task. If no build for the sha appears within 10 minutes, trigger one with
  `POST …/job/main/buildWithParameters?EXTENDED=false`.
- **Extended build:** `POST …/job/main/buildWithParameters?EXTENDED=true`. It takes about 90 minutes. The nightly
  runs at 03:17 UTC on the same job. A nightly that lands during the run is evidence like any other build. Do not
  wait for one.
- **GitHub issues:** use `gh` with `GITHUB_TOKEN` from `/config/creds/github.env`
  (`set -a; . /config/creds/github.env; set +a`). Never echo the token.
- **Waits.** A wait longer than about 85% of the iteration cap is spanned with `deferred`, never by sleeping past
  the cap.
- **Nothing is committed after the sweep.** If `origin/main` moved past the swept sha, the sweep is stale and re-runs.
- **Escape hatch.** A requirement the run proves contradictory or impossible is petitioned, with the evidence. A bound
  the run proves wrong is petitioned with measurements, never raised in a commit.
- **Engine defects to avoid by hand.**
  - Do not signal COMPLETE while tasks are pending.
  - When an approach ends in review, read the findings before replanning.
  - After any cure pass, check `tasks.json` for a task that depends on itself, and repair it by steer.
  - A question parked for the operator times out after 60 minutes. Nothing in this PRD asks the operator a
    question; a worker that cannot satisfy a criterion petitions instead.

## Non-negotiables

- **No weakened test.** A flaky test is never deleted, skipped, tagged out of the Stability run, given a retry, or
  narrowed. A test pinning behaviour this phase changes is rewritten in the same commit.
- **No raised timeout, budget, deadline, worker count or per-test bound.** This includes:
  - the frame waits;
  - the hook bounds;
  - the reconciler timing table;
  - the private-tmux listing deadline;
  - the `cmd/deck` package test timeout;
  - the stability run count of 3 and its all-must-pass rule;
  - the suite's one-retry rule.
- **No new required contract field** in a hook or event payload. **No schema change.**
- **No gate loosened** (`ci/quality.json` only tightens; the CRAP ceiling holds).
- **The existing kinds behave identically**, except where a requirement above names the change.
- **Deck never writes an agent's own state** (`~/.claude`, `~/.codex`, `~/.copilot`, `~/.qwen`, `~/.gemini`), and no
  trust or permission is granted on the user's behalf, except the option a caller names to `-ctl answer`. Two
  things stay as they are: deck's own skill copies are installed and updated, and a transcript the user chooses to purge
  is deleted.
- **Hooks are observational.** No deck hook can approve, deny, change or delay an agent's action beyond its timeout.
- **Never touch the operator's live state:** `~/.local/share/deck/`, `~/.config/deck/`, `~/.local/state/deck/`, or any
  tmux server named `deck` or `deck-<name>`. Tests use temporary homes and the private sockets that
  `ci/tmux-guard.sh` allows.
- **Docker is for the `ci/` scripts only.** No `docker prune`, no wildcard or label-filtered removal, and no signal
  sent by pattern.
- **No pane text and no secret** is written to a log line, an event, an issue or a golden file. The sanitised captures
  in `docs/spikes/captures/` are the exception and are used as they are.
- **No paperwork.** No report, findings or close-out file in the repository. Capture provenance is the one exception.

## Budget

120 iterations, 3 approaches, 24 h wall clock, 120-minute iteration cap. Peer plan review and peer verdict gate on.
Vigilant, router task selection, no reflect. Docker access for the sibling toolchain. Host networking (Jenkins is
tailnet-only).
