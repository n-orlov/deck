# Phase 4x — `deck [profile] -ctl`: a scripting surface for a profile's chats

## What the operator gets

1. `deck work -ctl new --agent claude "do X"` starts a new chat in profile `work`, delivers "do X" as its first
   prompt, prints the session's name and exits 0, with no TUI. `--wait --print` also blocks until that first turn
   ends and prints the reply.
2. The rest of a profile's chats can be driven the same way: `list`, `show`, `send`, `wait`, `read`, `resume`,
   `stop`, `rename`, `delete`. Each verb has human output by default, `--json` for scripts, and stable exit codes.
3. `deck [<profile>]` is unchanged as the quick-launch command, and `deck new --agent …` keeps working exactly as
   it does today.
4. SPEC.md no longer calls deck TUI-only. It describes `-ctl` as a supported scripting surface.

## Issues in scope

**#138** (read it in full). Where this PRD and the issue differ, this PRD wins. **Not in scope:** answering a
`waiting` prompt from ctl (auto-approval stays a non-goal), any network or remote control, a daemon, multi-profile
or aggregate views, a `-ctl attach` verb (only `new --attach`), the release trust chain issues (#105–#132), and the
open bugs #136 and #137.

Code to follow (symbols as of `c3e5df2000e`; drift is expected and is not a finding — if a reference has drifted,
find the current site and carry on): `cmd/deck/main.go` (`run`, `runEarlyVerb`, `runDetachedVerb`,
`resolveStartupProfile`), `cmd/deck/new_command.go` (`runNewCommand`, `parseNewCreateArgs`, `newCreateInput`,
`newAgentRegistry`), `internal/agent/agent.go` (`Caps`, `LaunchInput`, `TranscriptPaths`), the adapters
`internal/agent/{claude,codex,copilot,pi,shell}.go`, `internal/service` (create, resume, kill, delete/tombstone,
rename and the harness name push, reconcile and probe), `internal/store` (`events` table, the launch lease),
`internal/tmux/tmux.go` (`send-keys`, `capture-pane`), the fake agents under `cmd/fake-*`, and SPEC.md §1 (the
interaction model, R7, Non-goals), §3.4, §7, §8, §9, §11.1 and §13.

Facts checked on the operator's workstation on 2026-11-28 (re-check them; if a current CLI differs, follow the CLI
and say so in the commit message): `claude [options] [prompt]`, `codex [OPTIONS] [PROMPT]` and
`codex resume [SESSION_ID] [PROMPT]`, `copilot -i, --interactive <prompt>`, and `pi [options] [--] [messages...]`
all take an initial prompt while staying interactive.

## Design (binding)

- **Syntax.** `-ctl` follows the optional profile: `deck -ctl <verb> …` acts on the profile that
  `DECK_PROFILE` resolves to (else `default`), and `deck <profile> -ctl <verb> …` acts on `<profile>`. A profile
  name cannot start with `-`, so `-ctl` is never read as one. Profile validation is the existing single validator.
  An unknown profile is refused (exit 1, nothing created, never a prompt), whatever stdin is. `deck -ctl` with no
  verb, or an unknown verb, is exit 2 with a usage message. `deck -ctl help` and `deck -ctl <verb> --help` print
  usage and exit 0. Like `deck new`, ctl is answered without opening the TUI.
- **Addressing.** `<session>` is the session's exact name, or `#<id>` for the row id exactly as `list --json`
  reports it. Anything else that matches nothing is exit 3.
- **Output.** Human-readable lines by default. `--json` prints exactly one JSON document on stdout. Errors always
  go to stderr as `deck -ctl <verb>: <cause>`.
- **Exit codes**, the same for every verb: `0` ok · `1` failure (including an unknown profile or a missing agent
  executable) · `2` usage · `3` session not found · `4` refused by the session's state · `5` timeout · `6` `wait`
  (or a `--wait`) ended because the session is `waiting` · `7` the session stopped or errored while being waited
  on.
- **Message text.** For `new` and `send`: a single positional argument, or `-m <msg>`, or stdin when the argument
  is `-` or stdin is not a terminal and no message was given. Giving more than one source is exit 2. An empty
  message is exit 2 for `send`. For `new` it means no initial message (a plain detached create). A message over
  64 KiB is exit 2. Multi-line text is allowed.
- **Delivering an initial message.** Each adapter declares in `Caps` how it takes one: **argv** (claude, codex,
  copilot, pi, using the flags above) or **typed** (shell). With argv, the message goes on the launch command line
  for that launch only. With typed, deck waits for `idle` (shell: the pane is alive and promoted) and then types the
  message. **The initial message is never persisted** in `launch_args` or anywhere else on the row, and a later
  resume never sends it again.
- **Typing a message** (`send`, and the typed path of `new`): it is delivered with `send-keys -l`, wrapped in
  bracketed paste where the adapter declares support, followed by exactly one submit keystroke. Multi-line text
  needs bracketed paste; an adapter without it refuses multi-line with exit 4 and a message saying so.
- **`send` state rules** (these replace SPEC §11.1): accepted from `idle`. From `running` or `starting` it is
  refused (exit 4) unless `--wait`, which blocks until `idle` and then sends. **`waiting` is always refused** (exit
  4, or exit 6 if it arose during `--wait`). From `error` it is accepted (§7: a new prompt leaves `error`). From
  `stopped` it is refused (exit 4) unless `--resume`, which resumes the session through the normal resume path
  (launch lease included), waits for `idle` and then sends.
- **Waiting needs no TUI.** `wait`, `send --wait` and `new --wait` work when no TUI is running. They read the
  status from the store, and while they wait they run the same liveness reconcile and pane probe that the TUI runs,
  **scoped to the one session** and honouring `capture_min_interval`. This keeps probe-only sessions (shell, and
  the pre-first-prompt window of the others) from waiting forever. `--timeout <duration>` (Go duration syntax,
  default none) ends a wait with exit 5. "The turn ended" means the session reached `idle`. Reaching `waiting`
  ends the wait with 6, and reaching `stopped` or `error` ends it with 7.
- **`read`** prints the last assistant message of the session's conversation, taken from the agent's own
  transcript through the adapter (claude, codex, copilot, pi). `--pane [--lines N]` prints a capture of the pane
  instead (visible screen, or the last N lines of scrollback). A shell session always uses the pane. A session
  whose transcript cannot be located, or holds no assistant message yet, is exit 1 with the reason, never an empty
  success. `--json` gives `{"session","source":"transcript"|"pane","text"}`.
- **Lifecycle.** `resume`, `stop`, `rename` and `delete` call the same service paths as the TUI's `r`, `x`, rename
  (including the harness name push) and `dd`. `delete` tombstones the row exactly as `dd` does, and the tombstone
  is reaped by the existing sweeps. `delete` needs `--yes` when stdin is not a terminal (otherwise exit 2); on a
  terminal without `--yes` it asks `delete "<name>"? [y/N]`, and only `y` proceeds. Each verb respects the state
  rules the TUI already enforces, and a refusal is exit 4.
- **Audit.** Every ctl verb that changes something writes one `events` row of kind `ctl.<verb>` for its session
  and one audit-log line. A message is recorded as its byte length and the first 12 hex digits of its SHA-256,
  **never its text**. Read-only verbs (`list`, `show`, `wait`, `read`) write nothing. No schema change: `kind` and
  `payload` already carry this.
- **`deck new`** stays byte-for-byte as SPEC §3.4 describes it, implemented as an alias of `-ctl new`.

## Requirements

Each requirement is a behaviour plus the tests that prove it. Tests are Go tests and Gherkin scenarios against the
real binary with the fake agents (R8). Each fails on `c3e5df2000e`. Each task updates SPEC.md for the behaviour it
ships, in the same commit (R444).

### Part A — the surface

- **R430 (dispatch, profile resolution, usage).** The syntax and profile rules above: `deck -ctl`, `deck <p> -ctl`,
  `DECK_PROFILE`, unknown profile → 1 with nothing created (checked on a TTY and on a pipe), no verb or unknown verb
  → 2, help → 0, and `deck <p>` and `deck` still launch the TUI. Tests: `cmd/deck` table tests over argv, plus one
  scenario per bullet in `features/ctl_surface.feature`.
- **R431 (addressing, output, exit codes).** Name and `#<id>` addressing, `--json` producing a single valid JSON
  document, errors on stderr, and codes 0–7 as listed. Tests: a `cmd/deck` test per exit code, reached through a
  real verb (any verb that produces it), and a JSON-validity check on every verb's `--json` output in the
  per-verb scenarios.
- **R432 (`list`, `show`).** `list` prints one line per non-tombstoned session: name, agent, status, status source
  (`live`/`sampled`) and cwd. `list --json` prints an array whose objects carry `id`, `name`, `name_source`,
  `agent`, `status`, `status_source`, `cwd`, `permission`, `conversation_id` (null when there is none) and
  `created_at`. `show <session>` prints the same fields for one session, with `--json` giving one object. Tests: a
  scenario with three sessions of different kinds and states checking both forms, and a tombstoned row that is
  absent from both.

### Part B — new chats

- **R433 (adapter initial-message capability).** `Caps` declares argv or typed delivery for each adapter, and
  argv adapters build their launch argv with the message in the position or flag their CLI takes. The fake agents
  accept the same argument and treat it as the first prompt, firing the same hooks as a typed first prompt. Tests:
  argv golden tests per adapter (message with spaces, quotes, newlines and a leading `-`), and a test that a resume
  argv built for a row created with a message carries no message.
- **R434 (`new` with a message).** `-ctl new` takes `deck new`'s options plus a message, and creates and launches
  the session through the create service. It delivers the message (argv or typed), prints the name, and exits 0
  once the message is delivered. `--wait` blocks until the first turn ends (codes as in Design), `--wait --print`
  also prints the reply as `read` would, and `--attach` attaches to the session after delivery. Tests: one scenario
  per agent kind (claude, codex, copilot, pi, shell) showing that the fake agent received the message as its first
  prompt; `--wait --print` printing the fake's reply; a resume of that session not sending the message again; a
  stored row whose `launch_args` hold no message; and the 64 KiB limit.
- **R435 (`deck new` alias).** Every existing `deck new` test passes unchanged, and `deck new --agent K --name N`
  and `DECK_PROFILE=p deck -ctl new --agent K --name N` produce identical rows. Test: one scenario comparing the
  two.

### Part C — driving existing chats

- **R436 (`wait`).** The wait semantics above, including working with no TUI running. Tests: scenarios for idle →
  0, running → idle → 0, running → waiting → 6, running → stopped → 7, a timeout → 5; and a shell session reaching
  `idle` while no TUI runs, proving the scoped probe runs.
- **R437 (`send`).** The state rules above. Tests: one scenario per row of the rules — idle accepted; running
  refused; running with `--wait` sent after idle; waiting refused; error accepted; stopped refused; stopped with
  `--resume` resumed and sent. Plus: a multi-line message arriving as one bracketed paste with one submit; a
  multi-line message refused by an adapter without bracketed paste; and the stdin and `-m` sources.
- **R438 (`read`, transcript per adapter).** The last assistant message from each agent's transcript. Pre-split
  into five tasks: claude, codex, copilot, pi, and `--pane`/shell. Each fake agent writes its transcript in the
  real agent's format (several already do), and each adapter's parser has a fixture test against a transcript
  holding several turns, tool calls and a partial last line. Plus a scenario per kind through the binary, and exit
  1 when there is no transcript or no assistant message yet.
- **R439 (lifecycle).** `resume`, `stop`, `rename`, `delete` through the TUI's service paths. Tests: a scenario per
  verb, including `rename` reaching the harness through the existing name push for an adapter that supports it;
  `delete` without `--yes` on a pipe → 2; `delete --yes` leaving a tombstoned row that the next open reaps; and a
  state refusal → 4 (e.g. `resume` on a running session).
- **R440 (audit).** Each changing verb writes its `ctl.<verb>` event and audit line, recording the message length
  and hash but never the text. Read-only verbs write none. Test: one scenario that runs every verb and asserts the
  events rows and log lines, including a grep that the message text appears in neither the database nor the log.
- **R441 (a running TUI sees ctl's changes).** With a TUI open on the profile, `-ctl new`, `send`, `stop` and
  `rename` show up in its frame through its normal reconcile, with no restart. Test: one scenario with a TUI client
  and ctl run alongside it.

### Part D — spec and sweep

- **R444 (spec).** SPEC.md describes `-ctl` in present tense:
  - the opening interaction-model paragraph, R7 and Non-goals no longer say TUI-only, and no longer forbid a
    user-facing CLI or scripting surface;
  - "inbound remote control" stays a non-goal and is worded as network or remote control;
  - §3.4 states the `-ctl` syntax and the `deck new` alias;
  - §11.1 states the `send` rules;
  - a new `-ctl` section states the verbs, addressing, output, exit codes, message sources, delivery, waiting,
    `read` and audit exactly as built;
  - §8's adapter tables state each adapter's initial-message delivery.

  No sentence in SPEC.md contradicts the code. This work is done inside each task that changes behaviour, never in
  a separate docs-only task, except one opening task that rewrites §1 together with R430.
- **R445 (the sweep).** The last three tasks, in the order given in Standing rules, all at one `origin/main` head,
  each `sweep: true`, committing nothing.

Pre-split into tasks at plan time: R430+§1 spec; R431; R432; R433; R434; R435; R436; R437; R438 claude; R438 codex;
R438 copilot; R438 pi; R438 pane/shell; R439; R440; R441; then the three sweep tasks. Dependencies: R431 and R432
after R430; R434 after R433 and R431; R435 after R434; R436 after R431; R437 after R436; `--wait --print` in R434
needs R436 and one R438 parser, so R434 may land without `--print` and a follow-up commit in the R438 claude task
adds it; R439, R440 and R441 come after the verbs they exercise.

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
  - one package: `ci/run.sh go test -count=1 ./internal/<pkg>/` (or `./cmd/deck/`); add `-race` when the change
    touches concurrency
  - one scenario file: `DECK_GODOG_PATHS=<file>.feature ci/run.sh go test -count=1 ./features/ -run TestFeatures`
  - repeat a test N times: `-count=N` on the same recipe
  - lint: `ci/run.sh ci/lint.sh`; the gates: `ci/run.sh ci/quality.sh`
  - the whole suite: `ci/run.sh ci/suite.sh`, never run in parallel with another heavy command.
  - stability: `ci/stability.sh 3`, only in the sweep (through the extended build).
  - Always run from a shell with no `DECK_*` variable set (except `DECK_GODOG_PATHS` in the recipe above).
- **Only the final sweep runs a whole tier.** Every other task runs the narrowest recipe that covers what it
  touched, plus `ci/run.sh ci/lint.sh` before every push. New scenario files are run 10 times in a row with the
  one-scenario recipe before their task is done; the output goes to the run's artifacts, never into the repository.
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
  - `GET …/job/main/api/json?tree=builds[number,result,building,actions[lastBuiltRevision[SHA1]]]{0,10}`
    finds the build;
  - `GET …/job/main/<n>/api/json` polls its result;
  - `GET …/job/main/<n>/consoleText` reads its log.

  A build that is not `SUCCESS` is the next task, fixed at its root. If no build for the sha appears within 10
  minutes, trigger one with `POST …/job/main/build` (it uses the parameter defaults). A build that never reached
  the Suite stage (an agent provisioning failure, or an API 5xx) is not judged; trigger another.
- **A flake met on the way** (a test that fails in this run's builds and passes on a re-run): when it is in code
  this run touched, fix it at its cause in its own task. Otherwise record it in the run notes and file a GitHub
  issue for it (title, failing test, build number, log excerpt). It does not block this run unless the final sweep
  hits it.
- **The nightly runs at 03:17 UTC** on the same job. A nightly that lands during the run is evidence like any
  other build. Do not wait for one.
- **Waits.** A wait longer than about 85% of the iteration cap is spanned with `deferred`, never by sleeping past
  the cap. An extended build takes about 100 minutes.
- **The sweep's shape.** The last three tasks run in this order, all at the same `origin/main` head, and each is
  marked `sweep: true`:
  1. the whole `go test -p=1 -count=1 ./...` tier under `ci/run.sh`, then `go build ./...`, `go vet ./...` and
     `gofmt -l` on the tracked `.go` files;
  2. `ci/run.sh ci/suite.sh ci-results && ci/run.sh ci/quality.sh ci-results`;
  3. confirm that the push build at that head is `SUCCESS` and that its archived `ci-results/flaky-go.txt` and
     `ci-results/flaky-features.txt` are empty or absent
     (`GET …/job/main/<n>/artifact/ci-results/flaky-go.txt`). Then trigger **one** extended build with
     `POST …/job/main/buildWithParameters?EXTENDED=true`, poll it to its result, and require `SUCCESS` with
     `3/3 passed` in the Stability stage and empty flaky files. A build that never reached the Suite stage is not
     judged; trigger another. A Stability failure in a test this run added or touched is a defect to fix (then the
     sweep re-runs). One elsewhere is filed as an issue by the flake rule, and one more extended build is triggered;
     if that one also fails on it, petition.

  Sweep tasks commit nothing. **Nothing is committed after the sweep.** If `origin/main` moved past the swept sha,
  the sweep is stale and re-runs. A stale sweep is never process. Closing #138 is a comment naming the swept sha,
  written after the sweep, never a tracked file.
- **Escape hatch.** A requirement the run proves contradictory or impossible (for example, a real agent CLI that
  no longer accepts an interactive initial prompt) is petitioned with the evidence, never silently dropped. Review
  adjudicates the petition. A bound the run proves wrong is petitioned with measurements, never raised in a commit.
- **Engine defects to avoid by hand.** The engine cannot be patched by this run:
  - every requirement here names its finite cases, and so must the tasks;
  - do not signal COMPLETE while tasks are pending;
  - when an approach ends in review, read the findings before replanning;
  - after any cure pass, check `tasks.json` for a task that depends on itself and repair it by steer.

## Non-negotiables

- **No weakened test.** A test pinning behaviour this phase changes (SPEC's TUI-only wording, `deck new`'s parser
  if it moves) is rewritten in the same commit, naming the covering test it becomes. Nothing else about the suite
  is retired, skipped or wrapped in a retry.
- **No raised timeout, budget, worker count or per-test bound.** The 500 ms frame waits, the hook bounds, the
  75-process spawn budget and the stability run count of 3 stay as they are.
- **No new required contract field** in a hook or event payload deck receives from an agent. **No schema
  change.**
- **No gate loosened and no exception added** (`ci/quality.json` only ever tightens; the CRAP ceiling holds).
- **Existing behaviour is identical** except where a requirement names the change. In particular `deck`,
  `deck <profile>`, `deck new …`, `deck update`, `--profiles`, `--version` and `_hook` behave exactly as before.
- **No message text, pane text or secret** is written to a log line, an event or a golden file outside a test's
  own fixture.
- **No daemon and no listener.** Every ctl call is a short-lived process against the profile's `state.db` and tmux
  socket.

## Budget

500 iterations, 3 approaches, 48 h wall clock, 120-minute iteration cap. Peer plan review and peer verdict gate
on, vigilant, router task selection, Docker access for the sibling toolchain, host networking (Jenkins is
tailnet-only).
