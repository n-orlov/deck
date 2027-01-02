[![build](https://int21h.mooo.com/jenkins-static/deck/ci/main/build.svg)](https://jenkins.wisent-owl.ts.net/job/deck/job/ci/job/main/lastCompletedBuild/)
[![tests](https://int21h.mooo.com/jenkins-static/deck/ci/main/tests.svg)](https://jenkins.wisent-owl.ts.net/job/deck/job/ci/job/main/lastCompletedBuild/Allure/)
[![coverage](https://int21h.mooo.com/jenkins-static/deck/ci/main/coverage.svg)](https://jenkins.wisent-owl.ts.net/job/deck/job/ci/job/main/lastCompletedBuild/CI_20summary/)
[![quality](https://int21h.mooo.com/jenkins-static/deck/ci/main/quality.svg)](https://jenkins.wisent-owl.ts.net/job/deck/job/ci/job/main/lastCompletedBuild/CI_20summary/)
[![license](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)
[![Go version](https://img.shields.io/badge/go-1.25.0-00ADD8)](go.mod)

# deck

TUI session manager for CLI coding agents (Claude Code, pi, Codex CLI, Copilot CLI, Qwen Code, Antigravity CLI, plain shell) on tmux.
Named sessions, durable conversations, resume on demand.

## Install

```sh
curl -fsSL https://raw.githubusercontent.com/n-orlov/deck/main/install.sh | sh
```

Or ask your coding agent: *install deck following https://github.com/n-orlov/deck/blob/main/INSTALL-AGENT.md*.
The [agent guide](INSTALL-AGENT.md) runs the same steps one command at a time, and also checks the release is
immutable.

- Installs to `~/.local/bin/deck`. Override: `DECK_INSTALL_DIR`, `DECK_VERSION=vX.Y.Z`, `DECK_REQUIRE_IMMUTABLE=0` (see below).
- Verifies the download against the release's `checksums.txt` (SHA-256); a mismatch aborts with
  nothing installed.
- Refuses a release GitHub does not report as immutable (the top-level `"immutable": true` from the release API, read before
  anything is downloaded; `latest` is resolved to a tag first), with nothing installed. `DECK_REQUIRE_IMMUTABLE=0`
  skips the check with a warning, leaving the checksum as the only check.
- Requires **tmux >= 3.2**. Agents (`claude`, `pi`, `codex`, `copilot`, `qwen`, `agy`) only appear if they are on `PATH`.
- Linux and macOS, amd64 and arm64. **No Windows** (needs tmux) -- use WSL.
- Check: `deck --version`. Update: `deck update` (or rerun the same line). `deck update --check` only reports whether a newer release exists, and `deck update --version vX.Y.Z` pins a release (a downgrade is allowed). It verifies the archive's SHA-256 checksum against the release's `checksums.txt` (releases carry no build attestation, so the checksum is the integrity check). Before downloading, it also asks the GitHub release API whether the release is an immutable release, and by default refuses one that is not confirmed immutable, with nothing installed: every release up to v0.2.18 (so `deck update --version v0.2.18` is refused), any release from a `DECK_UPDATE_URL` mirror (it has no release API), and any release the API could not confirm (offline, rate-limited). `DECK_REQUIRE_IMMUTABLE=0` opts out: such a release then installs with a note, on the checksum alone. Only the exact value `0` opts out; anything else keeps it required. The `ctrl+u` confirmation in deck says which will happen before it runs. It refuses a dev build, a package-managed install (Homebrew, apt, Nix, snap) and an unwritable directory, and a staged binary whose embedded version is not the release tag. Restart a running deck afterwards. A profile named `update` is opened with `DECK_PROFILE=update deck`.

## Run

```sh
deck
```

Deck opens on the session (or group) that was selected when it was last quit; if that session is gone, on its neighbour in the same group, or on the group itself when no neighbour is left.

When a Claude Code or Qwen Code conversation that had a message is no longer there (its transcript is gone), deck does not replace it with a blank one without a yes: `r` and `R` ask first and only `y` starts it, `deck -ctl resume` exits 4 until it is given `--fresh`, and `deck -ctl send --resume` exits 4 and sends nothing.

`deck help` (or `deck --help`, `deck -h`) prints the forms of the command line. A profile named `help` is opened with `DECK_PROFILE=help deck`.

`deck work` opens the profile `work`, a separate deck, and asks before it creates one that does not exist. Without a terminal it refuses instead; a script creates the profile with `deck --create-profile work`. `deck -ctl show`, `read`, `send`, `wait`, `prompt`, `answer`, `resume`, `stop`, `rename` and `delete` reach a session of another profile as `<profile>/<name>` or `<profile>/#<id>` (`deck -ctl send work/api "run the tests"`); a `<profile>/<name>` that is also the whole name of a session in the call's own profile is refused as ambiguous.

`deck -ctl move <session>... --to-profile work` takes stopped sessions to another profile (`deck work -ctl move … --to-profile default` brings them back): the same sessions with their conversation, cwd, permission and launch settings, in a group of the same name, or the one `--group` names. `deck -ctl move --from-group NAME --to-profile work` takes every session of a group, archived ones included, and leaves the empty group behind. A running session is refused, and with `--from-group` it refuses the whole group; stop it first. Nothing of the session is torn down on the way: no `post_destroy`, no event hook, the transcript stays where it is, and events and bookmarks stay behind. If the new profile's environment would not find the conversation, deck says so.

| key | action |
|-----|--------|
| `n` | new session (shell / claude / pi / codex / copilot / qwen / agy) |
| `↵` | interactive mode in the preview; `Ctrl+Q` leaves |
| `a` | full tmux attach |
| `r` / `x` / `u` | resume / kill / undo |
| `,` | settings |
| `?` | all keys |
| `q` | quit |

Update check: once a day deck asks GitHub for the latest release tag, so it can say a newer one exists; a deck left open rechecks daily, so it notices a release without a restart. That one request is deck's only network use; it sends nothing but the request itself (no telemetry, no identifiers). Set `update_check = false` in `config.toml` (or `DECK_UPDATE_CHECK=0`, or the toggle in settings `,`) to disable it and deck makes no outbound request. `auto_update = true` (default false) implies the check and installs a newer release it finds, verified like `deck update`, with no prompt; deck never restarts itself, so restart it to run the new version. Where the install would be refused (unwritable directory, package-managed prefix, `dev` build) nothing is downloaded and the footer says why. The answer is cached in `update-check.json`, shared by all profiles (SPEC §4).

Config: `~/.config/deck/config.toml`. State: `~/.local/share/deck/`. tmux socket: `tmux -L deck`.

## Themes

Nine built-in themes, chosen with `[ui] theme` in `config.toml`, in settings (`,`) or live
from the `t` picker: `empire` (default), `daylight`, `parchment`, `matrix`, `cobalt`,
`gruvbox-dark`, `solarized-dark`, `amber` and `high-contrast`. Your own live in
`~/.config/deck/themes/*.toml` (see SPEC.md §11.6).

## Event hook

One script gets told when a session needs you. Set it in `config.toml`, then turn it on:

```toml
event_hook = "/home/me/bin/deck-notify"
event_hook_default = true
event_hook_events = ["waiting", "error", "ended"]
event_hook_timeout = 3
```

deck runs `script <kind> [fixed args]` (`started`, `resumed`, `waiting`, `idle`, `error`, `ended`,
`killed`) with `DECK_SESSION_*`, `DECK_EVENT_KIND`, `DECK_EVENT_REASON`, `DECK_EVENT_MESSAGE` and
`DECK_EVENT_AT` in the environment and the full JSON payload on stdin (SPEC.md §10, and `?` in deck).
The script path must be absolute (settings refuses to save a relative one, and a relative path in
`config.toml` is never run and shows a warning in the health lines); a NUL byte in any exported value is
stripped.
Values of a session's `env` and of `config.toml`'s `[env]` never reach the script: they are masked in
what it is given and printed back, and an inherited variable holding one is not passed on, so set what
the script needs outside those two. In what the script prints back, a value is also masked in its JSON
string form, line by line when it has several lines (lines of 8 bytes or more, whatever the indent or
line ending), and where only its end is left because the start of the output was dropped.
A session's own `event_hook_events` replaces the global list. Two notes apply to every script:

- **No retry.** deck keeps no outbox: a script that fails, or is killed after `event_hook_timeout`
  (3 s), has failed. The exit status and an output tail are on the event, in the session detail.
  Keep the script quick and send in the background if the service is slow.
- **Idempotency.** deck spawns once per `(kind, reason)` in an attention episode, but it makes no
  promise across episodes, restarts or two deck processes racing, so a script that must not act
  twice has to deduplicate itself (the examples key on session id, kind and time).

Telegram, with `curl`:

```sh
#!/bin/sh
# deck-notify-telegram: needs TELEGRAM_BOT_TOKEN and TELEGRAM_CHAT_ID in the environment deck runs in.
# No retry from deck: --max-time keeps this inside event_hook_timeout, and a failure is just a non-zero exit.
set -eu
kind=$1
key="${DECK_SESSION_ID:-unknown}-$kind-${DECK_EVENT_AT:-now}"
state="${XDG_STATE_HOME:-$HOME/.local/state}/deck-notify-seen"
mkdir -p "$state"
[ -e "$state/$key" ] && exit 0
text="deck: ${DECK_SESSION_NAME:-session} $kind"
[ -n "${DECK_EVENT_REASON:-}" ] && text="$text ($DECK_EVENT_REASON)"
curl -fsS --max-time 2 \
  --data-urlencode "chat_id=$TELEGRAM_CHAT_ID" \
  --data-urlencode "text=$text" \
  "https://api.telegram.org/bot$TELEGRAM_BOT_TOKEN/sendMessage" >/dev/null
: > "$state/$key"
```

Desktop, with `notify-send`:

```sh
#!/bin/sh
# deck-notify-desktop: a notification per event; deck gives no retry, so a failure is simply lost.
set -eu
kind=$1
case "$kind" in
  error) urgency=critical ;;
  *) urgency=normal ;;
esac
# notify-send replaces the previous bubble with the same id, so a repeat is harmless.
notify-send --urgency="$urgency" --app-name=deck \
  --hint="string:x-canonical-private-synchronous:deck-${DECK_SESSION_ID:-x}" \
  "deck: ${DECK_SESSION_NAME:-session} $kind" "${DECK_EVENT_REASON:-}"
```

## Release

Releases are cut by hand from the Jenkins job `deck/release` ([Jenkinsfile.release](Jenkinsfile.release)),
with a `VERSION` such as `v0.2.0`. It releases the commit of the last fully green `main` build of `deck/ci`
(or a chosen one), checks the tag is new, builds the four binaries with [ci/release-build.sh](ci/release-build.sh)
(version stamped into `deck --version` and the build info `deck update` checks, plus `checksums.txt`), creates
a draft GitHub release with every asset (which creates the tag at that commit) and only then publishes it, so the
repository's immutable-releases setting freezes a complete release. Details: [docs/ci.md](docs/ci.md#release).

## Remix, don't PR

This project is **closed to pull requests and open to remix**. It is Apache-2.0: fork it, rewrite it,
let your agent adapt it, and keep your version. I don't review or merge outside pull requests and
there is no maintenance promise. Ideas, bug reports and links to your remix are welcome in
[Discussions](https://github.com/n-orlov/deck/discussions). How to do it: [REMIX.md](REMIX.md).
Background: [Geoff Huntley's remix model](https://ghuntley.com/remix/).

## License

Apache-2.0 (see [LICENSE](LICENSE)).

## Develop

```sh
go build ./cmd/deck                      # local build
ci/run.sh go test -p=1 -count=1 ./...    # full suite in the CI container (~6 min)
```

Behaviour is specified in [SPEC.md](SPEC.md). Phase records live in `docs/reports/`.
