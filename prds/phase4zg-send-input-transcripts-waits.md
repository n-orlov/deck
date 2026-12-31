# Phase 4zg: sends that know the input line, transcripts that are found, tests that wait for the state

Target release: v0.2.36. The operator cuts the release. This run does not tag, publish or trigger `deck/release`.

## What the operator gets

1. **One crashed session no longer stops deck from watching all the others** on tmux 3.8, which Fedora ships since the
   end of December.
2. **Stopping or resuming a session never touches another one** whose name only starts the same.
3. **A conversation in a folder with a dot in its path is found again.** Today deck looks in the wrong place and says it is
   lost. (deck-74)
4. **`-ctl send` never lands in half-typed text**, and a script can tell typed text from the agent's own dimmed
   suggestion. (deck-72)
5. **A script can wait for the turn of the message it sent.** Today `wait` straight after `send` can return at once.
   (deck-73)
6. **An overtaken rename attempt can no longer press Enter** or drop what its successor typed. (deck-75)
7. **Four small security fixes** in how hook output and stored text are masked and drawn.
8. **Far fewer reruns in CI.** Tests wait for the state they need with one generous limit; only tests whose subject is
   time stay strict.

## Evidence (read before the matching task; not a deliverable)

Symbols are as of `2540716f317`. Where one has moved, find it and carry on.

- **tmux 3.8.** For a dead pane that `remain-on-exit failed` keeps, it prints an empty `#{pane_pid}`; older versions print the
  old number. Seen: `dead=1 pid=[] st=3`. `parsePaneFacts` (`internal/tmux/tmux.go`) then fails the whole `List`, so the
  reconcile pass ends for every session of the profile. The identity read in `internal/tmux/dispatch.go` parses
  the same field. CI's image has an older tmux and does not show it.
- **tmux targets.** `SetEnvironment`, `Exists`, `HasLivePane`, `Kill` and `AttachCommand` (`internal/tmux/tmux.go`) pass
  `-t deck_<slug>`. When no session has that name, tmux takes one that starts with it: `Kill` for `work` ended `work-2`.
  `SetSessionVariable` uses `=deck_<slug>`, which is exact.
- **Transcript folder.** `claudeTranscriptLookup` (`internal/agent/claude.go`) and `claudeNamePath`
  (`internal/agent/claude_name.go`) replace only `/` with `-`. Claude Code replaces every character outside
  `[A-Za-z0-9]`: `/home/u/.claude` is kept in `-home-u--claude`. Checked on 41 real project folders. `transcriptPath` in
  `cmd/fake-claude/main.go` copies deck's mistake, so no test sees it. `qwenTranscriptCandidates`
  (`internal/agent/qwen.go`) already does it right for Qwen, a working directory reached through a link included.
- **Input line.** `agent.ReadComposer` returns the typed lines of a composer without faint and bright-black text, for Claude,
  Codex and Copilot (`internal/agent/composer.go`, goldens in `internal/agent/testdata/composer/`). Pi, Qwen,
  Antigravity and shell have no such reader. The readers give `ok = false` for a composer in shell mode (`!`).
  Claude draws a suggestion as `ESC[39m❯<nbsp>ESC[2mtick 09:00ESC[0m` and typed text as `ESC[39m❯<nbsp>half a sentence`.
- **Sending.** `ctlSender` (`cmd/deck/ctl_send.go`) checks the state, then `Service.TypeMessage`
  (`internal/service/initial_message.go`) holds the pane, clears a rename command deck left there
  (`clearLeftover`, `internal/service/push_leftover.go`), and types.
- **The turn of a message.** `ctlWaiter` with `ownTurn` (`cmd/deck/ctl_new.go`) is how `new --wait` tells that the first turn
  began and ended: `FirstTurnProgress` and `FirstTurnVerdict` (`internal/store/turn_progress.go`) look at the session's *first*
  prompt event, and `replySettled` at the transcript's last reply. For a later message both would find an older turn.
- **Rename attempts.** `pushAttempt.run` (`internal/service/push_due.go`) checks `current` and then calls `sendSubmit`, whose
  `SetLeftCommand` (`internal/store/naming.go`) filters by session id only. An attempt that lost its claim can so
  send its Enter and wipe its successor's record. SPEC §8 "Pushing a rename" already promises otherwise.
- **Hook output.** `hookOutputTail` (`internal/tui/event_hook_health.go`) is drawn raw in the list and in the detail
  dialog. `internal/notify/notify.go` keeps the tail of the output with a margin as long as the longest value, then masks
  whole values, so the end of a value whose start was cut off stays. `internal/notify/redact.go` looks for the value as
  it is, not as JSON writes it.
- **Short waits in tests.** The hook steps in `features/` poll the store for 3 s, `clientScreenContains` waits 5 s,
  `reconcileIntervalPollDeadline` gives 500 ms on a plain build, and `clientExitsCleanly` 5 s. The agents are at
  times slower. `defaultWaitDeadline` (45 s, `features/pty_driver_test.go`) already is a shared limit for waits that set none.
  A wait that ends when the state is there costs a passing test nothing, however long its limit.

## Requirements

Each requirement is a behaviour and the test that fails without it. The task that changes a behaviour changes its
`SPEC.md` paragraph (and `README.md`, where it describes the behaviour) in the same commit.

### tmux

- **R569 (a dead pane without a process id, #245).** An empty `#{pane_pid}` is accepted when the pane is dead, and only then. `List`
  returns that pane with its exit status, the crashed row becomes `error` as on an older tmux, and the other sessions
  are watched as before. Nothing treats the missing number as a process. A dispatch to such a pane is refused as one to a dead
  pane. *Tests:* the parser and the identity read with the line tmux 3.8 prints, and an empty number for a live pane, which
  stays an error; a reconcile pass over one such pane and one live session, through a stand-in `tmux` that prints it, so that the
  test does not depend on the version installed.
- **R570 (exact tmux targets, #246).** The five functions of the evidence section name their session exactly. *Tests:* with a real
  tmux server that has `work-2` and not `work`: for `work`, `Exists` and `HasLivePane` are false, `Kill` leaves `work-2`
  alone, `SetEnvironment` writes nothing into it, and the attach command fails.

### Transcripts and renames

- **R553 (Claude's project folder, deck-74).** Deck derives the folder of a Claude conversation by replacing each character
  of the cleaned working directory outside `[A-Za-z0-9]` with `-`. When the working directory is reached through a link and
  that folder has no such transcript, deck also looks under the directory it resolves to. One function gives the
  candidates to the relaunch check, the transcript lookup and the name reading. A row with `CLAUDE_CONFIG_DIR` keeps
  today's rule for a relaunch. `cmd/fake-claude` writes to the same folder as Claude does. *Tests:* the
  lookup, the name reading and `r` on a stopped row for a directory with a `.`, a `_` and a space; a linked directory; a
  directory with none of these is unchanged.
- **R554 (an overtaken rename attempt changes nothing, deck-75).** An attempt sends its final Enter only while it still holds
  its claim, the claim has not run out, and the row still has the name revision it began with. The same condition holds for
  every store write that changes the kept command of a push: `SetLeftCommand`, and the writes in
  `internal/store/push.go` that begin, record and cancel a send. A write checks it in its own transaction. For the Enter
  it is the last check before the key; what happens between that check and tmux's call is accepted. A kept push, one at launch
  included (`keptLaunchName`), needs its claim, its hold on the pane and the revision. A launch name that has no claim
  (`typeLaunchName`) needs its hold, the revision and the launch it belongs to. The clearing before a message needs the hold
  alone. No schema
  change. *Tests:* sequences that fail at `2540716f317`: (1) a second rename arrives after the text is typed and before
  the Enter: no Enter is sent for the first name, and the second stays due; (2) an attempt's claim runs out, its successor
  types and does not submit, then the first attempt goes on, once to its end and once to a cancel: the successor's kept
  command is still recorded.

### `-ctl` and the input line

- **R555 (`show` tells what the input holds, deck-72).** `-ctl show` prints `input`, also with `--json`: `empty`, `typed` or
  `unknown`. It reads the live pane once through the agent's adapter and changes nothing. `-ctl list` does not have it.
  - `typed`: the composer holds text a person or a script typed, or is in shell mode (`!`).
  - `empty`: it holds nothing, or only what the agent draws there itself (a placeholder, a dimmed suggestion, also with
    the cursor on its first letter).
  - `unknown`: no live pane, a dialog, no composer on the screen, or an agent without a composer reader (Pi, Qwen,
    Antigravity, shell).

  A dialog counts only when it has the keyboard. A question that was answered and still stands above a live composer,
  and an answer or a draft that quotes a dialog's words, are no dialog. `DialogFocused` and the composer readers of Claude,
  Codex and Copilot judge the live region for this, as Claude's probe does; a real dialog is still found.
  *Tests:* the answered question of `TestClaudeMarkersCountOnlyInTheLiveRegion` reads `empty`; for each of the three
  agents, a dialog's words in the history above an empty composer read `empty`, the same words in a draft read `typed`, and a
  live dialog reads `unknown` (for Codex and Copilot, made from their goldens); a golden for each value for Claude, with both captures of the evidence section and the suggestion with an
  inverse first letter; `typed` and `empty` for Codex and Copilot from the goldens that exist; `unknown` for a stopped
  row and a shell.
- **R556 (`send` types into neither typed text nor a dialog, deck-72).** Both checks are made on one capture of the pane, while
  it is held, after deck's own leftover rename is cleared and straight before the message is typed.
  - *Dialog.* When `agent.DialogFocused` finds a dialog, nothing is typed, whatever status is stored, with the codes of
    a stored `waiting`: exit 4, or exit 6 after a wait. This holds for each agent that has that detector, and no option
    skips it. Qwen and Antigravity keep their probe.
  - *A leftover rename.* A dialog on the pane is answered with the dialog's codes at once, also when a kept command is
    hidden under it. A leftover that deck cannot clear safely stays exit 4 with `unsent rename command`, as today: neither
    `--wait` nor `--ignore-input` changes that.
  - *Typed text.* When the input is `typed`, nothing is typed and `send` is exit 4 with `input line` in the cause.
    With `--wait` it waits until the input is no longer `typed`. It lets the pane go between two looks, and at each look
    reads the row again: a row that has become running, waiting, stopped or `error` is treated as `--wait` treats it. A row that
    was `error` when the send began, and still is by the same verdict, stays sendable. One `--timeout` covers it all: exit
    5, and the message says that the input held text.
    When typed text has gone, the same capture is probed before the message is typed: a pane that shows the agent working
    counts as a running row, also when its prompt hook has not arrived.
  - `--ignore-input` skips the check for typed text and nothing else. `empty` and `unknown` send as today.

  *Tests:* typed text with and without `--wait`, cleared during the wait, submitted by the user during the wait (also
  with a prompt hook that comes late), on an
  `error` row, the timeout; a suggestion; `--ignore-input`; a dialog on an `idle` row for Claude, also with
  `--ignore-input`.
- **R557 (`read --pane --ansi`, deck-72).** `--ansi` keeps the colour and style (SGR) sequences of the pane's text, and no
  other escape sequence. Without it the output is unchanged. `--ansi` without a pane read is exit 2. *Tests:* a dimmed
  text with and without the option, `--json`, and the refusal.
- **R558 (`send --wait-turn`, deck-73).** After the message is typed, `send --wait-turn` waits until the turn of that message
  has begun and ended, and ends with `wait`'s exit codes: idle 0, waiting 6, stopped or error 7, timeout 5.
  - The turn is judged by the rules `new --wait` has for the first turn (SPEC §3.4), the pane probe's part and the
    transcript's reply for a missed hook included. The boundary is another: where those rules say the session's
    start or first prompt, here it is **the submission**: the last event number and the clock, read while the pane is held, after
    every wait and straight before the message is typed.
  - Nothing from before the submission is evidence: not the stop of the turn that `--wait` waited for, not the status or the
    `error` the row had, not a reply that the transcript held then.
  - A `waiting` or `error` verdict that is sampled after the submission ends the wait, whether or not it has an event.
    So does a session that is stopped, gone or launched again after it. One exception: when the pane showed an error at the
    submission, the same error counts only after a sign of the new turn or after a sample without it. A failure hook
    counts at once.
  - From the submission on, the wait samples the live pane every `capture_min_interval`, whatever status is stored and
    however fresh it is, and looks for a new reply also while the row says running or `error`. The turn has ended after a
    working and then an idle sample, or after a new reply and then an idle sample.
  - A new reply is an assistant record that the transcript did not hold at the submission, also when its text equals the
    reply before it. Other new records (a user prompt, a title) are none.
  - These samples also ask `agent.DialogFocused`: a dialog that has the keyboard is `waiting`, which is how a Pi dialog is
    seen. The ordinary probe does not change.
  - The promise is for a session to which nobody else submits before the turn ends. What a second message in between
    does to the wait is not defined. The help text and SPEC say so.
  - `--timeout` is one budget for the wait before the message and the wait for the turn. Its message says whether the
    message was sent.
  - `<name>: sent` is printed when the message is sent. With `--json` the one object is printed at the end, with the
    added key `outcome`.
  - A shell session has no turns: exit 4, nothing typed.
  - A message that starts no turn (`/clear`) gives no evidence, so the wait lasts until `--timeout`. The help text says so.

  `send` without the option, `wait` and `new --wait` are unchanged. *Tests:* the turn begins late (an idle row right
  after the send does not end the wait); each outcome, `waiting` also from the pane alone; a stop of the turn before, with
  `--wait`; a short turn whose stop hook is missed, on a row
  that says running and on one that said `error`; an old error still on the screen; a reply with
  the same text as the one before; a Pi dialog; a turn that ends before the audit record is written; the timeout before and
  after the send; the shell.
- **R559 (the bundled skill).** `internal/skill/deck/SKILL.md` tells an agent to follow up with `send --wait-turn` as a
  background job, that `send` and then `wait` can end too early, that `idle` does not mean the input line is empty,
  and that text after the prompt sign may be the agent's own suggestion (`input` in `show --json` tells). The list of
  options is brought up to date. *Test:* the skill names no option that the verb does not accept.

### Security

- **R560 (hook output and stored text are drawn as text, #247, #249).** These are drawn through `agent.DisplayText`: event-hook output in the
  list and in the detail dialog; in the detail view the working directory and the crash tail; the crash tail in the
  preview; the session name in the question about a lost conversation; the footer note. A colour that deck itself
  adds stays. Stored text is unchanged. *Tests:* at each of these places, an OSC 52 sequence, a clear-screen sequence and
  U+202E.
- **R561 (a masked value stays masked, #248).** In the output of an event hook:
  1. when the start of the output was dropped, no part of a value that was cut at that place is kept;
  2. a value is also masked in the form JSON gives it inside a string (`\n`, `\"`, `\\`, `\uXXXX`), and a value of more than
     one line also line by line, with LF or CRLF and with an indent. A line is masked on its own when it has 8 or more
     bytes without its indent. A whole value is masked at every length, as SPEC §10.1 says.

  *Tests:* a value cut at each of its bytes; a multi-line value as JSON, with CRLF and indented; a line of 7 bytes is
  not masked on its own; a value of one byte still is.

### Tests that wait for the state

- **R562 (the waiting rule).** A test that waits for a state to appear (an event stored, a status written, text on
  or gone from a screen, a client's exit) polls for it and gives up only at one shared limit,
  `defaultWaitDeadline`. It passes as soon as the state is there. A test is strict about time only when time is its
  subject. SPEC §13 states this rule. The run applies it to these waits, on plain and `-race` builds alike:
  1. the steps that wait for a hook event or a stored status in `status_claude_hooks_test.go`, `status_recovery_test.go`,
     `codex_hooks_test.go`, `status_copilot_hooks_test.go`, `status_probe_test.go`, `stale_hook_binding_test.go`,
     `profile_hook_isolation_test.go` and `agent_steps_test.go`, `databaseSessionStatus` in `assertions_test.go`, and
     `databaseSessionTerminalFieldsWithinReconcileInterval` in `terminal_repair_field_route_test.go`;
  2. `clientScreenContains` and the other screen waits of `assertions_test.go`, and the row waits of `codex_hooks_test.go`
     and `status_probe_test.go`;
  3. `reconcileIntervalPollDeadline`. The words "within one configured reconcile interval" in a feature file then name the
     pass that is awaited, not a stopwatch. That a pass is scheduled each interval is pinned by a Go test with a controlled
     clock; the run adds one if there is none;
  4. `clientExitsCleanly`.

  A step that asserts that something does **not** happen keeps its window. A test that proves that a wait fails shortens
  the limit for itself, as `TestWaitForFrameAppliesADefaultDeadlineWhenTheCallersContextHasNone` does. A test of a
  helper that pinned the old number is rewritten. The strict limits named in the non-negotiables do not change.
  *Tests:* one Go test for each of the four groups: a state that comes after 6 s passes, and one that never comes fails
  with the pane or the frame in the message.
- **R563 (thirteen flaky tests with a known cause).** They are fixed by R562 or by the cause that is named here:
  - hook or status not stored in time: #178, #184, #218, #235, #243, #244;
  - text not drawn in time: #233, #234, #238, #240;
  - the group picker, #221 and #226: `clientCyclesCreateModalGroupTo` (`features/create_new_group_test.go`) sleeps 40 ms after a
    key and can press once too often. It waits for the row to change after each key, with the shared limit for the
    whole move. (`3ad0963b8a0` tried this with a short limit for each key and was reverted in `d0752876646`.)
  - the exit, #236: the coverage build writes its counters after deck has finished; R562 covers it.

  *Tests:* each of these scenarios passes its stress recipe.
- **R564 (four flaky tests without a known cause, one task each).** The run finds the cause first, and says in the commit
  message whether deck or the test was wrong. A fault of deck is fixed in deck.
  - #219: after Esc on a dialog, the row of a Qwen session stays `waiting` by the pane probe. Is it only late, or never
    sampled again?
  - #220: `new` for a shell that ends at once reports the message as typed (exit 0, not 7). A pane that has ended when
    the message is typed must be exit 7.
  - #241: `TestStoppedTransitionIsJudgedOnCommitNotObservation` fails on a loaded machine (its issue has a recipe). It may order
    its events or scale its own times; the product's bound stays.
  - #242: `TestSeedCaptureOptionsWithHistoryClampsToAvailableHistory` finds 44 lines of history after `clear`, not 0.

  Each gets one attempt with a code change. When the cause is not found, or the change fails its stress recipe, the
  change is reverted, the finding goes on the issue, the issue stays open, and the task **is satisfied**.
  A fixed one that fails again in a sweep build did not succeed either: its issue stays open with a comment, the change stays,
  and its task is not opened again.
  *Tests:* the named test, stressed.
- **R565 (the quiet ones).** These issues have had no recorded failure since the test files moved to memory on 22 December 2026:
  #149, #159, #164, #168, #171, #175, #179, #182, #183, #185, #186, #187, #188, #189, #190, #191, #193, #194, #195, #197, #199, #200, #202,
  #204, #205, #206, #207, #208, #210, #211. After R562 and R563 have landed, the run triggers one extended build
  and reads its flaky lists and its record of retried stages, as R568 says, and those of every later build of the run.
  - An issue whose test did not fail and needed no rerun in them, the two sweep builds included, is closed with a comment that names
    the builds and says that it is reopened if the test fails again.
  - An issue whose test may have failed in an attempt that names no test stays open.
  - A test that failed before the sweep gets one attempt by R562's rule, as R564 describes. One that fails in a sweep build,
    fixed before or not, keeps its issue open with a comment, and is no task and not protected.

### Issues and CI

- **R566 (a new flaky test is filed, not chased).** A flaky test that is not protected (R568) gets one GitHub
  issue in `n-orlov/deck`, titled `Flaky test: <name>`, with the build and the failure message, unless an open issue
  names it. It is not a task and not a blocking ground. A **regression** is this run's defect: an unchanged test that fails
  because of a commit of this run, which shows as a failure that repeats at this run's head and not at `2540716f317`,
  or that the failure message ties to the change.
- **R567 (closing issues).** The run closes the issues of R560, R561, R563, R564, R569 and R570 that it fixed, with a comment naming the
  commit and the covering test. The flaky issues
  are closed last, after both steps of R568. The comment is the only record. Every other issue stays open.
- **R568 (CI is green at the final head).** The **protected tests** are the tests this run wrote, the tests whose own
  scenario or test function differs between `2540716f317` and the final head, those of R563, and any test that shows a regression.
  A test that only uses a changed shared helper is not protected, nor is one of R564 or R565, unless it shows a regression. The last two tasks, both
  `sweep: true`, run at one `origin/main` head and commit nothing:
  1. **Push build.** The full push build of that head is `SUCCESS`, and its flaky files name no
     protected test. A protected test that failed or was retried re-opens its task, also when the build is `SUCCESS`.
     When the build fails **only on other** tests, they are filed by R566 and one more full build runs at the same sha.
     If that one also fails only on other tests, this step is satisfied.
  2. **Extended build.** Trigger **one** extended build, and judge it against the protected tests.
     - `SUCCESS` with `stability: 3/3 passed` and none of them failing or retried satisfies this step.
     - One of them failing or retried re-opens its task.
     - A failure that names **only other** tests is filed by R566, and **one** more extended build is triggered at the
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

1. R569.
2. R570.
3. R553.
4. R554.
5. R562, groups 1 and 4.
6. R562, groups 2 and 3. It depends on 5.
7. R563, the group picker. It depends on 6.
8. R563, the stress recipes of the other scenarios. It depends on 6.
9. R564, four tasks. The one for #219 depends on 5.
10. R560.
11. R561.
12. R555.
13. R556. It depends on 12.
14. R557.
15. R558. It depends on 13.
16. R559. It depends on 14 and 15.
17. R565, the extended build and what it shows. It depends on 7 and 8.
18. The two sweep tasks, which depend on all the others. The second closes the issues (R565, R567).

A stuck task never holds up a task that does not need it.

## Not in scope

Addressing a session across profiles (deck-62) and moving one to another profile (deck-60), which are the next run; deck-27 to
deck-33, deck-35 and deck-38; a composer reader for Pi, Qwen or Antigravity; what `wait` does on its own; the reply of the turn in
`send`'s output; a path so long that Claude shortens its folder's name; finding a transcript by its id in other
folders; a relaunch with `CLAUDE_CONFIG_DIR`; other literal waits in tests than those R562 names; other stored text than R560
names; values that a hook encodes in another way (base64, URL); an open `Flaky test:` issue that this document does not
name; GitHub #158 and #176; a newer tmux in the CI image; the release trust chain; the CI dependency cache.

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
- **The lists in this document are closed**: the places of R560, the forms of R561, the waits of R562 and the issues of
  R563 to R565. An addition to one is a residual note.
- **The two sequences of R554 are the whole proof about overtaken attempts.** Another interleaving is a residual note,
  unless it submits a name that is no longer wanted or loses one typed in deck.
- **The captures and goldens this document names, and the screens made from them, are the whole evidence about
  composers and dialogs.**
- **A longer limit on a wait is not a weakened test** (R562). A state that never comes still fails.
- **The stress recipes are the whole proof of determinism.** A failure under a load shape or repetition count they do
  not use is a residual note.
- A failure of a test that is not protected (R568) is never a blocking ground. A regression (R566) is one.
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

  A red build that names a protected test (R568) goes back to that task.
  A red build that names only other flaky tests is filed by R566. A build broken by a commit of this run is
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
- **No raised timeout, budget, deadline or worker count**, except the waits for a state that R562 names. These stay as
  they are:
  - the bounds of deck's hooks, in deck and in the tests that measure them;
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

150 iterations, 3 approaches, 24 h wall clock, 120-minute iteration cap. Peer plan review and peer verdict gate on.
Vigilant, router task selection, no reflect. Docker access for the sibling toolchain. Host networking (Jenkins is
tailnet-only).
