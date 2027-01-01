# Phase 4zh: one call reaches a session in another profile, and a session can move there

Target release: v0.2.37. The operator cuts the release. This run does not tag, publish or trigger `deck/release`.

## What the operator gets

1. **A script can name a session in another profile.** `deck -ctl send personal/bmad-setup …` works from a session of the
   `default` profile, and so do the other verbs that take one session. No script has to know each target's profile in
   another argument. (deck-62)
2. **A stopped session can move to another profile** with its conversation, settings, name and group, and is resumed there
   as if it had always been there. (deck-60)
3. **A whole group can move** in one call. (deck-60)

## Evidence (read before the matching task; not a deliverable)

Symbols are as of `9d20e430c50`. Where one has moved, find it and carry on.

- **Addressing (R571).** `runCtl` (`cmd/deck/ctl.go`) settles one profile for the call and puts it in `ctlInvocation.profile`.
  Every verb then loads its settings with `config.LoadFromProfile(…, inv.profile)` and opens the store with `openCtlStore(inv)`.
  `findCtlSession` (`cmd/deck/ctl_list.go`) compares a reference with the exact name or `#<id>`. It is called by
  `runCtlShow`, `ctl_wait.go`, `runCtlSend`, `ctl_group_move.go` and `findCtlReadSession` (`ctl_read.go`), which serves
  `read`, `prompt`, `answer` and, through `openCtlLifecycle`, `resume`, `stop`, `rename` and `delete`.
  `readCtlInput` also loads the settings of `inv.profile`.
- A session name may contain `/`. A profile name matches `^[a-z0-9][a-z0-9_-]{0,15}$` (`internal/config/profile_name.go`), and
  `config.ProfileExists` says whether the profile exists. Session names and ids never start the same way: a name cannot start with `#`.
- `SPEC.md` §3.4 says that a `<session>` resolves "by exactly two forms and no other", and that "a profile never reads
  another profile's `state.db`".
- **Moving (R572 to R575).** Each profile has its own `state.db`, audit log and tmux server. Two databases share no transaction.
- `store.CreateSession` does not take every column. Among those it leaves at their defaults are `last_cwd`, `conversation_used`,
  `resume_pin_used`, `name_adopted`, the `name_baseline` pair, `sent_names`, `harness_name_adopt`, `important`, `sensitive` and
  `pinned_at`. A session recreated through it would, for example, no longer know that its conversation was used, so a lost one
  would be replaced by a blank one without a yes (§9.1).
- Names and slugs are unique in a database, and the id is the primary key. A tombstoned row still holds all three until it is
  reaped. `claimSessionNameTx` reaps a tombstoned holder of a name or slug and refuses a live or archived one.
- Group ids are per database. `ctlEnsureGroup` finds or creates a group by name.
- `SoftDeleteSession` tombstones a row, and the sweep reaps it after the grace window. `service.Delete` does more: it kills the
  pane and runs `post_destroy`.
- A launch takes the launch lease in a write transaction on the source's database (`acquireLaunchLease`), which starts only
  from `stopped`, or from an `error` row of an agent that mints its own id. So no launch can begin while another connection
  holds that database's write lock. Neither it nor `Resume` looks at `deleted_at`: a resume that read the row before it was
  tombstoned still launches it. A lease ends by its TTL or with its owner's process, so it cannot guard a move.
- `sweepTombstoneBatch` lists expired tombstones first and deletes them by id in a later transaction, with no second look at
  `deleted_at`. With a move back to a profile, a live row can have such an id.
- A stopped session can still have a dead pane on the tmux server. `-ctl stop` refuses it as already stopped.
- Nothing writes the files of `config.CapturesDir` and `config.HistoryFile` yet, so a move has no file to carry.
- `service.ConversationLost` says whether a relaunch would lose a used conversation. Where it looks depends on the session's own
  environment, the profile's `[env]` and the tmux server's environment. A conversation counts as used once a hook or a
  found transcript said so; `markTranscriptFound` records the second.

## Requirements

Each requirement is a behaviour and the test that fails without it. The task that changes a behaviour changes its
`SPEC.md` paragraph (and `README.md`, where it describes the behaviour) in the same commit.

### Addressing

- **R571 (a session in another profile).** A `-ctl` verb that takes one `<session>` also accepts `<profile>/<name>` and
  `<profile>/#<id>`. These verbs are: `show`, `read`, `send`, `wait`, `prompt`, `answer`, `resume`, `stop`, `rename`, `delete`.
  - **The call's own profile comes first.** The whole reference is looked up there by the two forms of today. Only when that finds
    nothing, and the part before the first `/` is a valid profile name, is the rest looked up in that profile, by the same two
    forms. So a session whose own name contains `/` is found as before. `<profile>` may be the call's own.
  - **An addressed call is the same call made there.** From then on it does what `deck <profile> -ctl <verb> <name>` does:
    the same settings, state, audit log and tmux socket, the same output and the same exit codes. Its event and audit line are
    written in the addressed profile only. `DECK_TMUX_SOCKET` keeps the meaning it has for such a call.
  - **Nothing found is exit 3**, with one line on stderr and nothing created: a profile that does not exist (the line names it
    and says so), and a session that does not exist in a profile that does. This holds for a session name with a `/`
    that matches nothing. The exit 1 for the call's own profile (`deck <profile> -ctl`) stays as it is.
  - `rename`'s new name is a name and is never read as an address. `group move` takes sessions of its own profile only.
  - SPEC §3.4 states the forms, and the hard wall names its exceptions: an addressed call and `move` (R572). Each verb's `--help`
    that takes a `<session>`, or the general `-ctl help`, names the form.
  - Tests, in `cmd/deck` or `features/`: each of the ten verbs reaches a session of another profile by name, and one of them by
    `#<id>`; `send` types into the pane on the other profile's socket, and its event and audit line are in that profile and not
    in the caller's; a local name with a `/` wins over an address that also matches; exit 3 for a missing profile and for a
    missing session, with no directory created for the missing profile.

### Moving

- **R572 (`-ctl move`).** `deck [<profile>] -ctl move <session>... --to-profile <p> [--group NAME] [--json]` moves sessions
  of the call's profile to profile `<p>`. A `<session>` is one of the two local forms. One named twice is moved once.
  - **Every check is made for every session before the first one moves**, and a refusal by these checks moves nothing. What
    changes after them is R573's case:
    - exit 2: no session, no `--to-profile`, an invalid profile name, the call's own profile, or an invalid group name;
    - exit 3: a session or a profile `<p>` that does not exist;
    - exit 4: a session that is itself an unfinished row (R573), is not `stopped` or has a live pane (the line tells to stop it first, and names it); a session whose
      name, slug or id a session of `<p>` that is not deleted holds (an archived one counts), except the
      unfinished row (R573) of this same session, by id, whose mark names the call's profile.
  - **What arrives** is the same row with the same id. Every column is carried except these, which get their fresh default:
    `group_id`, the pane lock and the push claim columns, the launch lease, `deleted_at` and the mark of R573. So the name and how it came
    about, the agent, cwd, permission, environment, launch inputs, conversation, its used mark, its lock and the archived flag
    are all kept. Events and bookmarks stay behind.
  - **The group** in `<p>` is the one named by `--group`, else the one with the name of the session's present group, matched as
    `-ctl new --group` matches it and created when it does not exist. `--group default` is the default group. Without
    `--group`, a session in no group arrives in the default group.
  - **The old row** is tombstoned and is reaped like any deleted one. `post_destroy` does not run, no event hook fires, and the
    session's transcript is not touched. A dead pane still held for it is closed.
  - **Output.** One line for each session: `<name>: moved to profile "<p>"`, and the group when it is not the default one. With
    `--json`, one array of objects with exactly the keys `id`, `name`, `from_profile`, `to_profile`, `group` and `group_created`.
    `created group "NAME"` goes to stderr as for `new`.
  - **Record.** One `ctl.move` event and one audit line for each session in each of the two profiles. The payload of the event
    names the other profile. Each event is written in the transaction that writes or tombstones the row. The audit lines
    follow after step 3 of R573. One that cannot be written is exit 1 with the session printed as moved, and undoes nothing. A
    killed process may leave a line missing, and a repeated call does not write it.
  - **A note, not a refusal:** when a relaunch in the old profile would find the conversation and one in the new profile would
    start without it, one line on stderr says so and names the session. This holds for every agent, also for one that mints
    its own id. The exit code stays 0. Before the lock of R573 is taken, the old profile looks for the transcript as a relaunch
    does and marks the conversation used when it is there. So the existing rules for a blank start (§9.1) hold in the new
    profile; they do not change.
  - Tests: a moved session resumes in the new profile with the same conversation id, cwd, permission and launch arguments,
    on the new profile's socket, and the old profile neither lists nor resumes it; each exit code above, with both databases
    unchanged; a move back to the first profile while its tombstone is still there; a test that reads the columns of
    `sessions` from the database and fails for a column that is neither carried nor in the list above; a `post_destroy` that
    would leave a file leaves none.
- **R573 (a session is never lost and never starts twice).** One schema migration adds three things:
  - a column of `sessions` that marks a row as **unfinished** and names the profile it comes from;
  - a small table that records, in the source, which session has moved to which profile. Neither the sweep of tombstones nor event
    retention touches it;
  - a **trigger that refuses a launch lease** for a row that is unfinished or tombstoned. It also stops a deck of the previous
    release that had the database open before the migration. This deck checks the same first and says why, and for an unfinished
    row it names the `move` call to repeat.

  The order for each session is:
  1. Take the write lock of the source database, then read the row again and repeat the checks.
  2. Write the row to `<p>` with the mark, and commit.
  3. Tombstone the source row, record the move in the source's table, and commit. **From here on the session has moved.**
  4. Clear the mark in `<p>`, then delete the record in the source.

  - So a launch in the source profile happens either before step 1, and the move refuses, or not at all. SPEC §9.3 says that a
    tombstoned and an unfinished row cannot be launched.
  - **The sweep of tombstones** deletes only a row that is still an expired tombstone in the transaction that deletes it.
  - **A session that stops the call after the first check.** One that no longer passes the repeated checks is exit 4, and a
    failure is exit 1. The sessions already moved stay moved and are printed and recorded, those after it are not tried, and
    the line on stderr names the one that stopped the call. Before step 3 is committed, its source row stays as it was and its new
    row is taken out of `<p>` again (if that fails too, the row stays unfinished). After it, nothing is undone: the session
    counts as moved, and repeating the call finishes what is left.
  - **A move cut short** by a killed process leaves a source row that can be launched, or an unfinished row in `<p>`, or both, never
    neither.
    - **After step 3.** The next `move` from the same profile to `<p>`, once its arguments and profiles are found valid, does step 4
      for every record of the source that names `<p>`, with one line on stderr for each: `finished the move of "<name>"`. Only
      such a record clears a mark; that the source has no such session is not enough. When a `<session>` of the call then names one
      of these and the source has no session of that name or id, it counts as moved and is printed on stdout like the
      others. Otherwise stdout and the exit code are those of the call without them. `--from-group` covers the sessions that
      the group still has.
    - **Before step 3.** When the source still has the session and the call moves it, the unfinished row is taken out of `<p>`
      under the lock of step 1, and the move starts over.
    - An unfinished row that no call finishes, because its session was deleted or moved elsewhere from the source, stays
      unlaunchable and can be deleted like any other.

    A session that an earlier call moved completely is not found any more (exit 3), so a repeated call leaves it out.
  - Tests: a resume that read the source row before the move and asks for the lease after it does not launch a pane; an
    unfinished row does not launch, also after the lease TTL, and the lease statement of the previous release is refused for it and
    for a tombstoned row; an unfinished row cannot be moved on; a failed write in `<p>`, and a failed tombstone in the source,
    each leave one startable row, in the source; a failure at step 4 and the call that finishes it; a repeated call after a cut
    before step 3 and after a cut before step 4; a session cut short on the way to one profile and then moved to another starts
    only in the other, also after a later `move` to the first; an unrelated row with the same id is refused and both rows
    stay; a sweep that listed a tombstone before a move back to that profile leaves the live row; the migration, in the form
    of the existing migration tests.
- **R574 (a whole group).** `deck [<profile>] -ctl move --from-group NAME --to-profile <p> [--group NAME]` moves every session of
  that group that is not deleted, archived ones included, by the rules of R572 and R573. One that is not stopped refuses the whole
  call. `default` names the default group. A group that does not exist is exit 3, and an empty one is exit 0 with no line (`[]`
  with `--json`). `--from-group` together with a `<session>` is exit 2. The source group's row stays. Tests: a group of two
  sessions arrives in a group of the same name; one running session refuses all of them.
- **R575 (both decks show it).** A TUI that is open on either profile shows the change by its usual refresh, with no restart.
  Test: one scenario of the form of `features/ctl_tui_sync.feature`, for the profile it arrives in and the one it leaves.

### The bundled skill

- **R576.** `internal/skill/deck/SKILL.md` tells an agent the address form of R571, and in a few lines how to move a session.
  The hard-wall wording of the skill, `README.md` and the TUI help does not contradict them. The skill's own tests pass.

### CI

- **R577 (a new flaky test is noted, not chased).** A flaky test that is not protected (R578) is written to the run
  artifact `flaky-tests.md` with the build and the failure message. It is not a task and not a blocking ground, and no GitHub
  issue is opened or closed. A **regression** is this run's defect: an unchanged test that fails because of a commit of this
  run, which shows as a failure that repeats at this run's head and not at `9d20e430c50`, or that the failure message ties to
  the change.
- **R578 (CI is green at the final head).** The **protected tests** are the tests this run wrote, the tests whose own
  scenario or test function differs between `9d20e430c50` and the final head, and any test that shows a regression.
  A test that only uses a changed shared helper is not protected, unless it shows a regression. The last two tasks, both
  `sweep: true`, run at one `origin/main` head and commit nothing:
  1. **Push build.** The full push build of that head is `SUCCESS`, and its flaky files name no
     protected test. A protected test that failed or was retried re-opens its task, also when the build is `SUCCESS`.
     When the build fails **only on other** tests, they are noted by R577 and one more full build runs at the same sha.
     If that one also fails only on other tests, this step is satisfied.
  2. **Extended build.** Trigger **one** extended build, and judge it against the protected tests.
     - `SUCCESS` with `stability: 3/3 passed` and none of them failing or retried satisfies this step.
     - One of them failing or retried re-opens its task.
     - A failure that names **only other** tests is noted by R577, and **one** more extended build is triggered at the
       same sha. If that build again fails only on other tests, they are noted and this step **is satisfied**. There is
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

1. R571, the resolver and the verbs `show`, `read`, `wait` and `send`.
2. R571, the verbs `prompt`, `answer`, `resume`, `stop`, `rename` and `delete`. It depends on 1.
3. R572 and R573, the store: the carried row, the two transactions, the cut-short move.
4. R572 and R573, the service and the verb. It depends on 1 and 3.
5. R574. It depends on 4.
6. R575. It depends on 4.
7. R576. It depends on 2 and 5.
8. The two sweep tasks, which depend on all the others.

A stuck task never holds up a task that does not need it.

## Not in scope

Moving a running session, or stopping it as part of the move; `-ctl new` for an existing conversation; moving from the TUI; listing
or counting the sessions of several profiles in one call; an address in `group move` or `move`; addressing a session on another
host; carrying events, bookmarks or profile settings; undoing a move other than by moving back; any other open backlog item.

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
- **The lists in this document are closed**: the verbs of R571, the checks and the columns of R572 and the cases of R573. An
  addition to one is a residual note.
- **The tests R573 names are the whole proof about concurrent and interrupted moves.** Another interleaving is a residual
  note, unless it loses a session or leaves one conversation that can be launched in two profiles.
- **The stress recipes are the whole proof of determinism.** A failure under a load shape or repetition count they do
  not use is a residual note.
- A failure of a test that is not protected (R578) is never a blocking ground. A regression (R577) is one.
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
  (task NNN, R###)`. A commit message
  ends with its body: no `Co-Authored-By`, `Claude-Session` or "Generated with" line and no name of a tool or model, even though
  older commits in the history have one.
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

  A red build that names a protected test (R578) goes back to that task.
  A red build that names only other flaky tests is noted by R577. A build broken by a commit of this run is
  the next task. If no build for the sha appears within 10 minutes, trigger one with
  `POST …/job/main/buildWithParameters?EXTENDED=false`.
- **Extended build:** `POST …/job/main/buildWithParameters?EXTENDED=true`. It takes about 90 minutes. The nightly
  runs at 03:17 UTC on the same job. A nightly that lands during the run is evidence like any other build. Do not
  wait for one.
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
- **No raised timeout, budget, deadline or worker count.** These stay as they are:
  - the bounds of deck's hooks, in deck and in the tests that measure them;
  - the reconciler timing table;
  - the private-tmux listing deadline;
  - the `cmd/deck` package test timeout;
  - the stability run count of 3 and its all-must-pass rule;
  - the suite's one-retry rule.
- **No new required contract field** in a hook or event payload. **No schema change except the one migration of R573.**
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
