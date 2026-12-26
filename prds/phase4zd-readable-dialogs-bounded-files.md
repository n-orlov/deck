# Phase 4zd: dialogs you can read at a glance, and files that stay small

Target release: v0.2.33. The operator cuts the release. This run does not tag, publish or trigger `deck/release`.

## What the operator gets

1. **A dialog shows its values.** In every form the chosen value of each field stands out from its label, the list of
   options and the help, in the theme's own colours. Today they are one wall of same-coloured text, so a quick check
   before Enter is hard. (deck-57)
2. **The running version is shown** in the help overlay. (#157)
3. **A session stuck on Claude's folder-trust question says so.** Today the row stays `starting` for ever, and
   `deck -ctl new --wait` hangs. An agent or a script can then read the question and answer it from the command line,
   as a person would at the screen. (deck-56)
4. **Deck's own files stay small.** The audit log is rotated and gets no line when nothing changed, and the database
   keeps only the first and last of a long run of equal observations. (deck-54)
5. **Five small security fixes.** (#213 to #217)

## Evidence (read before the matching task; not a deliverable)

- **Dialogs.** `createFieldRows` (`internal/tui/tui.go`) bakes the option list into the value string
  (`claude (left/right cycles: claude, codex, …)`), so the two cannot be coloured apart. In solarized-dark `text` and
  `hint` are the same colour (`#93a1a1`), so label and value are identical too. A wrapped row or help line loses its
  indent and starts at column 0.
- **A background alone is not enough.** `selection` against `surface` is only 1.04:1 in gruvbox-dark and 1.15:1 in
  empire, and in the 16-colour palettes of amber, empire, gruvbox-dark, matrix, parchment and solarized-dark the two
  are the same colour. `title` clears 3:1 on both `selection` and `surface` in all nine themes, in hex and in 16
  colours, and differs from `hint` in all nine hex palettes. In 16 colours it equals `hint` only in cobalt, where the
  background does show.
- **Claude's trust dialog.** `docs/spikes/captures/claude/waiting-trust-folder.txt` and `waiting-trust-folder-160.txt`
  are real Claude Code 2.1.354 panes in a new git repository. The title is `Trust this folder?`, and the cursor starts
  on `No, exit`. The program also holds the titles `Trust this repository?` (seen by the operator on 23 Dec) and
  `Trust this repository and your home folder?`, with the option `Yes, I trust this repository and my home folder`.
  Deck knows only `Do you trust the files in this folder` and `Do you trust the contents of this directory`.
- **Audit log.** The personal profile's `deck.jsonl` reached 1.8 GB between 2 Oct and 22 Dec. In the last 20,000 lines
  of the two live logs, `output.recorded` is 56% and 84%, and in 58% and 65% of those the old and new values are equal.
- **Database.** The two live databases are 442 MB and 647 MB. Over 90% of their 1.7 and 2.4 million events are
  `probe.starting`, `probe.running`, `probe.idle` and `probe.waiting` rows, because `recordProbeSampled`
  (`internal/service/reconcile.go`) writes an event for every sample, also when the verdict repeats.

These measurements are from the operator's live state on 26 Dec 2026. The run does not repeat them.

Line and function names are as of `8f03d892176`. Drift is expected and is not a finding: find the current site and
carry on.

## Requirements

Each requirement is a behaviour plus the test that fails without it. `SPEC.md` is updated in present tense in the
same commit as the behaviour.

### Dialogs

- **R509 (one form-field style).** One shared renderer draws a form field from separate parts: label, value, options
  and help. The parts are passed apart, never split back out of a finished string.

  | Part | Drawn as |
  |---|---|
  | label | `hint` on `surface` |
  | value of a field the user can change | `title`, bold, on a `selection` block exactly as wide as the value |
  | options (`(left/right cycles: …)`) and any note after a value | `dimmed` on `surface` |
  | help | `dimmed` on `surface` |
  | value the user cannot change here (such as `Current:`) | `text` on `surface`, no block |
  | placeholder for an empty value | `dimmed`, no block |

  - **Focused field:** the marker stays, and the `selection` band covers marker, label and value. Options and notes
    stay outside the band, as the ghost completion does today.
  - **Offered value** (§11.11): the same style, underlined, so it still differs from a value that typing will not
    replace. The caret and the ghost completion are drawn as today.
  - The words on screen do not change. `+ new group…` in the options list stays clickable.
  - All colours are theme tokens resolved when the frame is drawn. No built-in theme is recoloured and no token is
    added.
  - Under `NO_COLOR` the field carries no new attribute. The frame differs from today's only by R510.
  - *Tests:* a rendered create dialog, checked per cell in all nine themes: label, value, options and help have the
    tokens above, for a focused and an unfocused field. The contrast test gains `title` on `selection`, in hex and 16
    colours. A value that is offered and one that is typed render differently.
- **R510 (wrapped lines keep their indent).** When a field row wraps, its next lines start under the value's first
  column. When a help line wraps, its next lines keep the help indent. The plain body used for the scroll sums and
  the styled body have the same number of lines, with the same text on each.
  - *Tests:* the create dialog at 80 and 120 columns with an agent list and a help text that wrap; the plain and the
    styled body agree line by line; the focused field stays in view while moving through all fields at 80x24; a click
    on `+ new group…` works when the options list has wrapped.
- **R511 (the other dialogs use it).** These draw their fields through the R509 renderer: rename, move to group,
  launch inputs, the env editor, the profile switch, the resume mode, the restart choice, and the `Purge` choice of
  the delete confirms (single and bulk).
  - *Test:* one table test over exactly these dialogs, checking the tokens of a label, a value and, where there is
    one, the options list.
- **R512 (settings use the same colours).** In the settings view a field's value, an env entry's value and a value being
  edited take R509's value style. The selected row keeps its full-width band. The note after a value
  (`file value; overridden by …`) is `dimmed`, and `hint` on the selected row, because `dimmed` on `selection` is below
  3:1 in parchment. Masked secrets stay masked.
  - *Test:* the settings view with a plain, an overridden and a selected field, and a masked env entry, by token.
- **R513 (the running version is in the help overlay, closes #157).** The first line of the help overlay names the
  running version as `deck version` prints it, also for a development build.
  - *Test:* the help overlay with a release version and with a development version, at 80x24, before any scrolling.

### Sessions

- **R514 (Claude's current trust dialog is `waiting`).** A Claude pane that shows a title starting `Trust this ` and
  ending `?`, with an option starting `Yes, I trust this`, in the place of the composer and the footer, probes as
  `waiting` with reason `folder trust`, whichever option the cursor is on. The cursor there is an unnumbered `❯`, which
  the live-region code reads as an echoed prompt today; it must not hide the title. `Do you trust the files in this
  folder` still probes as it does now, and the existing `DialogFocused` markers stay.
  - For the new wording `DialogFocused` uses the same test as the probe: true while the dialog is up, so no rename is
    typed into it, and false when a transcript only quotes it above a live composer or footer.
  - `-ctl send` does not change: it refuses the row because its status is `waiting`. Claude shows this dialog only
    before its session starts, so a stored `idle` row with the dialog on its pane is not a case to handle.
  - `deck -ctl new --wait` and `deck -ctl wait` then exit 6. `deck -ctl list` shows `waiting` in its present format,
    with no new column or key, and the TUI shows the reason where it shows other waiting reasons. Once the user answers `Yes`
    the first message runs as it does today.
  - **Deck never answers the dialog on its own.** The `-ctl new` help and the exit 6 message say what to do: open the
    session, or use R522's commands.
  - *Tests:* the two captures as probe goldens; the two other titles, made from a capture by changing only the title and
    the option; the cursor on `Yes`; a transcript that quotes the dialog above a live footer, which stays `idle` with
    `DialogFocused` false; and a scenario where the fake Claude shows the dialog, `-ctl new --wait` exits 6 and no key
    reached the pane.

- **R522 (read a pending prompt and answer the trust question from `-ctl`).** Two new verbs. The caller decides; deck
  only shows what is on the screen and presses the keys for the option the caller names.
  - **`deck [<profile>] -ctl prompt <session> [--json]`** works for every agent kind. When the session's pane shows a
    dialog (its probe reads `waiting`), it prints the visible screen as `read --pane` does. `--json` prints one object
    with the keys `session`, `id`, `reason`, `text`, `options` and `selected`. For a folder-trust dialog that `answer`
    supports, `options` holds the option labels in screen order and `selected` the label under the cursor. For any other
    dialog `options` is `[]` and `selected` is `""`. With no dialog on the pane it is exit 4. It changes nothing.
  - **`deck [<profile>] -ctl answer <session> [--wait [--timeout <duration>]] [--json] [--] <option>`** answers a
    folder-trust dialog of `claude` (the new wording) or `agy`. `<option>` must equal the whole label of one option now
    on the screen, so `Yes, I trust this folder` does not accept a dialog that offers `Yes, I trust this repository and
    my home folder`. `No, exit` is answered the same way. There is no shorthand, no default option and no `--force`.
  - **How it answers:** it reads the pane, moves the cursor with arrow keys, reads the pane again, and presses Enter
    only when the cursor is on the named option and the rest of the dialog, with its folder path, reads as it did at
    first. Every read and key goes to the one pane identity found at the start, never to a pane that replaced it.
  - **Refused, with no Enter pressed:** no dialog, another kind of dialog, another agent kind, or a stopped session is
    exit 4; an option that is not on the screen is exit 2 and lists the ones that are; a pane that cannot be read, a
    cursor that does not get there, or a dialog or pane that changed is exit 1.
  - **After Enter** the answer is recorded, whatever follows, and deck waits at most 5 seconds for the dialog to go. A
    live pane that still shows it then is exit 1. A pane that ended counts as gone, which is the normal end of
    `No, exit`; that exit is recorded as any other.
  - **The row:** once an accepted dialog has gone, one conditional write turns a row that is still `waiting` for
    `folder trust` into a `starting` row that the pane probe may sample, as after a launch. A status that a hook wrote
    in between is kept.
  - **`--wait`** then blocks and exits as `-ctl wait` does. When the session's `ctl.new` event records a first message,
    no `launch.ready` event follows it (a resume never sends that message again) and no turn has ended yet, it uses the
    first-turn rule of `new --wait`, so Claude's `SessionStart` does not end it before that message has run. Plain `-ctl wait` does not change; the help and the skill name `answer --wait` for this.
  - **Record:** `RecordCtl` with the verb `answer` and the label as its message, so only a length and a hash are stored,
    as for `send`. `prompt` is a read-only verb and writes nothing.
  - `SPEC.md` §3.4, §7, §8.6 and §11.1 (where a `waiting` row is never answered) change with it, and so does the bundled deck
    skill, which says today that a prompt cannot be answered from `-ctl`. The skill tells an agent to read the prompt
    first, to accept only a folder the user's task covers, and to ask the user otherwise. `send` still refuses a
    `waiting` row.
  - *Tests:* `prompt` on a Claude trust, an agy trust, a permission dialog and an idle pane; `answer` with `Yes` and with
    `No` from each starting cursor; a wrong label, a permission dialog and a dialog that changes before Enter, none of
    which gets an Enter; the same dialog for another folder path; a pane that ends after `No`; a dialog that stays; a
    hook status that lands first is kept; and one scenario: the fake Claude shows the dialog, `new` with a first message
    and `--wait` exits 6, `answer --wait` accepts, does not return while the fake holds at `SessionStart`, and ends 0
    once the message has run. After `No` and a resume, `answer --wait` ends on the idle composer.

### Deck's own files

- **R515 (`output.recorded` only when the value changes).** The line is written when the write changed the stored
  `last_output_at`, not when it stored the same value again. The old value, and whether it changed, come from the same
  transaction as the write, so of several deck processes that store the same value only one logs it. R413's text in
  `SPEC.md` changes with it. When deck writes `last_output_at`, and what it stores, does not change.
  - *Test:* two store clients that write the same value give one line, with the right old value; a changed value gives
    another.
- **R516 (the audit log is bounded).** When `deck.jsonl` has reached 20 MiB, an append first rotates it to
  `deck.jsonl.1`, and `.1` to `.2`; an older file is dropped. The sizes are constants, not settings.
  - **Only rotation takes a lock**, on a separate file that is never renamed, and it never waits for it. The process that
    gets the lock checks the size again and rotates. One that does not get it just appends. So an append never waits
    for another process, and one crossing of the limit rotates once.
  - Each line stays one `O_APPEND` write. A process that opened the log just before a rotation writes its line into
    `deck.jsonl.1`, which is correct.
  - When a rotation fails, the line goes to the current file and the logged action is not affected.
  - The rotated files have the same permissions as the log. A log that is already far over the limit is rotated the
    same way, and leaves with the second rotation after that.
  - *Tests:* separate processes that append numbered lines across one rotation, with every line found once and whole
    in the kept files; a rename that fails; a lock that is held; an oversized existing log; the permissions.
- **R517 (old repeated probe events are thinned out).** Deck still writes an event for every probe verdict, because
  the waits (§3.4), the unverified marker (R315) and the event hook read recent ones. A new hourly thinning
  pass deletes the redundant old ones. An event is redundant when all of these hold:
  - it is a `probe.*` event older than 24 hours with no event-hook result on it; and
  - the session's event just before it and the one just after it, in moment order (`at`, then `seq`), are both `probe.*`
    events with the same kind and reason as it.

  So the first and the last of every run stay, and so does every other event. Nothing changes in what is written, in
  the retention window or in the schema. §12's retention text in `SPEC.md` says this.
  - **When it runs:** from the TUI's reconcile, never on store open, so it cannot delay the first frame. It has its own
    hourly throttle, shared by all clients like the retention one, so the retention pass on open does not use it up.
    A client claims the hourly pass atomically before it starts, so two clients never run the same one.
    The retention pass itself does not change.
  - **It works in small steps:** each step both searches and deletes within a bounded number of rows, through an index;
    no step scans the whole history. Per transaction it deletes at most the retention batch size, and per pass it runs
    at most the retention batch count. The next pass goes on where the last one stopped, and starts again from the
    oldest event once it has reached the end. A large existing backlog may take many passes. `VACUUM` stays the
    operator's action.
  - *Tests:* a run of fifty old equal events keeps its first and last; a different reason, another event in between, an
    event-hook result, and an age under 24 hours each keep their events; thinning again deletes nothing more; a
    backlog larger than one pass is cleared by the passes after it, also when it lies behind many rows that stay; two
    clients that are due together run one pass; the first reconcile
    after an open that ran retention still thins; the existing first-turn, `--wait` and R315 tests pass
    unchanged.

### Security

- **R518 (five small fixes).** One task each. Each closes its issue.
  1. **#213:** for qwen and agy `PostToolUse`, the tool's input and output (`tool_input`, `tool_response`,
     `toolCall.args`, `result`) are withheld from the stored payload, as prompts already are. The tool's name is
     kept. *Test:* a marker string in each field is absent from the events table.
  2. **#214:** `safeConversationID` refuses an id that starts with `-` or holds a control character. Qwen resumes with
     `--resume=<id>`. An id already stored with either fault is refused before a resume command is built, with the
     existing rejected-id error. *Test:* a forged `SessionStart` stores no id for each kind that takes its id from a
     hook; the qwen resume argv; a stored codex row whose id starts with `-` is not resumed.
  3. **#215:** control characters are removed from a hook's tool name when it is received. *Test:* an OSC 52 sequence
     in `tool_name` reaches neither the footer nor the event log.
  4. **#216:** the skill auto-update and `install-skill` read a `SKILL.md` only when the opened file, links followed, is
     a regular file of at most 1 MiB, and opening never blocks on a FIFO. Any other file counts as one that cannot be
     read: it is not written, also with `--force`, and `install-skill` exits 1. What the two do about symlinked
     directories (R502) does not change. *Test:* a symlink to `/dev/zero`, a FIFO and an oversized file, each returning at
     once with nothing written, for both; the existing symlink tests pass unchanged.
  5. **#217:** `Jenkinsfile.release` never puts an unchecked `RELEASE_SHA` into HTML. *Test:* `ci/repocheck`.

### Issues and CI

- **R519 (a new flaky test is filed, not chased).** A flaky test that this run did not write or change gets one GitHub
  issue in `n-orlov/deck`, titled `Flaky test: <name>`, with the build and the failure message, unless an open issue
  names it. It is not a task and not a blocking ground. A flaky test this run wrote or changed is this run's defect.
  So is a **regression**: an unchanged test that fails because of a commit of this run, which shows as a failure that
  repeats at this run's head and not at `8f03d892176`, or that the failure message ties to the change.
- **R520 (closing issues).** The run closes #157 and #213 to #217, each when a commit satisfies it, with a comment
  naming the commit and the covering test. The comment is the only record. Every other issue stays open.
- **R521 (CI is green at the final head).** The **protected tests** are the tests this run wrote or changed, and any
  test that shows a regression (R519). The last two tasks, both `sweep: true`, run at one `origin/main` head and commit nothing:
  1. **Push build.** The full push build of that head is `SUCCESS`, and its flaky files name no
     protected test. When it fails **only on other** tests, they are filed by R519 and one more
     full build runs at the same sha. If that one also fails only on other tests, this step is satisfied.
  2. **Extended build.** Trigger **one** extended build, and judge it against the protected tests.
     - `SUCCESS` with `stability: 3/3 passed` and none of them failing or retried satisfies this step.
     - One of them failing or retried re-opens its task.
     - A failure that names **only other** tests is filed by R519, and **one** more extended build is triggered at the
       same sha. If that build again fails only on other tests, they are filed and this step **is satisfied**. There is
       no third build, and nobody is asked.
     - Both steps also read the record of retried stages (`docs/ci.md`). A protected test that failed in an attempt later
       retried on another node counts as failing.
     - Neither step counts a partial build: `ONLY_STAGES` is empty, and the merge and quality stages ran.
     - A build that never reached the gate (agent provisioning, an API 5xx) is not judged. Trigger another.

## Order and tasks

Pre-split at plan time, in this order, one task per bullet:

1. R509 with R510, on the create dialog, with the shared renderer.
2. R511. It depends on 1.
3. R512. It depends on 1.
4. R513.
5. R514.
6. R522, two tasks: `prompt`, then `answer` with the skill text. They depend on 5.
7. R515 with R516.
8. R517.
9. R518, five tasks.
10. The two sweep tasks, which depend on all the others.

The other tasks from 4 to 9 depend on nothing but are worked after 1 to 3. A stuck task never holds up a task that does not need it.

## Not in scope

A flag that answers a trust dialog at creation; answering any dialog but folder trust from `-ctl`; new theme tokens or changed theme colours; the
layout, order or wording of any dialog's fields; the event log and session detail views; the open `Flaky test:` issues;
a database `VACUUM`, a shorter retention window, or fewer events written; GitHub #158 and #176; the LAN dependency cache; signed releases and the release
trust chain; Kiro.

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
- **R509's table is the whole style.** Whether a theme could look better is a residual note.
- **R511's list is the whole list of dialogs.** One that is not on it is a residual note.
- **The captures (agy's is `docs/spikes/captures/agy/waiting-trust.txt`) and the titles in Evidence are the whole
  evidence about trust dialogs.** A guess about
  another wording is a residual note.
- **The stress recipes are the whole proof of determinism.** A failure under a load shape or repetition count they do
  not use is a residual note.
- A failure of a test that is not protected (R521) is never a blocking ground. A regression (R519) is one.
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

  A red build that names a protected test (R521) goes back to that task.
  A red build that names only other flaky tests is filed by R519. A build broken by a commit of this run is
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
  trust or permission is granted on the user's behalf, except the option a caller names to `-ctl answer` (R522). Two
  things stay as they are: deck's own skill copies are installed and updated, and a transcript the user chooses to purge is deleted.
- **Hooks are observational.** No deck hook can approve, deny, change or delay an agent's action beyond its timeout.
- **Never touch the operator's live state:** `~/.local/share/deck/`, `~/.config/deck/`, `~/.local/state/deck/`, or any
  `tmux -L deck*` server. Tests use temporary homes and private sockets.
- **Docker is for the `ci/` scripts only.** No `docker prune`, no wildcard or label-filtered removal, and no signal
  sent by pattern.
- **No pane text and no secret** is written to a log line, an event, an issue or a golden file. The sanitised captures
  in `docs/spikes/captures/` are the exception and are used as they are.
- **No paperwork.** No report, findings or close-out file in the repository. Capture provenance is the one exception.

## Budget

220 iterations, 3 approaches, 48 h wall clock, 120-minute iteration cap. Peer plan review and peer verdict gate on.
Vigilant, router task selection, no reflect. Docker access for the sibling toolchain. Host networking (Jenkins is
tailnet-only).
