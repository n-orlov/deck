# Phase 4zf: names that stick, a selection that stays, no silent blank start

Target release: v0.2.35. The operator cuts the release. This run does not tag, publish or trigger `deck/release`.

## What the operator gets

1. **The last rename wins, wherever it was typed.** Today a name typed in deck freezes the row, and a later `/rename`
   inside the agent never shows in deck. (deck-68)
2. **A rename typed at a bad moment still reaches the agent.** Today deck refuses it once and never tries again.
   (deck-70)
3. **`DECK_SESSION_*` follows a rename**, a new conversation id and a group or profile change, for whatever starts in
   the session afterwards. (deck-69)
4. **The selection stays where you were** after a delete or an archive, and deck opens on the session you left. (deck-66)
5. **Deck tells you when a conversation is gone** and asks before it starts a blank one in its place. (#227)
6. **Five small security fixes** (#228 to #232) and fewer flaky builds.

## Evidence (read before the matching task; not a deliverable)

Symbols are as of `3c6e0ce58d1`. Where one has moved, find it and carry on.

- **Adoption.** `internal/service/adopt.go` (`adoptionEligible`, `adoptOnTick`, `adoptRow`, `applyAdoption`) takes only
  `derived` and `harness` rows. The store repeats that check in `AdoptSessionName` and `FreezeSessionName`
  (`internal/store/store.go`).
- **What each agent reports.** Claude's hook `session_title` is only ever a name a person chose. Its transcript holds
  `custom-title`, `agent-name` (chosen) and `ai-title` (generated) records, and `claudeLastTitle` returns the last of any
  kind, so an `ai-title` written later hides a chosen name. Copilot's `workspace.yaml` has `user_named`. Pi reports
  through its extension. Codex has no such mark: `codexNameChanged` compares with the adopted name, which is empty for a
  `user` row, so Codex never reports a chosen name there.
- **Pushing.** `internal/service/push.go`: `pushRefusal` holds the gates, `refusePush` and `failPush` end the attempt,
  `settlePushWith` times a sent name out after 30 s. `internal/service/launch_send.go` types the launch name of a fresh
  Codex row. Pi goes through a control file (`pushThroughControl`). Copilot has no `PromptGate`, and its launch passes a
  name only to a new conversation (`NameLaunchFlagNewSessionOnly`). Its real captures are in `internal/agent/testdata/probes/copilot/`.
- **Session variables.** `sessionContextEnv` (`internal/service/session_context.go`) builds them at launch.
  `Client.SetEnvironment` (`internal/tmux/tmux.go`) already sets one variable of a tmux session.
- **Selection.** `preserveSelectedRow`, `dropSessionRow` and `onArchivedSessionsLoaded` (`internal/tui/tui.go`) clamp an
  index into `m.sessions`, which is in attention order and not in the order on the screen. That is the "random" jump.
  `visualOrder` and `nearestVisibleSelection` (`internal/tui/group.go`) know the order on the screen. The folded groups
  are the precedent for a value kept in `ui_state`.
- **Blank start.** Claude deletes transcripts older than `cleanupPeriodDays` (30 by default). `relaunchFresh`
  (`internal/service/resume.go`) takes a missing transcript to mean "no message yet" (SPEC §9.1, case 1) and launches
  with `--session-id <the same id>`: a blank conversation, with no message. Qwen Code does the same (case 7).

## Requirements

Each requirement is a behaviour and the test that fails without it. The task that changes a behaviour changes its
`SPEC.md` paragraph (and `README.md`, where it describes the behaviour) in the same commit.

- **R535 (schema V22).** One migration adds nullable or defaulted columns to `sessions` for the state that R536, R538 and
  R543 keep, and changes nothing else. A V21 database opens with every row's name, name source, conversation and status
  unchanged. *Tests:* the migration from a V21 fixture; a fresh database and a migrated one have the same schema.

### One set of naming rules (deck-68, deck-70, deck-69)

These words are used below.

- A **chosen name** is one the adapter reports as `explicit`.
- An **observation** is an answer the agent's own store or hook gave: a chosen name, or *none*. A source that could not be
  read is no observation, and neither is a pane title. For Pi the observation is what its extension last reported for
  the current conversation; a `SessionStart` without a name is *none*.
- The **baseline** is the last observation for the row's current conversation, or *not read yet*. For Codex it is the last
  `threads.name`, a generated first title and an empty one included.
- A **sent name** is a name deck passed at launch or pushed for the current conversation. Deck keeps the last 8 of the
  conversation. The first observation of a sent name uses it up; nothing else does, neither another name nor a rename in
  the agent. A pushed name is one from the moment its attempt
  is claimed, before any key is sent; an attempt that sent nothing takes it back.
- Names are compared in the form `SanitiseHarnessName` gives them, a sent name from the text really sent (cleaned and
  cut). An echo never changes the name deck shows.
- Each rename of the row, typed or adopted, starts a new **rename revision**.

- **R536 (the last rename wins).** With adoption on, a chosen name that is neither the baseline nor a sent name is a
  person's rename inside the agent. It renames the row whatever its `name_source`, a `user` row included, exactly as the
  explicit row of SPEC §8's adoption table does today (suffix, `renamed` event, `name_source = user`,
  `name_adopted = 1`), and it drops a push that is due or unconfirmed (R538).
  1. A chosen name equal to the row's present name renames nothing. Every observation becomes the baseline after the comparison, except that *none* never replaces a name.
  2. For a `user` row, the first observation only sets the baseline and never renames. So an old title does not undo a
     deck name after the upgrade.
  3. When the row's conversation id changes, the sent names are cleared and the baseline is *not read yet*;
     the same adoption pass reads the new one. The first id of a launch that had none (Codex) is not a change: it takes
     over the sent names and the push that is due or unconfirmed.
  4. A rename in deck reads the agent's chosen name first, by the same rule, so a rename typed in the agent a moment
     earlier is seen as older. The deck name is then stored and wins. When that read
     gives no observation, the rename goes on and the baseline becomes *not read yet*, so the next observation cannot undo it.
  5. A generated title (Claude's `ai-title`, a pane title, Copilot without `user_named`) never renames a `user` row.
  6. `derived` and `harness` rows adopt as today, apart from R537.

  The comparison, the rename and the baseline are one store transaction. It commits only when the conversation id, the
  launch generation, the rename revision and the baseline are still those from before the agent was read; otherwise the
  observation is dropped and the next pass reads again. For a name that a hook carries, these values are taken when the
  hook's row is looked up, before the hook is stored, never later. A hook that itself changes the conversation id
  commits the change and its name together, the name as the first observation of the new conversation.
  *Tests:* one for each numbered line; for each of Claude, Codex, Copilot and Pi, a deck rename followed by a rename in
  the agent shows the second, and the reverse order keeps the deck name after a restart of the agent; two quick deck
  renames whose echoes arrive in either order keep the second; an observation read before a deck rename and committed after
  it is dropped; a deck name that starts with `✳ ` survives its echo; a deck rename after a failed read; a
  rename in the agent, and then back to the name deck gave, shows both.
- **R537 (what counts as chosen).** Claude: the last `custom-title` or `agent-name` record in the tail that deck reads
  wins over an `ai-title` anywhere in it. Codex: a non-empty `threads.name` that differs from the baseline and from every
  sent name is chosen, except the first one of a thread that deck did not name: that is a generated title, as today, and
  becomes the baseline. Copilot and Pi are unchanged. *Tests:* a `custom-title` followed by an `ai-title`; a Codex
  `user` row renamed in Codex; an unnamed Codex thread that gets its first title and stays `harness`.
- **R538 (a push is kept until it lands).** For Claude, Codex and Copilot, a push that is refused, cannot be sent or is
  not confirmed within 30 seconds stays **due**. The reconcile tick of a running deck tries it again when the row is
  `idle`, no dialog is focused and the prompt is ready with nothing typed in it.
  1. One rename is sent at most 3 times in all. After the third unconfirmed send, deck records one
     `harness_rename_failed` event and stops. Waiting for a good moment sends nothing and does not count.
  2. While a push is due, the detail view says that the name has not reached the agent and why. After the last send it
     says that deck gave up. `-ctl rename` keeps its exit code, and its note says that deck will try again.
  3. One rename records at most one `harness_rename_refused` event, however often it waits.
  4. A newer deck rename replaces the due name, and R536 drops it. The setting switched off drops it. Nothing is sent
     for a dropped name.
  5. A name that is due when the row stops, or that is typed in deck while the row is stopped, stays due until a launch
     passes it in its argv or the agent confirms it. This covers Copilot's resume and Codex.
  6. The typed launch name of a Codex row is the first of its rename's 3 sends.
  7. An attempt is claimed in the store, for one rename revision, before the keys are sent, so two decks send it once. A claim
     whose revision is no longer the row's sends nothing and writes nothing over its successor. While an attempt types, a
     message that deck delivers to the same pane (`-ctl send`, an initial message) waits for it, and an attempt does not
     start during such a delivery, also between processes. A claim left by a deck that died expires.
  8. One attempt goes to one pane id of one launch generation. The gates are read immediately before the first key.
     For every agent, deck then waits, within the time one send has today, until the composer of the same pane holds
     exactly the typed command, line wrapping aside, and only then sends Enter. A dialog, other text in the composer or
     the end of that time ends the attempt there, unconfirmed. When the composer holds exactly deck's own command from an
     ended attempt, the next attempt sends only Enter. An edit in the instant between a read and Enter is out of scope.
  9. Copilot gets a `PromptGate`, fitted to the captures in `internal/agent/testdata/probes/copilot/`: an empty composer is ready, a
     draft or a screen it does not know is not. It gates the first push as well.
  10. For all three, ready means that the present composer is empty. A draft that begins like a placeholder (`Try "` in
      Claude) and a placeholder text elsewhere on the screen (an old turn in Codex) are not an empty composer.

  Pi's control file keeps its own delivery. *Tests:* one for each numbered line; for each of the three agents, a
  rename refused while the row is `waiting` arrives after the answer; a half-typed prompt is never cleared or sent.
  For line 8, for each agent, a dialog and a changed input line that appear before Enter.
- **R539 (`DECK_SESSION_*` follows the row).** When a row with a live tmux session changes its name (typed or adopted),
  conversation id, permission profile or group (moved, or its group renamed or deleted), deck sets the matching variable
  (`DECK_SESSION_NAME`, `DECK_SESSION_CONVERSATION_ID`, `DECK_SESSION_PROFILE`, `DECK_SESSION_GROUP`) in that tmux
  session's environment, in the form the launch uses. The process that makes the change does it, after its store write: the TUI, `-ctl`
  or the hook. After setting it, it reads the row again and sets the variable once more when the value has changed meanwhile, so
  two writers leave the last stored value. A failure changes nothing else and is logged without the value. A process that already runs keeps the
  values it started with. SPEC §6.1 and `internal/skill/deck/SKILL.md` say this, and the skill names
  `deck -ctl show "#$DECK_SESSION_ID"` as the way for an agent to read its present name. *Tests:* one for each of the
  four variables, read with `show-environment`; a new pane in the session has the new name; a tmux failure leaves the
  rename in place.

### Selection (deck-66)

- **R540 (the selection keeps its place).** When the selected session leaves the list, the selection goes to the row
  that takes its place on the screen: the next session of the same group, else the previous one of that group, else the
  group's own header, else (the header is gone too) the nearest stop below, then above. With no group headers on the
  screen the list is one group. It is worked out from the order on the screen before the removal. This covers
  delete, archive, un-archive in the archived list, a filter that no longer matches, and a removal by another deck or
  `-ctl`. When several rows leave at once, the rule skips those that left. A re-sort still never moves the selection,
  and an undo selects the restored session. *Tests:* a table over the
  position (first, middle, last, only one in the group) and the way of removal (delete, archive, `-ctl delete`), with an
  attention order that differs from the order on the screen; two rows removed at once.
- **R541 (deck opens where you left it).** Deck keeps the selection (the session id or the group, and the place in the
  list) in the profile's `ui_state`, and writes it on a normal exit. On start it selects that session if it is in the list,
  whatever its name or group now is. If it is not, it selects by R540 from the saved place in the saved group; if the
  group is gone too, the default as today. A session in a folded group selects the header; the group stays folded.
  The last deck to exit wins. A saved value that cannot be read is ignored, and the next exit replaces it. An explicit
  request to select a session at start still wins. *Tests:* one for each sentence that names a case.

### A lost conversation (#227)

- **R542 (deck knows a lost conversation).** A conversation is **used** once deck has seen a message in it: a prompt or
  stop hook for that id, or a transcript file that exists when deck looks for it to relaunch. Deck keeps this
  on the row for the current conversation and, when another one is locked, for the locked one too. At the
  upgrade, a row with a stored last message or a `user_prompt_submitted` event has its
  current id, and a locked one, marked as used. This may ask once without need, and line 5 of R543 does not apply to it. A conversation is **lost** when it is used and the lookup of SPEC §9.1 case 1 or 7 positively finds
  no transcript. This is for Claude and Qwen Code; the other kinds stay as they are. *Tests:* never used, used with a
  transcript, used without one, a lookup error (not lost), a locked Claude conversation (`--resume`, as today), a new
  conversation id after a used one, a locked Qwen conversation that was used before `/clear` and lost after it.
- **R543 (no blank start without a yes).** A lost conversation is never replaced by a blank one silently.
  The decision to resume or to start blank is made once, before a pane is killed or a launch lease is taken, and the launch
  uses that decision. A yes, or `--fresh`, holds for the checked session and conversation id only. When the id, the launch
  generation or the used state has changed by the time deck would kill the pane or take the lease, it decides again. A
  transcript that goes missing after the check does not turn a resume into a blank start.

  1. In the TUI, `r` and `R` ask first. The question says that the agent no longer has the conversation and that a blank
     one will start. Only `y` starts it; any other answer changes nothing, and a live pane is not killed.
  2. `-ctl resume` exits 4, changes nothing and names the option `--fresh`. With `--fresh` it starts the blank
     conversation and its `note` says so. On a row that is not lost `--fresh` changes nothing about the resume.
  3. `-ctl send --resume` exits 4, sends nothing and names `-ctl resume --fresh`.
  4. A blank start keeps the conversation id, as today, and the id counts as not used until a message of
     the new launch, so deck does not ask twice. A message that arrives while the launch is still being recorded counts. A
     successful blank start writes one event that says the conversation was lost; a failed one changes neither.
  5. A conversation that was never used starts again without a question, as today.

  *Tests:* one for each numbered line, for Claude; lines 1 and 2 for Qwen Code too.

### Security

- **R544 (an env value is masked whole, #228).** `Redact` (`internal/notify/redact.go`) finds the env values in the
  original text as well as after the `KEY=VALUE` pass, merges the spans and masks each once, so no part of a value
  survives because `KEY=VALUE` masking changed the text first. The work stays linear in the text (SPEC §10.3). *Tests:* a
  value with several lines, a connection string, a JSON value, two values that overlap; the existing size test.
- **R545 (stored text is clean where it is drawn, #229).** The last message in the detail view, and the reason and
  payload in the event log, are drawn without terminal escapes and without C0 and C1 controls other than newline and tab.
  Those texts and the status reason in the list and the detail view are also drawn without the format characters
  that SPEC §8 lists for a harness title. Stored text is unchanged. *Tests:* for each of the
  places named, an OSC sequence in 7-bit and 8-bit form, and U+202E with U+2066.
- **R546 (a launch from a pane, #230).** When the deck that launches a session itself runs in a deck pane, the new tmux
  session does not take tmux's `update-environment` variables from it (`new-session -E`). A launch from outside a
  pane is unchanged. The `.deck-placed` marker (`internal/tmux/socket_path.go`) is opened without following a link and
  without blocking, must be a regular file, and is read up to a fixed size; anything else counts as no marker. *Tests:*
  `SSH_AUTH_SOCK` from a pane and from outside; the marker as a FIFO, a link and an oversized file.
- **R547 (no env value in a tmux error or an event hook, #231).** An error from `runIn` (`internal/tmux/tmux.go`)
  names the tmux subcommand and tmux's own message, and holds no `-e` or `set-environment` value, in the error, the
  status reason and the log. Wherever an event hook masks or removes a session's own env values today, it does the same
  for the values of the config's `[env]`. *Tests:* a failing `new-session` and a failing `set-environment` with a
  marker value; a `[env]` marker value in the hook's message, output and environment.
- **R548 (the release job compares whole addresses, #232).** `Jenkinsfile.release` compares `CI_BUILD_URL` with
  `JENKINS_URL` ending in exactly one `/`, so `https://jenkins.example.evil/` does not pass for
  `https://jenkins.example`. *Tests:* in `ci/repocheck`, both forms of `JENKINS_URL` against a good and a bad address.

### Flaky tests

- **R549 (three known causes, one attempt each).** Three groups of issues, one task and at most one worker attempt with a
  code change for each. A fix makes the test wait for the state it needs, never longer. If a group cannot be fixed that
  way, the run comments the finding on its issues, leaves them open, and the task **is satisfied**. The
  same holds when the one fix fails its stress recipe or later fails in CI for the same cause: the run reverts it, and a
  reverted change does not make a test protected (R552).
  1. #221, #226: `clientCyclesCreateModalGroupTo` (`features/create_new_group_test.go`) sleeps 40 ms after each key. It
     waits for the row to change instead, as `cycleCreateModalGroupFieldTo` does.
  2. #194, #200, #207: `status_theme.feature`, where a row is not seen in its state within one reconcile interval.
  3. #184, #218, #210, #211: `stale_hook_binding.feature`, where a hook was not stored or a client did not start in time.

  *Tests:* the scenario, stressed, for each group that is fixed.

### Issues and CI

- **R550 (a new flaky test is filed, not chased).** A flaky test that this run did not write or change gets one GitHub
  issue in `n-orlov/deck`, titled `Flaky test: <name>`, with the build and the failure message, unless an open issue
  names it. It is not a task and not a blocking ground. A flaky test this run wrote or changed is this run's defect.
  So is a **regression**: an unchanged test that fails because of a commit of this run, which shows as a failure that
  repeats at this run's head and not at `3c6e0ce58d1`, or that the failure message ties to the change.
- **R551 (closing issues).** The run closes #227 to #232, and those of R549 that it fixed, each when a commit satisfies it, with a comment
  naming the commit and the covering test. The issues of R549 are closed last, after both
  steps of R552 are satisfied. The comment is the only record. Every other issue stays open.
- **R552 (CI is green at the final head).** The **protected tests** are the tests this run wrote or changed, and any
  test that shows a regression (R550). The last two tasks, both `sweep: true`, run at one `origin/main` head and commit
  nothing:
  1. **Push build.** The full push build of that head is `SUCCESS`, and its flaky files name no
     protected test. A protected test that failed or was retried re-opens its task, also when the build is `SUCCESS`.
     When the build fails **only on other** tests, they are filed by R550 and one more full build runs at the same sha.
     If that one also fails only on other tests, this step is satisfied.
  2. **Extended build.** Trigger **one** extended build, and judge it against the protected tests.
     - `SUCCESS` with `stability: 3/3 passed` and none of them failing or retried satisfies this step.
     - One of them failing or retried re-opens its task.
     - A failure that names **only other** tests is filed by R550, and **one** more extended build is triggered at the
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

1. R548.
2. R544.
3. R545.
4. R546.
5. R547.
6. R535.
7. R536 and R537 for Claude and the store. It depends on 6.
8. R536 and R537 for Codex, Copilot and Pi. It depends on 7.
9. R538 lines 1 to 5, 7, 8 and 10 for Claude. It depends on 8.
10. R538 for Codex, with lines 6 and 10. It depends on 9.
11. R538 for Copilot, with line 9: the gate, the retries and the tests in one commit. It depends on 9. Until then Copilot's
    pushes are not retried.
12. R539. It depends on 7.
13. R540.
14. R541. It depends on 13.
15. R542. It depends on 6.
16. R543. It depends on 15.
17. R549, three tasks.
18. The two sweep tasks, which depend on all the others.

A stuck task never holds up a task that does not need it.

## Not in scope

Copies of transcripts, and changing an agent's own retention; finding a lost conversation again; moving a session to
another profile (deck-60) and addressing one across profiles (deck-62); changing the tmux session name on a rename; a
rename inside the agent to the name it already had there, or to a name deck sent that the agent never showed;
a hook that arrives after a later rename was already seen; values inside a process that already runs; a plain tmux
started inside a pane, or a pane with `TMUX` unset; cleaning text already stored; the open
`Flaky test:` issues that R549 does not name; a database `VACUUM`; GitHub #158 and #176; signed releases and the release
trust chain; the CI dependency cache.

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
- **The lists in this document are closed**: the four variables of R539, the places of R545 and the issue groups of
  R549. An addition to one is a residual note.
- **R536's and R538's numbered lines are the whole contract about renames.** Another order of events that they do not
  decide is a residual note, unless it loses a name typed in deck or sends keys into a dialog or a draft.
- **`internal/agent/testdata/probes/copilot/` is the whole evidence about Copilot's composer.**
- **The stress recipes are the whole proof of determinism.** A failure under a load shape or repetition count they do
  not use is a residual note.
- A failure of a test that is not protected (R552) is never a blocking ground. A regression (R550) is one.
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

  A red build that names a protected test (R552) goes back to that task.
  A red build that names only other flaky tests is filed by R550. A build broken by a commit of this run is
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
- **No new required contract field** in a hook or event payload. **No schema change** beyond R535.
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

150 iterations, 3 approaches, 30 h wall clock, 120-minute iteration cap. Peer plan review and peer verdict gate on.
Vigilant, router task selection, no reflect. Docker access for the sibling toolchain. Host networking (Jenkins is
tailnet-only).
