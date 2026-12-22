# Phase 4zc: deck runs Qwen Code and Antigravity, and a session never gets stuck

Target release: v0.2.32. The operator cuts the release. This run does not tag, publish or trigger `deck/release`.

## What the operator gets

1. **Two new agent kinds.** `qwen` (Qwen Code) and `agy` (Antigravity CLI) can be created, watched, sent messages,
   read, killed and resumed like the kinds deck already has.
2. **An idle Claude session reads as idle**, also when it has background shells, and in every permission mode. Today
   such a row can stay `running` for hours, and `deck -ctl send` refuses it.
3. **A Codex session that died before its first prompt can be relaunched** with `r`. Today it is refused forever.
4. **A named Pi session starts.** Today deck passes `--name=<name>`, which Pi does not take.
5. **Five small security fixes**, and **the open flaky tests** fixed at their cause or closed with a finding.

## Evidence (read before the matching task; not a deliverable)

- `docs/spikes/qwen-code.md` and `docs/spikes/agy.md`: how each CLI launches, resumes, reports through hooks and
  draws, observed on the real logged-in CLIs.
- `docs/spikes/captures/{qwen,agy,claude}/`: real pane captures, a raw terminal stream and one hook payload per
  event kind for qwen and agy, and real Claude Code 2.1.352 panes.

**The spikes are the source of truth for the CLIs.** The real `qwen` and `agy` are not available to this run and
nothing here asks for them. Where a spike says "not tested", deck makes no claim. Where this PRD and a spike differ,
the PRD wins. Where a test needs a payload that was not captured (qwen's `SessionEnd` with reason `clear`, an unknown
notification type, an agy sub-agent id), it is derived from the captured one by changing only that field.

Code to follow, as of `f5c09a976a9`: `internal/agent` (`agent.go`, `copilot*.go` as the newest complete example,
`probe.go`), `internal/service` (`agent.go`, `resume.go`, `reconcile.go`), `internal/hookrecv`,
`cmd/deck/new_command.go`, `cmd/fake-copilot`, `internal/interactive/copilot_screen_test.go`, `features/`. Drift is
expected and is not a finding: find the current site and carry on.

## Requirements

Each requirement is a behaviour plus the test that fails without it. `SPEC.md` is updated in present tense in the
same commit as the behaviour. The two new agents get their own sections, §8.5 and §8.6.

### Session bugs

- **R483 (Claude's footer decides idle and running).** The Claude probe reads the mode footer, the line below the
  composer.
  - **Idle:** the footer starts with `⏵⏵` or `⏸`, names a mode that is on (`auto mode on`, `manual mode on`,
    `plan mode on`, `accept edits on`, `bypass permissions on`), and does not contain `esc to interrupt`. This holds
    with and without `(shift+tab to cycle)`, and with a background-shell count (`· 1 shell · ↓ to manage`).
  - **Running:** the footer contains `esc to interrupt`. The same words anywhere else, such as in the transcript or
    in a draft, are not evidence of running.
  - Existing verdicts for panes the current goldens cover do not change, except a golden whose only evidence of
    running is `esc to interrupt` outside the footer. Such a golden is replaced by a real capture.
  - *Tests:* the captures in `docs/spikes/captures/claude/` become probe goldens with their provenance, and each
    `idle-*` and `running-*` file gets that verdict. One more test has an idle pane whose transcript quotes
    `esc to interrupt`, and expects idle.
- **R484 (Claude's question and plan dialogs are waiting).** A pane showing the question dialog or the plan approval
  dialog probes as `waiting`, like the permission dialog.
  - *Tests:* `waiting-question`, `waiting-plan` and `waiting-permission` as goldens. A transcript that quotes a
    dialog's words above a live idle footer stays idle.
- **R485 (a stuck row recovers).** A Claude row that a probe put on `running`, whose pane then shows an idle footer
  with a background shell, becomes `idle` within the normal probe cadence, and `deck -ctl send` then delivers.
  - *Test:* a scenario with the fake Claude. The row is `running` with source `probe`, no hook fires afterwards, the pane
    then shows that footer, and the scenario asserts a probe-sourced `idle` and a delivered send.
- **R486 (Codex relaunches a row that has no conversation id).** `r` in the TUI and `deck -ctl resume` on a Codex
  row with no conversation id whose process has ended start a plain `codex` launch (the row's profile and `launch_args`, no `resume`),
  and the row goes to `starting`. This holds for a `stopped` row and for an `error` row (a Codex that crashed with a
  nonzero exit). Restarting a **live** Codex row that has no id yet (`R`) is refused as today. A row
  with an id resumes as today.
  - *Tests:* a unit test of the adapter's relaunch decision; a service test of the argv and the status; a scenario
    where the fake Codex exits before its first prompt, once with 0 and once with 1, and `r` brings the row back.
  - Closes GitHub #181.
- **R487 (Pi gets its name as two arguments).** Deck passes `--name` and the name as two argv elements, on launch and
  resume. A name that begins with `-` still arrives as the name.
  - *Tests:* the argv unit tests, and `cmd/fake-pi` refusing the attached `--name=<x>` form, so that every Pi
    scenario would fail on it. The refusal of name flags in `launch_args` is unchanged.

### Qwen Code (`qwen`)

- **R488 (launch, resume, profiles).** Kind `qwen`, executable `qwen`, profiles `safe`, `plan`, `edits`, `yolo`.
  - Launch is `qwen --session-id <uuid> --approval-mode <default|plan|auto-edit|yolo>`, then `launch_args`, then
    `-i <message>` when there is an initial message. The approval mode is always passed.
  - Resume is the same with `--resume <id>` in place of `--session-id <id>`.
  - A conversation with no transcript file was never saved, so its relaunch uses `--session-id` with the same id.
    When the transcript's location cannot be worked out, deck resumes. A row locked to its conversation follows the
    same rule, because the id stays the same.
  - `launch_args` that set the session, the resume target, the approval mode or the initial message
    (`--session-id`, `--resume`/`-r`, `--continue`/`-c`, `--approval-mode`, `--yolo`/`-y`,
    `--prompt-interactive`/`-i`, bare or with `=`) are refused with a deck-side error.
  - The kind declares no launch name, name observation or rename push.
  - *Tests:* argv per profile for launch and resume; the refused arguments; relaunch before and after the first
    prompt, as a unit test and as a scenario on the same conversation id.
- **R489 (transcript and `-ctl read`).** The transcript is
  `<root>/projects/<slug>/chats/<id>.jsonl`, with root `QWEN_RUNTIME_DIR`, else `QWEN_HOME`, else `~/.qwen`, resolved
  through the session's own environment layers. `deck -ctl read` returns the last assistant reply, without reasoning
  parts and without `system` lines.
  - *Tests:* each root; the slug; a missing file; a transcript with reasoning, tool calls and a system line after the
    reply.
- **R490 (hooks).** Deck writes one settings file under its own data directory and passes its path in
  `QWEN_CODE_SYSTEM_DEFAULTS_PATH`. The file holds deck's hooks and `general.enableAutoUpdate: false`, nothing else.
  - The hooks are `SessionStart`, `UserPromptSubmit`, `PermissionRequest`, `Notification`, `PostToolUse`, `Stop`,
    `StopFailure`, `SessionEnd`. Each prints nothing, exits 0 whatever happens, and has a 5-second timeout (the file
    is in milliseconds).
  - When the session's environment already sets that variable, or `/etc/qwen-code/system-defaults.json` exists, deck
    adds no file and leaves the variable exactly as it is (the user's value, or unset), so nobody's defaults are dropped. The launch succeeds with a non-fatal note, and the pane probe
    carries the status. The same happens when the file cannot be written. Without hooks deck cannot see `/clear`, so the
    row stays on its launch id, and the note says so.
  - *Tests:* the file's exact events and settings; each of the three fallbacks, with the pane's effective
    environment; nothing written under `~/.qwen` or
    `QWEN_HOME`.
- **R491 (hook status).**

  | event | effect on the row |
  |---|---|
  | `SessionStart` | idle |
  | `UserPromptSubmit` | running |
  | `PermissionRequest`, `Notification` with `permission_prompt` | waiting |
  | `PostToolUse` | a waiting row becomes running; any other row is unchanged |
  | `Notification` with `idle_prompt` or any other type | none (it also fires in the middle of a turn) |
  | `Stop` | idle |
  | `StopFailure` | error, with the payload's `error` as the reason; `error_details` is not stored as the reason. The next `UserPromptSubmit` ends it |
  | `SessionEnd` with reason `clear` | recorded, the row lives on |
  | `SessionEnd`, any other reason | stopped |

  After `/clear`, on a launch with hooks, the row follows the new `session_id`, as a Claude row does. A turn cancelled with Esc sends no
  `Stop`; the pane probe returns the row to idle once the hook verdict is stale, as for the other kinds.
  - *Tests:* one per table row, using the captured payloads; `idle_prompt` during a turn leaves the row running;
    scenarios for a full turn, a permission approved, `/clear`, and Esc.
- **R492 (pane probe).** Verdicts for the captures in `docs/spikes/captures/qwen/`: `idle*` is idle (also with a
  draft, and in all four modes), `running*` running, `waiting-*` waiting, `cancelled` idle, and
  `resume-missing` no verdict. `error` is idle too: its composer is live and takes a retry, deck never probes an
  `error` row, and `StopFailure` is what reports the failure. The composer stays on screen during a turn, so running is decided before idle. Words
  quoted in the transcript or the draft decide nothing.
  - *Tests:* every capture as a golden with provenance, and a quoted-words case for running and for waiting.

### Antigravity CLI (`agy`)

- **R493 (launch, resume, profiles).** Kind `agy`, executable `agy`, profiles `safe`, `plan`, `edits`, `yolo`.
  - agy mints the conversation id at the first prompt. Deck learns it from the first hook, as for Codex.
  - `safe`, `plan` and `edits` pass `--settings '{"agentMode":"","toolPermission":"request-review"}'`; `plan` adds
    `--mode plan` and `edits` adds `--mode accept-edits`. `yolo` passes `--dangerously-skip-permissions` instead.
    Then `launch_args`, then `-i <message>` when there is an initial message.
  - Resume adds `--conversation=<id>`. A row with no id relaunches plainly, by the same rule as R486. **A bad id opens
    an empty conversation without any error**, so when the transcript's location is known and the file is missing,
    deck does not pass the id: it launches plainly, with a non-fatal note that says the old conversation was not
    found. Once that launch has happened, the row no longer holds the old id, unless a hook has already given it the new
    one; the row has no id until a hook brings one. The new pane
    gets an empty `DECK_SESSION_CONVERSATION_ID`. When the location is not known, deck resumes.
  - Conversation lock and fresh-once stay unavailable for `agy`, as they are for Codex, because deck does not assign
    the id.
  - `launch_args` that set the conversation, the mode, the settings or the initial message (`--conversation`,
    `--continue`/`-c`, `--mode`, `--settings`, `--dangerously-skip-permissions`, `--prompt-interactive`/`-i`, bare or
    with `=`) are refused with a deck-side error.
  - Every launch sets `AGY_CLI_DISABLE_AUTO_UPDATE=1`, unless the session's environment already sets it.
  - The kind declares no launch name, name observation or rename push.
  - *Tests:* argv per profile for launch and resume; the refused arguments; relaunch with no id, with a good id,
    with a missing transcript (also when the new launch exits before its first prompt), including the launch
    environment.
- **R494 (transcript and `-ctl read`).** The transcript is
  `~/.gemini/antigravity-cli/brain/<id>/.system_generated/logs/transcript_full.jsonl`. `deck -ctl read` returns the
  last `PLANNER_RESPONSE` that has content. Text shown as the user's own is what is inside `<USER_REQUEST>`.
  - *Tests:* the path; a missing file; a transcript that ends in a tool-call response with no content.
- **R495 (hooks).** Deck writes `<deck-owned dir>/.agents/hooks.json` under its own data directory and passes
  `--add-dir <deck-owned dir>`. The hooks are `SessionStart`, `PreInvocation`, `PostToolUse` and `Stop`. Each prints
  exactly `{}`, exits 0 whatever happens, and has a 5-second timeout (this file is in seconds). `PreToolUse` is never
  registered. When the file cannot be written, the launch fails with an error that names the path, as for Pi's
  extension: without hooks deck could never learn the conversation.
  - *Tests:* the file's exact events; the hook's output when deck's binary is missing or fails; the fallback; nothing
    written under `~/.gemini`.
- **R496 (hook status).** `SessionStart` records the conversation id and changes no status. `PreInvocation` is
  running. `Stop` is idle. `PostToolUse` turns a waiting row to running and leaves any other row unchanged. A payload
  whose `conversationId` differs from its `rootConversationId` belongs to a sub-agent and changes nothing. After
  `/clear`, the next prompt's new id becomes the row's id. A resumed conversation sends no `SessionStart`, and its
  first `PreInvocation` works the same.
  - *Tests:* one per rule, using the captured payloads; a scenario for a full turn, for `/clear` and for a resume.
- **R497 (pane probe).** Verdicts for the captures in `docs/spikes/captures/agy/`: `idle*` is idle (also with a draft,
  where `? for shortcuts` is gone), `running*` running, `waiting-*` waiting (permission, question and folder trust),
  `cancelled` idle. The permission and question dialogs also say `esc to cancel`, so waiting is
  decided before running; the trust dialog does not say it. Words quoted in the
  transcript or the draft decide nothing.
  - *Tests:* every capture as a golden with provenance, and a quoted-words case for running and for waiting.
- **R498 (a waiting agy row shows as waiting).** No agy hook says that it is waiting, and the trust dialog comes before
  any hook. So the reconcile pass samples the pane of every `agy` row that is `starting` or `running`, whatever put it
  there, and **a `waiting` verdict is applied** even while a hook's `running` is fresh. No other probe verdict gets
  that treatment: `idle` and `running` follow today's rules. The row shows `waiting` within two reconcile passes of the
  dialog appearing, counting only passes that may capture (a scoped `-ctl wait` keeps its capture interval). It leaves `waiting` when the dialog is answered (by `PostToolUse`, or by the next probe) or
  cancelled. A capture never overrules a hook that is newer than the capture, including a repeated `running` hook that
  only moved `hook_at`. The adapter declares this as a capability; the other kinds do not, and behave as today.
  - *Tests:* store and service tests that `waiting` wins over an older fresh hook, that `idle` and `running` do not,
    that a running hook and a `Stop` arriving between the capture and the write both win, and that a kind without the
    capability is unchanged. Scenarios where the trust dialog and a permission dialog each turn the row `waiting` well
    inside `stale_after`, and an approval turns it `running`.

### Both new agents

- **R508 (the prompt fields are not stored).** `submitted_prompt` (qwen) and `lastUserInput` (agy) are removed from the
  stored hook event as `prompt` is today, for every event, also ignored and mismatched ones. Other fields are stored
  as they are for the existing kinds.
  - *Test:* a unique message sent to each agent appears in no prompt field of a stored event, and in no log line.

- **R499 (they are offered everywhere the others are).** Both kinds appear in the create dialog, `deck new --agent`,
  `deck -ctl new`, the config `agent` key and its messages, the availability check (a missing executable is reported
  as for the other kinds), and the agent lists in `README.md` and `INSTALL-AGENT.md`. An initial message, a multi-line
  `deck -ctl send`, delete with undo, and archive work as for Copilot. The existing choice to purge a transcript when
  deleting a session is offered too, and removes only the transcript file. `internal/tui` gets no code that names a kind.
  `install-skill` does not gain new targets in this phase.
  - Before `deck -ctl send` delivers to a `qwen` or `agy` row, it probes the pane once. A `waiting` verdict refuses the
    send as it does for a stored `waiting`, and no key is sent. The other kinds keep their stored-status check.
  - *Tests:* the existing availability and creation scenarios extended to both kinds; a multi-line send to each; a send
    refused while a row stored as `idle` shows a permission dialog.
- **R500 (interactive preview).** `stream.raw` of each agent, replayed through deck's grid, gives the screen a
  terminal shows at two points, at 80x24: after the turn and after the exit. After the turn, `qwen` is on the alternate
  screen with mouse reporting and `agy` is on the main screen (it leaves the alternate screen during startup). After
  the exit both are on the main screen with mouse reporting off.
  - *Test:* one per agent, in the form of `internal/interactive/copilot_screen_test.go`.
- **R501 (fakes that cannot drift).** `cmd/fake-qwen` and `cmd/fake-agy` play the launch rules, hooks, dialogs, errors
  and transcripts that the scenarios need, including qwen's refusal of a reused id, qwen's mid-turn `idle_prompt`,
  and agy's silent fresh start on a bad id. A drift check compares their panes with the captures and their payload
  keys with `hook-payloads.json`, in the form of `fake_agent_drift_copilot.feature`.

### Security

- **R502 (five small fixes).** One task each. Each closes its issue.
  1. **#154:** `Jenkinsfile.release` removes its cache volume by its exact name before the image build as well as
     after, and builds and runs an image tag of its own for each build, through `DECK_CI_IMAGE`. `deck/ci` keeps its
     tag. *Test:* `ci/repocheck`.
  2. **#153:** the release refuses a `RELEASE_SHA` that is not the tip of `main` at checkout, and says so.
     `CI_BUILD_URL` is escaped wherever it goes into HTML. *Test:* `ci/repocheck`.
  3. **#152:** an installed skill copy whose frontmatter differs from what deck wrote, ignoring the `metadata:` block,
     counts as modified. Neither auto-update nor a plain `install-skill` rewrites it. Copies installed by earlier
     releases and never edited are still updated. *Test:* an added key, a changed description, and an untouched copy
     from the previous release.
  4. **#151:** `install-skill --project`, and the auto-update of a project copy, refuse when any directory between the
     repository root and the file is a symlink, and write nothing. *Test:* a symlink at each level.
  5. **#150:** a new or renamed group name that holds a Unicode format character (category Cf) or invalid UTF-8 is
     refused. An existing group with such a name still loads, and can be renamed and deleted. *Test:* the three
     examples in the issue, and an existing bad name.

### Flaky tests

| Id | Test | Issue | What is known |
|----|------|-------|---------------|
| F1 | `internal/notify` `TestStartOfSeveralSlowScriptsNeverAccumulatesTheirWait` | #180 | a script still writes while the test's temp directory is removed |
| F2 | `cmd/deck` `TestHookWithHungIncomingAndDeathScriptsStaysInsideTheAgentBoundAtDefaultTimeout` | #179 | 4.513 s against a 4.5 s bound |
| F3 | `cmd/deck` `TestCopilotHookWithADeathStaysInsideItsInstalledBoundAtDefaultTimeout` | #168 | sibling of F2 |
| F4 | `preview.feature` "scrolling over the passive preview panel does nothing" | #149 | the scenario compares whole frames, and the preview's size row changes on its own under load |
| F5 | `codex_hooks.feature` "two Codex rows in one directory adopt their own ids and report a real approval" | #178 | the failure message was not kept |
| F6 | `kill_delete_undo.feature` "one u undoes a whole batch x killed" | #177 | the failing build predates `4997a63518d`, which fixed this scenario |
| F7 | `internal/tmux` `TestCapturePaneSeedAtomicRetriesWhileProbesDisagree` | #171 | closed without a cause in phase 4zb |
| F8 | `teardown_hooks.feature:31` "A runs the teardown hook once, and its own undo leaves the row stopped with no second run" | #164 | closed without a cause in phase 4zb |
| F9 | `cmd/deck` package timeout in `TestNewWaitAttributesRunningToIdleToTheDeliveredPrompt` | #175 | environmental in phase 4zb (disk sync stall) |
| F10 | `internal/tui` `TestPassiveFitStandsDownForAnAttachedClientAndReleasesItsPin` | #159 | environmental in phase 4zb (fork `EPERM`) |

- **R503 (the cause is found, then fixed, or the class is closed with a finding).** For each class, read the issue,
  its comments and the archived failure message if there is one, and use the stress recipes. Exactly one of these closes it:
  - **Product cause:** fix the product, and add a test that fails without the fix and makes the race deterministic
    (an injected delay, a held lock, a fake clock, a stubbed tmux).
  - **Test cause:** the test waits on, or measures, the product's own observable state instead of wall time or an
    assumed order. It still fails when the behaviour it names is absent. A bound that is a promise to the user, as in
    F2 and F3, keeps its value.
  - **Already fixed:** a commit after the failing build fixed it, and the stress recipe passes. The issue is closed,
    naming that commit.
  - **Environmental, or no cause found:** no commit. The issue gets a comment with the finding and stays open.

  A class closed by either of the last two branches is satisfied and is never a blocking ground. F7 to F10 were
  examined before: look only at failures newer than phase 4zb's comment. If there is none, that comment is the
  finding, and the class closes at once.
- **R504 (each fix is proven by stress).** A class closed by a fix passes its stress recipe from Standing rules on
  the pushed fix commit. The output goes to the run's artifacts, never into the repository.
- **R505 (a new flaky test is filed, not chased).** A flaky test outside the table that this run did not write or
  change gets one GitHub issue in `n-orlov/deck`, titled `Flaky test: <name>`, with the build and the failure message,
  unless an open issue names it. It is not a task and not a blocking ground. A flaky test this run wrote or changed is
  this run's defect.
- **R506 (closing issues).** The run closes an issue in scope (#149 to #154, #181 and the flake table) when a commit
  satisfies it (this run's, or an earlier one under "already fixed"), with a comment naming the commit and the covering
  test. The comment is the only record. Every other issue stays open.

### The sweep

- **R507 (CI is green at the final head).** The **protected tests** are the tests this run wrote or changed, and the
  classes closed by a commit of this run. A class closed as already fixed, environmental or without a cause is not
  one. The last two tasks, both `sweep: true`, run at one `origin/main` head and commit nothing:
  1. **Push build.** The full push build of that head is `SUCCESS`, and its flaky files name no
     protected test. When it fails **only on other** tests, they are filed by R505 and one more
     full build runs at the same sha. If that one also fails only on other tests, this step is satisfied.
  2. **Extended build.** Trigger **one** extended build, and judge it against the protected tests.
     - `SUCCESS` with `stability: 3/3 passed` and none of them failing or retried satisfies this step.
     - One of them failing or retried re-opens its task.
     - A failure that names **only other** tests is filed by R505, and **one** more extended build is triggered at the
       same sha. If that build again fails only on other tests, they are filed and this step **is satisfied**. There is
       no third build, and nobody is asked.
     - Both steps also read the record of retried stages (`docs/ci.md`). A protected test that failed in an attempt later
       retried on another node counts as failing.
     - Neither step counts a partial build: `ONLY_STAGES` is empty, and the merge and quality stages ran.
     - A build that never reached the gate (agent provisioning, an API 5xx) is not judged. Trigger another.

## Order and tasks

Pre-split at plan time, in this order, one task per bullet unless it says otherwise:

1. R483 with R484 and R485; R486; R487.
2. F1; F2 with F3; F4.
3. Qwen: R488; R489; R490 with R491 and its half of R508; R492; its half of R501, as early as its scenarios need it; R500.
4. Agy: R493; R494; R495 with R496 and its half of R508; R497; R498; its half of R501, as early as its scenarios need it; R500.
5. R499.
6. R502, five tasks.
7. F5; F6; F7 to F10 as one task.
8. The two sweep tasks, which depend on all the others.

Groups 1, 2, 6 and 7 are independent of everything but the sweep. Within an agent, later tasks depend on its launch
task. The two agents do not depend on each other, but both touch the same registration points, so they are worked one
after the other. A stuck task never holds up a task that does not need it.

**Cut-off.** When 8 hours of wall clock or 40 iterations remain and group 7 is not finished, its open classes are
marked `skipped`, each open issue gets a comment saying so, and the run goes to the sweep. That is never a blocking
ground. Nothing in groups 1 to 6 is skipped this way.

## Not in scope

GitHub #176, #157 and #158; signed releases and the release trust chain; Kiro; naming or renaming sessions inside qwen
or agy; new `install-skill` targets; what `-ctl send` does when the composer already holds a draft (it is the same for
every kind, and stays as it is); a hook command that fails at run time, which leaves a row as it leaves a Codex row today; scenarios that drive the real qwen or agy.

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
- **The spikes are the whole evidence about qwen and agy.** A guess about how the real CLI behaves in a case the
  spikes do not show is a residual note, never a blocking ground.
- **The stress recipes are the whole proof of determinism.** A failure under a load shape or repetition count they do
  not use is a residual note.
- A failure of a test that is not protected (R507), a class closed without a fix, and a class skipped by the cut-off are never
  blocking grounds.
- **The CI builds at the head prove the whole tiers.** A local whole-tier run is never required.

## Standing rules

- **Test recipes, verbatim:**
  - one package: `ci/run.sh go test -count=1 ./internal/<pkg>/` (or `./cmd/<cmd>/`, `./features/`)
  - one Go test, stressed: `ci/run.sh go test -race -count=50 -run '^<Name>$' ./<pkg>/`,
    four times, all passing
  - one Go test, loaded: `ci/run.sh sh -c 'go test -race -c -o /tmp/t ./<pkg>/ && for i in 1 2 3 4 5 6 7 8; do
    taskset -c 0 yes >/dev/null & done; taskset -c 0 /tmp/t -test.count=50 -test.run "^<Name>$"; s=$?;
    kill $(jobs -p); exit $s'`
    F2 and F3 check a wall-clock promise, so the loaded recipe is not used for them.
  - one scenario file: `DECK_GODOG_PATHS=<file>.feature ci/run.sh go test -count=1 ./features/ -run TestFeatures`
  - one scenario, stressed: the scenario-file recipe narrowed to the scenario by its line (`<file>.feature:<line>`)
    with `-count=10`, then again with `-race -count=10`.
  - lint: `ci/run.sh ci/lint.sh`
  - Always run from a shell with no `DECK_*` variable set (except `DECK_GODOG_PATHS` in the recipes above).
- **No task runs a whole tier locally**: not the full Go tier, `ci/suite.sh`, `ci/quality.sh` or `ci/stability.sh`.
  Every task runs the narrowest recipe that covers what it touched, plus `ci/run.sh ci/lint.sh` before every push.
- **Commits are made per task and pushed to `main`.** Title `<area>: <imperative summary> (task NNN, R###)`.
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

  A red build that names a protected test (R507) goes back to that task.
  A red build that names only other flaky tests is filed by R505. A build broken by a commit of this run is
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
- **Deck never writes an agent's own state.** Nothing under `~/.qwen`, `$QWEN_HOME`, `~/.gemini`, `~/.claude`, `~/.codex`
  or `~/.copilot` is created, edited or deleted by deck for these features, except a transcript the user chooses to purge (R499), and no trust or permission is granted on
  the user's behalf.
- **Hooks are observational.** No deck hook can approve, deny, change or delay an agent's action beyond its timeout.
- **Never touch the operator's live state:** `~/.local/share/deck/`, `~/.config/deck/`, `~/.local/state/deck/`, or any
  `tmux -L deck*` server. Tests use temporary homes and private sockets.
- **Docker is for the `ci/` scripts only.** No `docker prune`, no wildcard or label-filtered removal, and no signal
  sent by pattern.
- **No pane text and no secret** is written to a log line, an event, an issue or a golden file. The sanitised captures
  in `docs/spikes/captures/` are the exception and are used as they are.
- **No paperwork.** No report, findings or close-out file in the repository. Capture provenance is the one exception.

## Budget

400 iterations, 3 approaches, 72 h wall clock, 120-minute iteration cap. Peer plan review and peer verdict gate on.
Vigilant, router task selection, no reflect. Docker access for the sibling toolchain. Host networking (Jenkins is
tailnet-only).
