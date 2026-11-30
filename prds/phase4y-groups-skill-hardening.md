# Phase 4y — groups from `-ctl` and the `n`/`i` dialogs, a bundled agent skill, and the open security LOWs

## What the operator gets

1. `deck -ctl group list|new|rename|delete|move` manages a profile's groups and moves sessions between them from a
   script, through the same store paths as the TUI. `-ctl new --group X` creates `X` when it does not exist yet.
2. In the TUI, the create dialog (`n`) and the move dialog (`i` → `g`) offer "+ new group…", so a chat can go into
   a group that does not exist yet without a trip to settings.
3. `deck -ctl install-skill` installs a generic agent skill, bundled in the binary, that teaches an agent inside deck
   to start, drive and watch sibling sessions. An installed, unmodified copy is kept current when deck starts.
4. `-ctl` output can no longer carry terminal escapes from an agent, a name cannot impersonate a `#<id>`, a glob in
   a Codex conversation id cannot select another rollout, and the open release-path LOWs are closed.

## Issues in scope

**#144, #145, #143, #140, #141, #142, #139, #146, #129, #130, #131, #132, #136, #137** (read each in full). Where
this PRD and an issue differ, this PRD wins; where an issue left a choice "open for design", the Design section
below makes it. **Not in scope:** answering a `waiting` prompt from ctl, any network or remote control, a daemon,
multi-profile views, group ordering or colours from ctl, the ralphd-process issue #147, and any other open issue.

Code to follow (symbols as of `439e71766dc`; drift is expected and is not a finding — if a reference has drifted,
find the current site and carry on): `cmd/deck/ctl_*.go` (`ctl_group.go`: `resolveCtlGroup`, `findCtlGroup`;
`ctl_new.go`; `ctl_list.go`; `ctl_read.go`; `ctl_lifecycle.go`, the delete prompt), `internal/store/group.go`
(`validateGroupName`, `CreateGroup`, `RenameGroup`, `DeleteGroup`, `ListGroups`), `internal/store/store.go`
(`SetSessionGroup`, `GetLastCreateGroup`/`SetLastCreateGroup`, the `collapsed_groups` ui_state key),
`internal/tui/rename.go` (the move-group dialog), `internal/tui/tui.go` (`cycleCreateGroup`, `pickCreateGroup`,
`persistLastCreateGroup`), `internal/tui/settings.go` (group editing and delete-with-members),
`internal/agent/name_sanitise.go` (`stripEscapes`, `stripControl`), `internal/agent/transcript_id.go`
(`safeConversationID`), `internal/agent/codex.go` (rollout lookup), `internal/service/reconcile.go`
(`ReconcileWithin`, `passBudgetSpent`), `internal/tui/update_install.go` (`immutableSentence`), `install.sh`,
`Jenkinsfile.release`, `ci/run.sh`, `ci/jenkins-report.sh` (`esc`, `inline`), `docs/ci.md`, and SPEC.md §3.4 (the
`-ctl` section), §6, §8, §11, §11.4 and §11.5.

## Design (binding)

### Groups from `-ctl` (#144)

- **Verbs**, under `deck [profile] -ctl group <sub>`; `-ctl help` lists `group`, and `-ctl group --help` and
  `-ctl group <sub> --help` print usage and exit 0. An unknown or missing subcommand is exit 2.
  - `group list [--json]`: every group row, empty ones included, in the sidebar's order, then `default`, each with
    its member count (non-tombstoned sessions). `--json` is an array of `{"id","name","members"}`; `default` is
    `{"id":null,"name":"default","members":N}`.
  - `group new NAME [--strict] [--json]`: creates `NAME` → exit 0, stdout `created group "NAME"`. A name that
    already exists (case-insensitively) → exit 0 with `group "NAME" exists`, or exit 4 with `--strict`. `--json`:
    `{"id","name","created":true|false}`.
  - `group rename OLD NEW [--json]`: renames through `RenameGroup`. A case-only change (`shells` → `Shells`) works.
    `NEW` held by another group → exit 4. `OLD` missing → exit 3.
  - `group delete NAME [--move-to-default | --delete-sessions] [--yes] [--json]`: an empty group is deleted with no
    flag. A group with members and neither flag is **refused with exit 4, nothing changed**, and stderr lists the
    members. `--move-to-default` sets every member's group to NULL (running ones keep running) and deletes the row.
    `--delete-sessions` deletes each member through `-ctl delete`'s own path (stop, tombstone, the same restore
    window), then the row; it needs `--yes` when stdin is not a terminal (otherwise exit 2), and on a terminal
    without `--yes` it prints the members and asks `delete group "NAME" and its N sessions? [y/N]`. `NAME` missing →
    exit 3. Giving both flags is exit 2.
  - `group move <session|#id>... NAME [--strict] [--json]`: moves each session into `NAME` through `SetSessionGroup`,
    whatever its status, without touching its pane or process. `NAME` of `default` or `""` ungroups. A missing `NAME`
    is created (lazy, as below) unless `--strict` (exit 2). Moving into the current group succeeds and changes
    nothing. If any named session does not exist, exit 3 and **nothing moves**. `--json`: an array of
    `{"id","name","from","to","group_created"}` (`from`/`to` are group names, `"default"` for NULL).
- **`default` is not a row.** `group new default`, `group rename default X`, `group rename X default` and
  `group delete default` are exit 2.
- **One name validator.** `store.validateGroupName` stays the single rule for settings, both dialogs and `-ctl`. It
  additionally refuses a name whose first character (after trimming) is `-` or `#`. An invalid name is exit 2.
- **Lazy creation on `new --group NAME`.** A missing `NAME` is created, then the session is created in it. stderr
  says `created group "NAME"`, and `--json` gains `"group_created": true|false`. `--group-strict` restores today's
  behaviour (unknown group → exit 2, nothing created). Two creators racing on one name: the UNIQUE constraint
  decides and the loser uses the existing row (lazy) or reports exists (`group new`); never an error exit for the
  race.
- **Rename and collapse state.** `collapsed_groups` is keyed by group id (store.go), so a rename keeps a group's
  collapse state; a test proves it. `DECK_SESSION_GROUP` is a launch snapshot and `show --json`'s `group` is live;
  SPEC states both.
- **An open TUI** shows groups created, renamed or deleted, and sessions moved, by `-ctl` at its next reload, with
  no restart. If the create dialog's remembered "last group" was deleted, the dialog falls back to `default`.
- **Audit.** Each changing `group` subcommand writes one `events` row of kind `ctl.group.<sub>` (for `move`, one per
  moved session, on that session) and one audit-log line, like the other ctl verbs. `list` writes nothing.

### "+ new group…" in the TUI (#145)

- The create dialog's Group picker and the `i` → `g` picker gain a `+ new group…` option, placed last, after
  `default` and the existing groups. Choosing it opens an inline name input in the same dialog: Enter accepts, Esc
  returns to the previously selected option. It is a text-entry state, so §11.5's literal-character rule applies.
  It is clickable like the other options (§11.8).
- **Created on confirm.** The group row is written only when the dialog itself is confirmed (session created, or
  move applied). Esc at the name input, or cancelling the dialog, leaves no group behind.
- A typed name matching an existing group case-insensitively selects that group, with the hint `existing group`.
  A name the validator refuses shows its error inline and cannot be confirmed.
- If the group was created elsewhere between typing and confirming, confirm joins it. If a group the picker showed
  was deleted elsewhere before confirm, confirm recreates it lazily under the same name.
- The create dialog's "last group created into" then remembers the new group. The footer and the `?` overlay name
  the new option.

### The bundled skill and `-ctl install-skill` (#143)

- **The skill** is `internal/skill/deck/SKILL.md` (or the nearest fitting path), embedded with `go:embed`, named
  `deck`. It is generic: no personal trackers, hosts, operator names or references to anyone's instruction files.
  It covers the six base scenarios of #143 (own context via `DECK_SESSION_*` and `-ctl show "#$DECK_SESSION_ID"
  --json`; inheriting profile, agent, group, permission and cwd; naming in the siblings' style; the three modes and
  the self-contained first message; background `wait --json` and acting on each outcome; never stopping or deleting
  a child unasked). It uses `group list` and lazy `--group`. It says plainly that `-ctl` does more and that
  `deck -ctl help` and `deck -ctl <verb> --help` are authoritative; any flag list in it is marked as a snapshot.
- **The command:** `deck [profile] -ctl install-skill [--agent KIND]... [--project [DIR]] [--force] [--check]
  [--print] [--json]`.
  - Targets, user-global by default: Claude `$CLAUDE_CONFIG_DIR` else `~/.claude` → `skills/deck/SKILL.md`; Codex
    `$CODEX_HOME` else `~/.codex` → `skills/deck/SKILL.md`; Pi `~/.pi/agent/skills/deck/SKILL.md`; Copilot
    `$COPILOT_HOME` else `~/.copilot` → `skills/deck/SKILL.md`. With no `--agent`, each agent whose home directory
    exists is a target and the others are reported `skipped-no-home`. A named `--agent` whose home is missing is
    exit 1. `shell` is not a target (exit 2 if named).
  - `--project [DIR]` writes into the repository instead (DIR, default the git root of the cwd; not in a repository
    and no DIR → exit 2): `.claude/skills/deck/SKILL.md`, `.codex/skills/deck/SKILL.md`,
    `.pi/skills/deck/SKILL.md`, `.github/skills/deck/SKILL.md` for the selected agents (all four when no `--agent`).
  - `--print` writes the stamped SKILL.md to stdout and installs nothing.
  - `--json`: an array of `{"agent","path","action"}`, action one of `installed`, `updated`, `unchanged`,
    `refused-modified`, `skipped-no-home`.
- **Stamp.** The installed file's frontmatter carries `metadata:` with `deck_version: <binary version>` and
  `deck_hash: sha256:<hex of the bundled body>`. A copy is **unmodified** when the sha256 of its body (everything
  after the frontmatter) equals its own `deck_hash`. Re-running leaves an identical copy alone (`unchanged`),
  replaces an unmodified stale one (`updated`), and refuses a modified one (`refused-modified`, exit 8) unless
  `--force`. `--check` installs nothing and exits 8 if any target copy is stale or modified, 0 otherwise. Exit 8 is
  new and belongs to `install-skill` only; SPEC's exit-code table lists it.
- **Auto-update on TUI start.** When the TUI starts, for each user-global target, and each project target under the
  cwd's git root, that holds an unmodified copy whose `deck_hash` differs from the bundled body, deck rewrites it
  and shows one footer note. It never creates a copy where none exists and never touches a modified one. Config key
  `[skill] auto_update = false` turns it off. A failure to write is a footer note, never a startup failure.
- **Truthful by test.** A test parses every `deck -ctl …` invocation and every `--flag` the bundled skill names and
  fails if a verb or flag does not exist in the real parsers.

### Hardening (#140, #141, #142, #139, #146)

- **#140.** In human output, `read`, `new --wait --print` and `list`/`show` pass agent text and names through
  `stripControl(stripEscapes(…))`, keeping `\n` and `\t` for `read`'s text. `--json` stays byte-exact. Names given
  to rename (TUI and ctl) and names taken from the cwd basename are sanitised the same way before they are stored.
- **#141.** No stored session name starts with `#`: a name adopted from an agent title, renamed, or given at create
  has its leading `#` characters removed (and the existing blank-name fallback applies if nothing is left). A
  user-given `--name` or ctl `rename` starting with `#` is exit 2 instead.
- **#142.** `safeConversationID` refuses `*`, `?`, `[` and `\` as well, so such an id is never stored, and the Codex
  rollout lookup compares with a plain suffix match (`-<id>.jsonl`) instead of `filepath.Match`.
- **#139.** Same-millisecond ties between a pre-prompt capture and the turn's own scoped probe pair are broken in
  favour of the scoped pair, so the forced-timing repro in the issue ends idle. Existing post-prompt and
  same-millisecond Stop controls stay green.
- **#146.** The terminal prompt reads `delete "<name>"? [y/N]`. The two scenarios that pin the period are rewritten
  to the question mark in the same commit; behaviour is unchanged.

### Release path and the older LOWs (#129, #130, #131, #132, #136, #137)

- **#129.** For a `DECK_UPDATE_URL` mirror with `DECK_REQUIRE_IMMUTABLE=0`, the ctrl+u confirmation says the mirror
  is checked against its own `checksums.txt` only, and does not say GitHub is asked anything. The GitHub opt-out
  wording is unchanged.
- **#130.** `install.sh` resolves `latest` to a tag, queries `https://api.github.com/repos/n-orlov/deck/releases/tags/<tag>`,
  and refuses (non-zero exit, nothing installed) unless the release reports `"immutable": true`. An explicit
  `DECK_REQUIRE_IMMUTABLE=0` skips the check with a warning, matching `deck update`.
- **#131.** `deck/release` builds against a fresh per-build cache volume (`DECK_CI_CACHE_VOLUME=deck-release-$BUILD_NUMBER`),
  removed in a `post { always }` step. docs/ci.md states that `deck/ci` PR discovery must stay off.
- **#132.** `Jenkinsfile.release` never puts the token in a command's argv: the tag check passes it through the
  environment (an `http.extraHeader` from an env var via `GIT_CONFIG_*`, or `gh api` with `GH_TOKEN` in the env).
- **#136.** `ReconcileWithin` classifies a pass error as running out of the bound only when it is timeout-shaped
  (`context.DeadlineExceeded`, the bounded begin's SQLite busy error, or the tmux child's `signal: killed`). Any
  other error at the deadline fails the hook (exit 1).
- **#137.** `esc()` in `ci/jenkins-report.sh` also escapes `"` and `'`.

## Requirements

Each requirement is a behaviour plus the tests that prove it. Tests are Go tests and Gherkin scenarios against the
real binary with the fake agents (R8), and shell tests for scripts where the repository already has a pattern for
them. Each fails on `439e71766dc`. Each task updates SPEC.md for the behaviour it ships, in the same commit (R469).

### Part A — groups from `-ctl` (#144)

- **R446 (validator).** `validateGroupName` also refuses a leading `-` or `#`, and settings, both TUI dialogs and
  `-ctl` all call it. Tests: a table test over the refused and accepted names; a settings test that a `#x` name is
  refused there too.
- **R447 (`group list`, `new`, `rename`).** As designed. Tests: `cmd/deck` tests for list (empty group present,
  counts, `default` entry, JSON shape), new (created, exists, `--strict` → 4, `default` → 2, invalid → 2), rename
  (plain, case-only, clash → 4, missing → 3, `default` either side → 2), and a test that a renamed group keeps its
  collapse state.
- **R448 (`group delete`).** Tests: empty group deleted with no flag; non-empty refused → 4 with nothing changed;
  `--move-to-default` with a running member leaves it running (same pane id and pid) and ungrouped;
  `--delete-sessions --yes` with a running member tombstones it through the `-ctl delete` path; `--delete-sessions`
  without `--yes` on a pipe → 2; both flags → 2; missing → 3. One scenario in `features/ctl_groups.feature` for the
  running-member cases.
- **R449 (`group move`).** Tests: a running and a stopped session moved in one call into a named group, the running
  one's pane id and pid unchanged, `show --json` reporting the new group straight after; ungroup with `default`;
  lazy creation of a missing group (and `--strict` → 2); moving into the current group is a no-op; one missing
  session among several → 3 with nothing moved; the JSON shape. Scenario in `features/ctl_groups.feature`.
- **R450 (lazy `new --group`).** Tests: `new --group NOSUCH` creates the group and the session, prints
  `created group "NOSUCH"` on stderr, and sets `group_created` true in JSON; an existing group sets it false;
  `--group-strict` with an unknown group → 2 and nothing created; the existing R434 group tests rewritten to the new
  rule in the same commit.
- **R451 (audit and an open TUI).** Each changing `group` subcommand writes its `ctl.group.<sub>` event(s) and audit
  line; `list` writes none. With a TUI open, a group created, renamed, deleted and a session moved by `-ctl` appear
  after its reload, and a deleted remembered create group falls back to `default`. Tests: one scenario with a TUI
  client and ctl alongside it, plus an events assertion.

### Part B — "+ new group…" in the TUI (#145)

- **R452 (create dialog).** Tests (scenarios in `features/`): `n` → Group → `+ new group…` → `research` → create
  makes a session in the new group `research`; Esc at the name input and Esc at the dialog both leave no group row;
  typing `Shells` when `shells` exists joins it with the `existing group` hint; an invalid name shows the validator's
  error and blocks confirm; the next `n` defaults to `research`.
- **R453 (move dialog and races).** Tests: `i` → `g` → `+ new group…` → name moves the session into the new group;
  Esc creates nothing; a group created by `-ctl` between typing and confirm is joined; a shown group deleted by
  `-ctl` before confirm is recreated. Plus a test that the option is clickable and that the `?` overlay lists it.

### Part C — the bundled skill (#143)

- **R454 (skill and `--print`).** The embedded skill with the content described, and `install-skill --print`.
  Tests: `--print` output starts with frontmatter naming `deck` and carrying `deck_version` and `deck_hash`; the
  body contains no string from a deny-list (`wisent-owl`, `Village Hall`, `vh `, `AGENTS.md`, `CLAUDE.md`, `bao`,
  `ralph`); the truthfulness test over verbs and flags described above, with a negative control (a fixture naming
  `--no-such-flag` fails it).
- **R455 (install targets).** Tests with temp homes: no `--agent` installs into the Claude and Codex homes that
  exist and reports Pi and Copilot `skipped-no-home`; env overrides (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`,
  `COPILOT_HOME`) are honoured; a named missing agent → 1; `--agent shell` → 2; `--project` writes into the repo's
  paths and nothing into the homes; `--project` outside a repo with no DIR → 2; the JSON shape.
- **R456 (stamp, update, check, force).** Tests: re-run → `unchanged`; a copy stamped by an older body → `updated`;
  a hand-edited copy → `refused-modified`, exit 8, file untouched; `--force` replaces it; `--check` → 8 for stale
  and for modified, 0 when current, and writes nothing.
- **R457 (auto-update on TUI start).** Tests: TUI start rewrites an unmodified stale copy and shows the footer note;
  leaves a modified copy and an absent copy alone; does nothing with `[skill] auto_update = false`; an unwritable
  target is a footer note and the TUI still starts.

### Part D — ctl hardening (#140, #141, #142, #139, #146)

- **R458 (#140).** Tests: a fake agent reply carrying OSC 52, OSC 8, a title change and a CSI clear prints none of
  them through `read` and `new --wait --print`, keeps its newlines and tabs, and is byte-exact under `--json`; a
  session renamed (TUI and ctl) to a name with escapes and a cwd basename with control characters are stored
  sanitised, and `list`/`show` print them clean.
- **R459 (#141).** Tests: an agent-adopted title `#7` is stored without the `#`; ctl `rename x '#7'` and
  `new --name '#7'` → 2; a script-style `list --json | name → delete --yes` round trip deletes only the session it
  named.
- **R460 (#142).** Tests: `safeConversationID` refuses each of `* ? [ \`; a hook `session_id` of `*` stores no
  conversation id; with two rollouts in a fixture `~/.codex`, the lookup for one id never returns the other.
- **R461 (#139).** Test: the deterministic same-millisecond repro from the issue ends idle (exit 0) 3 of 3, with
  the existing post-prompt and same-millisecond Stop controls still green.
- **R462 (#146).** The two delete-prompt scenarios assert `delete "ask"? [y/N]`.

### Part E — release path and older LOWs (#129, #130, #131, #132, #136, #137)

- **R463 (#129).** Test: the confirmation text for a mirror plan under `DECK_REQUIRE_IMMUTABLE=0` names the mirror's
  own checksum as the only check and does not contain "GitHub is asked"; the GitHub opt-out text is unchanged.
- **R464 (#130).** Test: `install.sh` run against a local stub of the GitHub API refuses a release reporting
  `"immutable": false` (non-zero, nothing installed), installs one reporting `true`, and skips the check with a
  warning under `DECK_REQUIRE_IMMUTABLE=0`.
- **R465 (#131, #132).** `Jenkinsfile.release` uses the per-build volume and removes it, and puts no token in argv;
  docs/ci.md states the PR-discovery rule. Test: a repository test (Go or shell, wherever the existing Jenkinsfile
  checks live) that fails if `Jenkinsfile.release` contains `${GH_TOKEN}@` or `${GH_USER}:` inside a URL, or sets
  `DECK_CI_CACHE_VOLUME` to the shared `deck-go-cache-jenkins`. The live proof is the operator's next release.
- **R466 (#136).** Test: a non-timeout error injected at the pass deadline makes `deck _hook` exit 1 and is not
  logged as "skipped"; each of the three timeout-shaped errors at the deadline still exits 0.
- **R467 (#137).** Test: `inline()` on `https://a"onfocus=alert(1)` emits no unescaped `"` inside the `href`.

### Part F — spec and sweep

- **R469 (spec).** SPEC.md describes in present tense: the `group` verbs, lazy creation and `--group-strict`, the
  validator's rules, `install-skill` with its targets, stamp, exit 8 and auto-update, the `[skill]` config key, the
  "+ new group…" option in §11/§11.4, the output sanitising and the `#` rule, and the corrected delete prompt. No
  sentence in SPEC.md contradicts the code. This work is done inside each task that changes behaviour, never in a
  separate docs-only task.
- **R470 (the sweep).** The last three tasks, in the order given in Standing rules, all at one `origin/main` head,
  each `sweep: true`, committing nothing.

Pre-split into tasks at plan time: R446; R447; R448; R449; R450; R451; R452; R453; R454; R455; R456; R457; R458;
R459; R460; R461; R462; R463; R464; R465; R466; R467; then the three sweep tasks. Dependencies: R447–R450 after
R446; R451 after R447–R450; R452 and R453 after R446; R454 after R450 (the skill uses lazy `--group` and
`group list`); R455 after R454; R456 after R455; R457 after R456. The rest are independent. Each task's SPEC edits
are R469's share for that task.

## Materiality rubric

Reject only on substance:

- a requirement's behaviour is absent or wrong in the live code;
- a test the requirement names is missing, red, or asserts the opposite of the requirement;
- the spec contradicts the live code;
- a secret is exposed.

Everything else verifies, with the gap recorded as a residual note: wording, form, provenance, process, and
**any number or claim in prose outside the spec** (commit messages, notes, issue comments, run artifacts). Prose
outside the spec is never a blocking ground.

**Normal path, not contrived races.** A finding blocks only if the behaviour breaks on a path a user or script
actually takes. A failure that needs sub-millisecond ordering, an injected I/O delay, a process killed between two
specific statements, or two concurrent writers beyond the UNIQUE-constraint case named above is **not** blocking:
it verifies with a residual note, and the run files it as a GitHub issue. (#139 is in scope because its regression
is deterministic; its fix does not open a hunt for further timing races.)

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
  the Suite stage (an agent provisioning failure, or an API 5xx) is not judged; trigger another. The Jenkins agent
  is shared with other projects: a build queued "waiting for next available executor" is waiting, not failing.
- **The release job is not this run's to trigger.** `deck/release` runs only when the operator asks. R465 is
  proven by its repository test; never dispatch `deck/release`, not even with `DRY_RUN=true`.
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
  the sweep is stale and re-runs. A stale sweep is never process. Closing each in-scope issue is a comment naming
  the swept sha and the covering test, written after the sweep, never a tracked file.
- **Escape hatch.** A requirement the run proves contradictory or impossible (for example, an agent CLI whose skill
  location is not the one stated above — re-check Copilot CLI's; if it differs, follow the CLI, say so in the commit
  message and SPEC, and that is not a finding) is petitioned with the evidence, never silently dropped. Review
  adjudicates the petition. A bound the run proves wrong is petitioned with measurements, never raised in a commit.
- **Engine defects to avoid by hand.** The engine cannot be patched by this run:
  - every requirement here names its finite cases, and so must the tasks;
  - do not signal COMPLETE while tasks are pending;
  - when an approach ends in review, read the findings before replanning;
  - after any cure pass, check `tasks.json` for a task that depends on itself and repair it by steer;
  - when replacing a sweep task, keep `sweep: true` on its replacement.

## Non-negotiables

- **No weakened test.** A test pinning behaviour this phase changes (R434's unknown-group exit 2, the delete
  prompt's period, a name that may now start with `#`) is rewritten in the same commit, naming the covering test it
  becomes. Nothing else about the suite is retired, skipped or wrapped in a retry.
- **No raised timeout, budget, worker count or per-test bound.** The 500 ms frame waits, the hook bounds, the
  75-process spawn budget and the stability run count of 3 stay as they are.
- **No new required contract field** in a hook or event payload deck receives from an agent. **No schema change**:
  groups, `group_id`, ui_state and events already carry everything here.
- **No gate loosened and no exception added** (`ci/quality.json` only ever tightens; the CRAP ceiling holds).
- **Existing behaviour is identical** except where a requirement names the change. In particular `deck`,
  `deck <profile>`, `deck new …`, `deck update`, `--profiles`, `--version`, `_hook` and every existing `-ctl` verb
  behave exactly as before, apart from lazy `--group`, the sanitised human output, the `#` rule and the prompt's
  question mark.
- **No message text, pane text or secret** is written to a log line, an event or a golden file outside a test's
  own fixture.
- **No daemon and no listener.** Every ctl call is a short-lived process against the profile's `state.db` and tmux
  socket. The auto-update writes only skill files that already exist.

## Budget

500 iterations, 3 approaches, 48 h wall clock, 120-minute iteration cap. Peer plan review and peer verdict gate
on, vigilant, router task selection, Docker access for the sibling toolchain, host networking (Jenkins is
tailnet-only).
