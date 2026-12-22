# Spike: Antigravity CLI (`agy`) as a deck agent (1.6.1)

Verdict: **go**, with hooks for turn start and end, and the pane probe for everything that waits on the user.
Everything here was observed on a real, logged-in agy 1.6.1 in a private tmux server on 2026-12-21, unless it
says "not tested". The captures are in `captures/agy/`. User names, addresses and paths in them were replaced
with same-length placeholders; nothing else was edited.

## Launch and resume

- **agy mints the conversation id**, at the first prompt. Deck cannot assign one and learns it from the first
  hook, as with Codex.
- `--conversation=<id>` resumes. With an unknown id agy does **not** fail: it silently opens a new, empty
  conversation.
- `-i "<message>"` starts with a message. A multi-line bracketed paste lands in the composer as one draft, and
  Enter submits it.
- `--mode accept-edits|auto|plan` and `--dangerously-skip-permissions` work. The asking mode has no `--mode`
  value. Without a flag agy can start in `auto`, so "ask me" is
  `--settings '{"agentMode":"","toolPermission":"request-review"}'`. A `--mode` flag wins over those settings.
- `--settings` is per launch. The user's `settings.json` was byte-identical afterwards. It refuses a `hooks` key
  (exit 1).
- `/quit` exits 0 and prints the resume command.

## Transcript

`~/.gemini/antigravity-cli/brain/<conversation id>/.system_generated/logs/transcript_full.jsonl`, also named by
`transcriptPath` in the hook payload. Each line has `step_index`, `source` (`USER_EXPLICIT`, `MODEL`, `SYSTEM`),
`type` (`USER_INPUT`, `PLANNER_RESPONSE`, `GENERIC`, `SYSTEM_MESSAGE`), `created_at` and usually `content`. User
content wraps the typed text in `<USER_REQUEST>…</USER_REQUEST>`, followed by metadata blocks nobody typed. A
`PLANNER_RESPONSE` with `tool_calls` and no `content` is not a reply.

## Hooks

`--add-dir <dir>` loads `<dir>/.agents/hooks.json` next to the workspace's own; same-named hooks from both files
both ran. The added directory does not have to be trusted itself, only the workspace does. It is visible to the
model as a workspace path. The timeout is in seconds.

    {"deck-status": {"Stop": [{"type": "command", "command": "…", "timeout": 5}],
                     "PostToolUse": [{"matcher": "*", "hooks": [{"type": "command", "command": "…", "timeout": 5}]}]}}

Hooks are synchronous and must print a JSON object; `{}` changes nothing. They inherit the pane's environment.
Payloads are camelCase (`hookEventName`, `conversationId`, `transcriptPath`, `cwd`).
`captures/agy/hook-payloads.json` holds one of each kind seen.

| moment | events, in order |
|---|---|
| launch, resume, `/clear` | none |
| first prompt of a conversation | `SessionStart` (with the new `conversationId`), then as below |
| turn | `PreInvocation`, (`PreToolUse`, `PostToolUse`), `PostInvocation`, `Stop` |
| permission or question dialog | `PreToolUse` **before** the dialog, then nothing until it is answered |
| Esc during a turn or a dialog | **no `Stop`** |

So no hook ever says that agy is waiting, and none says that a turn was interrupted.

## Pane

- Idle: the last line starts with `? for shortcuts`. With a draft in the composer that text is gone and only the
  model name is left on the line.
- Working: the last line starts with `esc to cancel`.
- Permission dialog: `Requesting permission for:` and `Navigate`; question dialog: `Question 1/1:` and
  `esc Skip`. For both, the last line **also** starts with `esc to cancel`, and adds `⚑ 1 needs you`. So waiting
  has to be tested before working.
- Trust dialog, before anything else runs: `Do you trust the contents of this project?`
- Interrupted: `⎿  Interrupted · What should Antigravity CLI do instead?` above an idle last line.
- `--dangerously-skip-permissions` shows no marker at all, so the pane cannot reveal it.
- It draws inline, with no mouse reporting. It switches to the alternate screen only for a moment during startup. `stream.raw` is a start, one turn and
  an exit at 80x24.

## Updates

**agy replaces its own binary at runtime.** It went from 1.5.25 to 1.6.1 during this spike.
`AGY_CLI_DISABLE_AUTO_UPDATE` exists; its effect was not tested.

## Not tested

The error pane, a resize during a turn, a change of model.
