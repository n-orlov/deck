---
name: deck
description: Start, drive and watch sibling agent sessions from inside deck with the deck -ctl command. Use when the user asks you to open another session, hand work to a helper agent, wait for it, or check on sessions deck already runs.
---

# deck: run sibling sessions with `deck -ctl`

deck is a terminal manager for agent sessions. `deck -ctl` is its scripting surface: a command that runs and exits,
so you can create, drive and watch other sessions without a terminal. This skill covers the common cases. `-ctl`
does more than is written here: run `deck -ctl help` for the verbs and `deck -ctl <verb> --help` for one verb's
options, exit codes and output. Those two are authoritative; when this text and them disagree, they win. Run them
before improvising anything this skill does not describe.

## 1. Know your own context

Inside a deck session the environment tells you who you are:

- `DECK_SESSION_ID`, `DECK_SESSION_NAME`, `DECK_SESSION_CWD`, `DECK_SESSION_AGENT`, `DECK_SESSION_GROUP` (empty
  for the default group), `DECK_SESSION_PROFILE` (the permission profile, not the deck profile) and
  `DECK_PROFILE` (the deck profile you run in: a `-ctl` call with no profile word acts on it; section 7 reaches
  another).

Your process holds the values it was started with. When your session is renamed, moved to another group or given
another permission profile or conversation, deck updates the tmux session's environment, which only a pane started
afterwards sees. So use `DECK_SESSION_ID` and `DECK_PROFILE` only to find yourself. Read your current record, your
present name and permission included, with `deck -ctl show "#$DECK_SESSION_ID"`; give the profile and `--json` to
read every field:

```
deck "$DECK_PROFILE" -ctl show "#$DECK_SESSION_ID" --json
```

Its `name`, `agent`, `group` (empty for the default group), `permission` and `cwd` fields are the live values.
When they differ from the environment, the record is right.

Outside deck none of these is set. Then ask the user which profile to use rather than guessing; `deck -ctl help`
says which profile a bare call acts on.

## 2. Inherit, unless told otherwise

A new session should look like yours. Always pass the profile explicitly as the first word after `deck`. Read
`show --json` (section 1) right before you create the child, and copy each value from that record, not from the
environment:

- agent: `--agent` with your record's `agent`
- group: `--group` with your record's `group` (leave it out when it is empty, which is the default group)
- permission: `--permission` with your record's `permission`
- working directory: `--cwd` with your record's `cwd`

Override one of them only when the user names a different value or the task clearly belongs to another repository
(then use that repository for `--cwd`). Never raise the permission above your own unasked.

A group is created on first use: `--group NAME` creates `NAME` when it does not exist (stderr says so). To reuse an
existing group exactly, look first:

```
deck "$DECK_PROFILE" -ctl group list
```

Add `--group-strict` when a mistyped name must fail instead of creating a group.

## 3. Name the child like its siblings

Run `deck "$DECK_PROFILE" -ctl list` and read your own name and your siblings' names. Copy their style (casing,
separators, prefixes). Name what the child will do, not what it is. If the name is taken, add `-2`, then `-3`.
A name never starts with `-` or `#`.

## 4. Pick a mode

- **Chat only.** Create the session with no first message and tell the user its name; they attach and talk to it.
- **Task.** Create it with a first message and report the name. You do not follow up.
- **Task plus result.** Create it with a first message, then watch it (section 5) and relay the answer.

The child sees nothing of your conversation. Its first message is a complete brief: the goal, the repository and
paths involved, what done looks like, constraints, and what to report at the end. Say whether it may change files.

```
deck "$DECK_PROFILE" -ctl new --agent claude --name docs-audit --group work --cwd /path/to/repo --permission safe -m "Brief goes here"
```

For a long or multi-line brief, write it to a file and send it on stdin with the positional `-` (not `-m`):

```
deck "$DECK_PROFILE" -ctl new --agent claude --name docs-audit --cwd /path/to/repo --permission safe - < brief.md
deck "$DECK_PROFILE" -ctl send "docs-audit" - < brief.md
```

Never write `-m -`: it is rejected (exit 2), because `-m` takes the message text itself. `new` prints the child's name; use it, or
`"#<id>"` from `--json`, for every later call.

## 5. Wait in the background and act on the outcome

Never block your own turn on a child. Start every command that waits as a background job in your shell, so you are
told when it ends.

- For a new child's first message, put `--wait` on `new` itself: it counts `idle` only once that message's turn has
  ended.
- For a follow-up, use `send --wait-turn` (below).
- To watch a turn that is already under way, use `wait`:

```
deck "$DECK_PROFILE" -ctl wait "docs-audit" --json
```

Add `--timeout 30m` (a Go duration) to bound a wait. The JSON `outcome` decides what you do next:

- `idle`: the turn ended. Fetch the reply with `deck "$DECK_PROFILE" -ctl read "docs-audit"` and relay it to the
  user. If the reply ends in a question, say so: it is a clarification, not a result.
- `waiting`: the child is blocked on a dialog. Read it first with `deck "$DECK_PROFILE" -ctl prompt "docs-audit" --json`.
  When `options` is not empty it is a folder-trust dialog (claude or agy): see below. For any other dialog
  (`options` is `[]`: a permission prompt, a question) tell the user to attach and answer.
- `stopped` or `error`: report that to the user with the last text you can read. Do not retry silently.
- `timeout`: the turn had not ended. Say so and offer to keep waiting.

### Follow-ups

Follow up with `send --wait-turn`, started as a background job:

```
deck "$DECK_PROFILE" -ctl send "docs-audit" --wait --wait-turn --timeout 30m --json -m "Next step"
```

`--wait` first waits until the child can take the message; `--wait-turn` then waits until the turn of that message
has begun and ended, with the `outcome` values above. Do not run `send` and then `wait` instead: `wait` can see the
`idle` from before your message and end too early. `send --wait` alone waits only until the message can be typed,
not for the answer.

- No JSON object on stdout: the exit code and stderr say why. Exit 2 to 7 then means that nothing was sent. After
  exit 1, or when the command was killed, the message may have been sent: do not send it again before
  `deck "$DECK_PROFILE" -ctl read "docs-audit" --pane` shows that the child did not get it.
- `outcome` `timeout` in the object means the message was sent: do not send it again.
- A `shell` child has no turns (`--wait-turn` is exit 4, nothing typed): use `send`, then `read --pane`.
- A message that starts no turn, such as `/clear`, is sent without `--wait-turn`.

`idle` does not mean the input line is empty: a person or a script may have left text there. `send` does not type
into it (exit 4), and with `--wait` it waits until the text is gone. `--ignore-input` types anyway, into the same
line as that text, so use it only when the user asks for that. Text after the prompt sign on a pane may be the
agent's own suggestion, which nobody typed. `input` in `show --json` tells which it is:

```
deck "$DECK_PROFILE" -ctl show "docs-audit" --json
```

It is `typed` (somebody's text), `empty` (nothing, or only a suggestion or placeholder) or `unknown` (deck cannot
read it).

### Folder trust

A folder-trust dialog asks whether the agent may run in a directory. Trusting a folder lets the folder's own
settings, hooks and MCP servers run, so for a repository the user did not write (a fresh clone, a download) ask the
user first, even when the task is about that repository. Read `text` for the folder path, and accept only a folder
the user's task covers. Otherwise, or when in doubt, ask the user. Answer with the whole label of one of the
`options`. After a `Yes`, wait with the same command (the child's first message then runs, and `--wait` ends once it
has; a separate `wait` afterwards can end too early). `No, exit` ends the child's program, so there is nothing to
wait for:

```
deck "$DECK_PROFILE" -ctl answer "docs-audit" --wait --json -- "Yes, I trust this folder"
deck "$DECK_PROFILE" -ctl answer "docs-audit" --json -- "No, exit"
```

A child that is `stopped` takes a follow-up with `send --resume --wait-turn`. If that, or `resume`, exits 4 because
the agent no longer has the conversation, tell the user: only when they agree run
`deck "$DECK_PROFILE" -ctl resume "docs-audit" --fresh`, which starts a blank conversation that knows nothing of the
old one, then send the whole brief again.

## 6. Never stop or delete a child unasked

`stop`, `delete` and the `group delete` forms that remove sessions destroy someone's work or its running state.
Run them only when the user asks for exactly that. A child that finished is left as it is; the user decides.

## 7. Sessions in another profile

A deck profile is a separate deck with its own sessions. `show`, `read`, `send`, `wait`, `prompt`, `answer`,
`resume`, `stop`, `rename` and `delete` also take a `<session>` as `<profile>/<name>` or `<profile>/#<id>`:

```
deck "$DECK_PROFILE" -ctl show "work/docs-audit" --json
```

The call then acts in that profile, as if the profile were the first word after `deck`. A `<profile>/<name>` that is
also the whole name of a local session is refused as ambiguous (exit 4, nothing done), and stderr gives the `#<id>`
form of both; `<profile>/#<id>` never means a local name. A profile or session that does not exist is
exit 3. The other verbs take no address: name the profile as the first word, as in `deck work -ctl list`.

Address a session of another profile only when the user names that session or its profile, and never answer a dialog
there unasked.

`move` takes stopped sessions of the call's own profile to another profile that already exists. The first line
moves one session, the second every session of a group:

```
deck "$DECK_PROFILE" -ctl move "docs-audit" --to-profile work
deck "$DECK_PROFILE" -ctl move --from-group research --to-profile work
```

A moved session keeps its id, conversation, directory, permission and launch settings, and arrives in a group of the
same name, or the one `--group` names. A session that is not stopped is refused (exit 4), and it refuses its whole
group. Move only when the user asks, and do not stop a session to make a move possible unless they ask for that too.

## Snapshot of the common flags

This is a snapshot taken when the skill was written, not the contract. Check `deck -ctl <verb> --help` for the
current list.

- `new`: `--agent`, `--name`, `--cwd`, `--permission`, `--group`, `--group-strict`, `-m`, `--wait`, `--print`,
  `--timeout`, `--attach` (needs a terminal), `--json`
- `wait`: `--timeout`, `--json`
- `send`: `-m`, `--wait`, `--wait-turn`, `--resume`, `--ignore-input`, `--timeout`, `--json`
- `resume`: `--fresh`, `--json`
- `stop`, `rename`: `--json`
- `move`: `--to-profile`, `--group`, `--from-group`, `--json`
- `delete`: `--yes`, `--json`
- `prompt`: `--json`
- `answer`: `--wait`, `--timeout`, `--json`
- `read`: `--pane`, `--lines`, `--ansi` (both with `--pane`), `--json`
- `list`, `show`: `--json`
- `group list`, `group rename`: `--json`
- `group new`, `group move`: `--strict`, `--json`
- `group delete`: `--move-to-default`, `--delete-sessions`, `--yes`, `--json`

Exit codes shared by the verbs: 0 success, 1 failure, 2 usage, 3 no such session, 4 refused by the session's state.
