# Phase 4zi: a session can run its agent inside a wrapper, and be erased

Target release: v0.2.38. The operator cuts the release. This run does not tag, publish or trigger `deck/release`.

## What the operator gets

All of it is deck-93.

1. **A session can start its agent through a command of the operator's**, for example `docker run …`. Deck stays unaware
   of containers: it knows a wrapper, which is a list of arguments put before the agent's command line.
2. **Exact status from inside**, through one narrow folder per launch that deck treats as untrusted input.
3. **`read`, `resume`, `wait` and `send --wait-turn` work** because the agent's conversation files are in a folder of the host that deck
   keeps for the session.
4. **A session can be erased**, and a session can be created so that deck keeps no screen or message text of it.

## Evidence (read before the matching task; not a deliverable)

Symbols are as of `cfd09c6228a`. Where one has moved, find it and carry on.

- **Launch.** `service/agent.go`: `AgentCreateInput` → `planAgentCreate` → `probeAgentExecutable` (looks `caps.Executable` up on
  the launch PATH) → `insertAgentRow` → `launchAgent` → `buildAgentLaunch` → `agentPaneCommands` →
  `buildPaneCommand(globalPreLaunch, preLaunch, loginShell, argv)`. `LaunchArgs`, a JSON array in the row, is the model for a
  stored argument list. `lookPathIn` (`availability.go`) accepts a name or a path. A resume goes through `resume.go`
  (`buildResumeLaunch`, `checkResumeBinary`, `relaunchFresh`), and the TUI's restart goes through a resume (`restart.go`).
- `Audit.Launch` records the whole argv with the initial message redacted. `deck.jsonl` is never rewritten.
- The TUI's launch-inputs editor is `internal/tui/launch_inputs.go`; `store.SetLaunchInputs` marks the row `launch_dirty`.
- `-ctl new` parses with `valueOptions`, `parseCtlNewArgs` and `newCreateArgs`.
- **Pane facts** come from `pane_pid` and `pane_dead`, not from the command's name, so a wrapper in the pane does not confuse
  them. A kill is `tmux kill-session`, which hangs up the pane's process.
- **Hooks.** `internal/agent/claude.go` `Instrument` passes `--settings` JSON whose hooks run `'<deck path>' _hook` for
  `SessionStart`, `UserPromptSubmit`, `Notification`, `Stop`, `StopFailure` and `SessionEnd`. `internal/hookrecv/receiver.go`
  matches a payload's conversation id across all sessions first, then the injected `DECK_SESSION_ID`, follows a changed
  conversation, adopts titles, and stores a payload it cannot place as an orphan event, with `last_assistant_message` in it.
  `Mappings` is the event table. The row's `last_message` is set from the payload, capped.
- `service/session_context.go` `sessionContextEnv` exports the `DECK_SESSION_*` variables, `DECK_HOME` and `DECK_PROFILE`.
- **Transcripts.** `agent.TranscriptInput{Home,CWD,ConversationID,Env,Done}` feeds `claudeTranscriptLookup`,
  `HoldsConversation`, `LastAssistantMessage` (`service/read_message.go`), the freshness check of a resume,
  `conversation_used.go`, the move's check (`profile_move.go`) and the TUI's purge. `transcriptStateAt` follows a link. Reply
  journals are in `reply_journal.go`.
- **Delete.** `service/delete.go`: `Delete` (kill, tombstone, audit, `post_destroy`), `Reap` (the row, its events, its capture
  and history files) and `Purge(path)`. `cmd/deck/ctl_lifecycle.go` has the verb; the TUI's `dd` confirm has the purge choice.
- `reconcile.go` `collectCrashedPane` and `recordCrashedPane` put the last 200 lines of a crashed pane into `crash_tail` and
  hand them to the event hook.
- **`sensitive`** is a column that `store/event_hook.go`, `service/eventhook.go` and `notify/payload.go` read, to withhold the
  event hook's message. Nothing writes it, though `SPEC.md` and a TUI help text say that the env editor does, and the crash tail
  ignores it.
- **Copies.** A drag in the preview goes through `internal/tui/interactive_select.go` (OSC 52) and `internal/tmux/buffer.go`
  (buffer `deck-selection`). Copy mode of an attached tmux makes automatic `buffer<N>` buffers. A send uses short-lived named
  ones.
- **Store.** Schema 23; `state.db` is WAL with `secure_delete=ON`, and nothing runs a checkpoint by hand. `acquireLaunchLease`
  (`store/lease.go`) writes `launch_lease_owner` and `launch_lease_until`, and the trigger `sessions_refuse_launch_lease` is the
  model for a rule that also binds an older deck which still has the database open. `moveCarriedColumns` (`store/move.go`) is an
  explicit list with a test over all columns.

## Requirements

Each requirement is a behaviour and the test that fails without it. The task that changes a behaviour changes its `SPEC.md`
paragraph (and `README.md`, where it describes the behaviour) in the same commit. "Wrapped" means a session with a launch
wrapper. The tests drive the real binary with the suite's fake agent and a **fake wrapper**: a test program that records its
arguments, then runs them with another `HOME`, another working directory and an environment without `DECK_HOME`. No test needs
Docker.

### The wrapper

- **R579 (launch through a wrapper).** `deck -ctl new --wrapper ARG` may be given several times. Each is one argument, in order,
  and none is read by a shell. They are stored in the row as a JSON array. The pane runs the wrapper's arguments followed by the
  agent's whole argument list, each still a separate argument, after `pre_launch` as today.
  - It holds for the first launch, for a resume and for the TUI's restart. The TUI's create form has the same setting, entered
    as a JSON array like `launch_args`. It is fixed once the session exists: the launch-inputs editor shows it and cannot change
    it. (A wrapper that is a script can change its own content.) With a wrapper entered, the form offers every kind of agent
    deck knows, also one the host does not have; without one it offers the available kinds, as today.
  - For a wrapped session deck checks that the wrapper's own executable can be found, by the rule it uses for an agent's, and
    does not look for the agent's. A missing one is the same error as a missing agent, naming the wrapper.
  - `--wrapper` with a shell session, or with an empty first argument, is exit 2 and nothing is created. So is a wrapped Pi
    session with an initial message that starts with `-` or `@`, because deck's extension, which carries such a message, is not
    loaded (R581).
  - The wrapper's process gets the environment an agent's process gets today, `DECK_*` included.
  - The argument list is in `deck.jsonl` as today, with the initial message redacted also when it comes after a wrapper.
  - `SPEC.md` says what deck guarantees (the arguments, their order, the environment, the terminal: attach, preview and `send`
    all reach the agent through the wrapper's terminal, and a hang-up when the pane is killed) and what the wrapper must do
    (pass the terminal and the exit status through, end what it started, and keep secrets out of its arguments).
  - Tests: one scenario each for create, resume and restart, where the recorded arguments equal the wrapper's followed by the
    agent's, with an argument that holds a space, a quote and `$(…)`; a wrapped session starts when the host has no such agent
    executable; each refusal; the redaction; `send` and the preview reach the agent.
- **R580 (never on the host by mistake).** A deck of an earlier release that still has the database open could start a wrapped
  session's agent unwrapped, or move the row without its wrapper. The migration adds triggers that refuse, for a row with a
  wrapper, a launch lease and a move's tombstone written by the earlier release's statements. This release's own statements mark
  themselves as knowing wrappers. A refused tombstone leaves the row at the target unfinished, which cannot be launched (R573).
  Test: the two statements of `cfd09c6228a`, kept in the test as text, are refused for a wrapped row and accepted for an
  unwrapped one.

### Status from inside

- **R581 (the channel).** Each launch of a wrapped session gets a new empty folder under deck's home, mode 0700, exported as
  `DECK_CHANNEL_DIR`. The wrapper makes it reachable inside and sets the variable to the inside path.
  - The hooks deck passes to a wrapped Claude are a plain `sh` command that writes the payload from stdin to a temporary name in
    `$DECK_CHANNEL_DIR`, which starts with a dot, and renames it to its final name, which ends in `.json` and is unique per
    event. Deck takes in only final names, and removes a temporary one only when it is older than 60 seconds. It needs only
    `sh`, `mktemp`, `cat` and `mv`, calls no deck, prints nothing and exits 0, also when the variable is unset or the folder is
    missing. Its timeout is that of today's hooks. For `UserPromptSubmit`, and for `Stop` of a sensitive session (R584), it
    writes a fixed text with only the event's name and not the payload.
  - Every pass that judges a session's status (the TUI's reconcile, and each status read of `show`, `list`, `wait`, `read`,
    `send`, `answer` and `new --wait`) first takes in the waiting files, oldest first by modification time and then name, and
    unlinks each one. A lock per session, outside the folder, makes two decks take a file once. Files left by a stopped launch
    are taken in by the next pass. The folder goes when the session is launched again, reaped, moved or erased.
  - An event's time is the file's modification time, but not before the launch and not after now. `send` takes in the waiting
    files just before it submits, and a file from before the submission never ends the turn that the submission starts.
  - `SPEC.md` §3.4 says that `list`, `show`, `wait` and `read` write no event and no audit line of their own; taking in the
    channel, with the event hook it may fire, is named there as the one exception. The verb itself still leaves no audit line.
  - The events then act as the same hooks do for an unwrapped session: status, the events shown, `wait`, `send --wait-turn`, the
    user's event hook, and the "conversation used" mark for the conversation id of the launch.
  - Other wrapped kinds get no hooks and no extension from deck, and use the screen probe. One that mints its own conversation
    id therefore has none that deck knows, and §9.1's rules for a session without an id hold for its resume and restart. A
    wrapped Claude whose channel delivers nothing also uses the probe.
  - Tests: a wrapped session goes through starting, running, waiting and idle from channel events alone; `wait` and `send
    --wait-turn` end on them; the hook command run by `sh` with the variable unset exits 0 with no output; with an empty channel
    the probe's status shows; a `Stop` file from before a submission does not end `send --wait-turn`; an unfinished temporary
    file is left alone; two readers at once take each event once.
- **R582 (the channel is untrusted).** Whoever writes to the folder can affect only the status and the last message of the
  session it belongs to.
  - The session is the one the folder was made for. From the payload deck uses only the event name, the notification type or
    text that `Mappings` needs, the reason of a `SessionEnd` or `StopFailure` and the last assistant message. A `SessionEnd`
    with the reason `clear` or `resume` does not stop the session, as today. It ignores a conversation id, a session id, a
    title, a working directory and any path. So the conversation that a `/clear` or `/resume` typed inside changes to is not
    followed, and `SPEC.md` says so.
  - Only the six events above count. What is stored is rebuilt from the used fields, with control characters removed and the
    caps of today; an orphan event is never written.
  - Deck opens a file relative to the folder, without following a link and without blocking, and reads it only when it is a
    regular file of at most 1 MiB. Anything else is removed when it can be, and is not read. A subfolder is not entered.
  - A pass lists at most 4096 entries. Up to that number it takes in the 64 newest files and drops the older ones. When there
    are more, it removes the ones it listed unread and takes in none, and the probe's status shows meanwhile. Once 120 events of
    a session were recorded within 60 seconds, by the clock of the deck that takes them in and not by the files' times, a pass
    takes in only the newest file until that is no longer so. One event says that files were dropped, at most once per minute.
  - Tests, one each: a payload naming another session's conversation id and `DECK_SESSION_ID` changes only its own session; an
    unknown event; broken JSON; a link to a file with a marker text, which appears nowhere in the state; a FIFO, which does not
    block; a file over 1 MiB; 2000 waiting files, of which the newest decides the status; 10000 waiting files, where `-ctl list`
    still answers and a few passes later a new event counts again; a title and a transcript path in the payload change nothing.

### Conversation files

- **R583 (the transcript folder).** Each wrapped Claude session has one folder for its conversation files, which deck makes at
  the first launch, mode 0700, and exports as `DECK_TRANSCRIPT_DIR`. The wrapper mounts it as the `projects` folder of the
  agent's `.claude`. There is no option for it.
  - It is `transcripts/<session id>/` under `Settings.DataRoot`, the data root that all profiles share, so each launch of a
    session gets the same folder, a move to another profile leaves it in place, and no two sessions share one. It stays when the
    session is deleted and reaped, as a transcript does today; a purge or an erase removes its content.
  - The session's transcript is `<conversation id>.jsonl` directly in it or one folder down. Deck reads at most 1024 entries of
    a folder, follows no link in or below it, accepts only a regular file, and reads from the descriptor it checked. Of several
    it takes the newest of those it saw. A listing that was cut at the limit without finding one means "unknown", never
    "absent".
  - These places use it for such a session: `read`, `wait`, `send --wait-turn`, `new --wait --print`, the freshness check of a
    relaunch, the "used" mark, the move's check and the TUI's purge. None of them looks in the host's own `~/.claude`.
  - For a wrapped session of another kind the transcript is unknown: deck looks nowhere on the host, and `read` says so as it
    does today for a transcript it cannot find. For no wrapped session does deck read a name from the agent's files, neither to
    adopt it nor to confirm a rename. The §9.1 rules for a lost conversation stay.
  - Tests: `read`, `resume` in a new wrapper process, `wait` and `send --wait-turn` with the files in the folder while the
    agent's own home is hidden; a link in the folder to a file outside, as the file and as the subfolder, is not read; a file in
    the host's `~/.claude` with the same conversation id is not read, and its title is not adopted; a listing cut at the limit
    does not lead to a blank start.

### Keeping less, and erasing

- **R584 (a sensitive session).** `deck -ctl new --sensitive`, and a switch in the TUI's create form and launch-inputs editor,
  set the existing column. It is not tied to a wrapper. The texts of `SPEC.md` and the TUI that name the env editor are
  corrected.
  - For such a session deck stores no crash tail, no last message and no message text in an event, from a hook or the channel,
    and the event hook's message stays withheld. Status, `read` from the transcript and the live preview work as before.
  - The preview's drag copy is refused with one line, and writes neither a tmux buffer nor OSC 52. `SPEC.md` says that the
    terminal's own selection and the copy mode of an attached tmux are outside deck's control.
  - Switching it on clears what the row and its events already hold. Switching it off brings nothing back. The mark is read in
    the same transaction that writes an event or a message, so a hook that races the switch leaves no text.
  - No session's orphan event stores message text any more.
  - A reply that a wrapped session's agent wrote to the channel before the switch and its next restart can wait there until the
    next pass. `SPEC.md` says so.
  - R584 and R585 hold for decks of this release. `SPEC.md` says that a deck of an earlier release which is still open can write
    text again, and that it should be closed first.
  - Tests: a crash, a `Stop` with a marker as the last message, and a drag leave the marker in no column, no event, no log line
    and no buffer; the switch clears an earlier marker.
- **R585 (`delete --erase`).** `deck -ctl delete <session> --erase [--yes] [--json]` ends the session and removes what deck and
  the agent keep of its conversation, at once and with no undo. The confirmation says so. It works for wrapped and unwrapped
  sessions.
  - **The mark.** Erase first writes a mark into the row. From then on a trigger refuses every launch lease on the row, also
    from an earlier release, and a move. The mark holds what a repeated call needs: the paths still to remove, and the pane
    process by pid and start time. It goes only with the row. Lists show a marked row as stopped, with a note that its erase is
    unfinished, and only erase works on it. It refuses with exit 4, before the mark, while another process holds a live launch
    lease, and for the unfinished row of a move (R573), whose transcript the other profile still uses. The TUI's purge, single
    and bulk, leaves the transcript of such an unfinished row alone too, and deleting or archiving one no longer runs
    `post_destroy`, since the container it would remove is the source session's.
  - **The first launch** holds the launch lease from the row's insert until the pane is made, and renews it right before it
    makes the pane. When that fails, because the row is marked or gone, no pane is made. So erase cannot overtake a session that
    is being created.
  - **Order.** Write the mark; kill the pane, when there is one whatever the row's status says, and wait, at most 10 seconds,
    for its process to end; run `post_destroy` (where a wrapper's container is removed); remove the transcript, the channel, the
    captures and the history file; delete the profile's tmux buffers `deck-selection` and `buffer<N>`, and the send buffers of
    this session, whose names hold its id from now on; clear the events, the orphan events of this conversation and the text
    columns; truncate the write-ahead log with a checkpoint; delete the row last, tombstoned and deleted in one transaction
    because of the trigger `sessions_keep_moved_row`.
  - **The transcript** is everything inside the transcript folder and the folder, and no link is followed. For an unwrapped
    Claude session it is the file `<conversation id>.jsonl` and the folder `<conversation id>/` beside it, each removed also
    when the other is missing. Deck looks for them in the agent home and `CLAUDE_CONFIG_DIR` of the session's own environment,
    as `HoldsConversation` does, and not in those of the caller. The id is unique, so a file with that name is this session's.
    For another unwrapped kind it is what the purge finds today.
  - **When a step fails** the others still run and the marked row stays, so that the call can be repeated, and the exit code is
    1 with one line per thing left. A step has failed when tmux, the file system, the database or the hook reports an error for
    it. Three cases have more to them: when the pane process does not end, or the kill fails, nothing after that step runs; a
    checkpoint may wait 5 seconds for other readers; and a tmux server that does not run holds no pane and no buffer, which is
    no error. A repeated call runs every step again; what is already gone is no failure.
  - A used conversation of an unwrapped session whose transcript cannot be found, and was not removed by an earlier call, is not
    such a step: all the rest is erased, the row too, and the exit code is 1 with a line that says deck found no transcript and
    cannot tell whether one is left.
  - A wrapped session of a kind other than Claude is erased with exit 0 and one line saying that deck knows no transcript of it.
  - A hook of the erased session that arrives late stores no message text.
  - `deck.jsonl` keeps lines about the session, with its name, folder and arguments but no message text. `SPEC.md` lists what
    stays outside: those lines, the events that a profile it was moved out of holds until its old row is reaped, a transcript
    copied to another profile's agent home by hand, a transcript that a login shell or `pre_launch` put under another agent
    home, the system clipboard, the recent folders and what the wrapper itself kept.
  - `delete` without `--erase` is as today, apart from the unfinished row above.
  - Tests: a marker in a prompt, a reply, a crash tail and a buffer is, after the call, in no file under deck's home
    (`state.db`, its `-wal`, captures, logs), in no tmux buffer and not in the transcript folder; a link in that folder is
    removed and its target stays; a pane process that does not end, a failing `post_destroy`, a file that cannot be removed and
    a held checkpoint each leave the row, are named in the output and are finished by a second call once its cause is gone; a
    late `Stop` hook leaves no marker; a resume during the erase and after an unfinished one is refused, also with the lease
    statement of `cfd09c6228a`; a stopped row whose pane still runs is killed.
- **R586 (erase in the TUI).** The `dd` confirm of one session offers erase beside the purge choice of today, says that there is
  no undo, and needs its own key, so a habitual confirm never erases. A failure shows what is left. The bulk delete does not
  offer it. Test: one scenario erases a session, one cancels, and one shows a failure.

### Around it

- **R587 (one migration, and a move).** All new columns and triggers come in one migration, schema 24. A session moved to
  another profile keeps its wrapper and the sensitive mark, and its transcript folder by its id. The unfinished row that a move
  writes first holds no last message and no crash tail; the step that finishes the move copies them from the source, so a
  cut-short move leaves no second copy for an erase to miss. Tests: the migration from 23 keeps the rows; a moved wrapped
  session resumes through its wrapper and `read` still finds its transcript; a move cut short leaves neither text at the target,
  and a finished one brings both; deleting the unfinished row runs no `post_destroy`.
- **R588 (documentation and skill).** `docs/wrapper.md` explains the wrapper, the channel, the transcript folder, `--sensitive`
  and `--erase`, with one sample `docker run` wrapper script. The script mounts the session's working folder, the channel and
  the transcript folder, never deck's home or the agent's host home, and it refuses to start when the working folder, with links
  resolved, is, contains or lies in one of those or is the user's home; it passes the two `DECK_*_DIR` variables as their inside
  paths, runs as the calling user and names the container after `DECK_SESSION_ID`. The container removes itself when it ends, so
  a resume can use the name again, and a sample `post_destroy` removes one that is left and succeeds when there is none. Test:
  the script runs with a fake `docker` on PATH that records its arguments, which hold exactly those mounts and end with the
  agent's argument list unchanged, and refuses the user's home as the working folder, also through a link. The bundled skill
  names the new options, and says that an agent erases a session only when the user asks; its own tests pass.
- **R589 (unwrapped sessions stay as they are).** For a session with none of the new options, the pane's argument list, the
  hooks, the exported environment and the transcript lookup are the same as at `cfd09c6228a`. Test: the existing tests of these
  four pass unedited, except that `TestPaneVariablesAreTheClosedList` gains the two new variables, which like the others never
  reach another session through the tmux server; and one test checks that no `DECK_CHANNEL_DIR` or `DECK_TRANSCRIPT_DIR` is
  exported.

### CI

- **R590 (a new flaky test is noted, not chased).** A flaky test that is not protected (R591) is written to the run
  artifact `flaky-tests.md` with the build and the failure message. It is not a task and not a blocking ground, and no GitHub
  issue is opened or closed. A **regression** is this run's defect: an unchanged test that fails because of a commit of this
  run, which shows as a failure that repeats at this run's head and not at `cfd09c6228a`, or that the failure message ties to
  the change.
- **R591 (CI is green at the final head).** The **protected tests** are the tests this run wrote, the tests whose own
  scenario or test function differs between `cfd09c6228a` and the final head, and any test that shows a regression.
  A test that only uses a changed shared helper is not protected, unless it shows a regression. The last two tasks, both
  `sweep: true`, run at one `origin/main` head and commit nothing:
  1. **Push build.** The full push build of that head is `SUCCESS`, and its flaky files name no
     protected test. A protected test that failed or was retried re-opens its task, also when the build is `SUCCESS`.
     When the build fails **only on other** tests, they are noted by R590 and one more full build runs at the same sha.
     If that one also fails only on other tests, this step is satisfied.
  2. **Extended build.** Trigger **one** extended build, and judge it against the protected tests.
     - `SUCCESS` with `stability: 3/3 passed` and none of them failing or retried satisfies this step.
     - One of them failing or retried re-opens its task.
     - A failure that names **only other** tests is noted by R590, and **one** more extended build is triggered at the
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

1. R587 and R580, the migration with all columns and triggers, and the carried columns of a move.
2. R579, the create path and the verb. It depends on 1.
3. R579, resume, restart, the create form and the editor. It depends on 2.
4. R581 and R582, the channel's folder, the reader and its limits. It depends on 2.
5. R581, the hook command, and the status, `wait` and `send --wait-turn` scenarios. It depends on 4.
6. R583, the folder and the lookup. It depends on 2.
7. R583, the scenarios of `read`, `resume` and `wait`, and the moved session of R587. It depends on 3, 5 and 6.
8. R584. It depends on 1 and 4.
9. R585, the service. It depends on 4, 6 and 8.
10. R585, the verb and its scenarios. It depends on 9.
11. R586. It depends on 9.
12. R588 and the test of R589. It depends on 7 and 10.
13. The two sweep tasks, which depend on all the others.

A stuck task never holds up a task that does not need it.

## Not in scope

Running a container, an image, a network or a resource limit by deck; a credential broker; a wrapper in a template or a profile default; hooks
from inside for kinds other than Claude; following `/clear` or `/resume` typed inside a wrapped session; choosing the place of a transcript folder; changing a wrapper; erasing several
sessions in one call; erasing by a timer; clean-up of what a wrapper left; a trial with real Docker (the operator does one by hand after the run);
any other open backlog item.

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
- **The lists in this document are closed**: the places of R581 and R583 that take in events and look for transcripts, the limits and the tests of R582, the
  steps and the tested failures of R585. An addition to one is a residual note.
- **The tests R582 and R583 name are the whole proof about hostile input.** Another input is a residual note, unless it changes another
  session, makes deck read or remove a file outside the folder, or runs a program.
- **The tests R585 names are the whole proof about erasing.** Another interleaving or another place is a residual note, unless message text of
  the erased session is left in a place R585 lists and the call returned 0.
- **The stress recipes are the whole proof of determinism.** A failure under a load shape or repetition count they do
  not use is a residual note.
- A failure of a test that is not protected (R591) is never a blocking ground. A regression (R590) is one.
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

  A red build that names a protected test (R591) goes back to that task.
  A red build that names only other flaky tests is noted by R590. A build broken by a commit of this run is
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
- **No new required contract field** in a hook or event payload. **No schema change except the one migration of R587.**
- **No gate loosened** (`ci/quality.json` only tightens; the CRAP ceiling holds).
- **The existing kinds behave identically**, except where a requirement above names the change.
- **Deck never writes an agent's own state** (`~/.claude`, `~/.codex`, `~/.copilot`, `~/.qwen`, `~/.gemini`), and no
  trust or permission is granted on the user's behalf, except the option a caller names to `-ctl answer`. Two
  things stay as they are: deck's own skill copies are installed and updated, and a transcript the user chooses to purge
  or erase (R585) is deleted.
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

220 iterations, 3 approaches, 36 h wall clock, 120-minute iteration cap. Peer plan review and peer verdict gate on.
Vigilant, router task selection, no reflect. Docker access for the sibling toolchain. Host networking (Jenkins is
tailnet-only).
