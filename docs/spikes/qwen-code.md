# Spike: Qwen Code as a deck agent (0.29.6)

Verdict: **go**, with hooks as the primary status source and the pane probe as the fallback. Everything here
was observed on a real, logged-in Qwen Code 0.29.6 in a private tmux server on 2026-12-21, unless it says
"not tested". The captures are in `captures/qwen/`. User names, addresses and paths in them were replaced
with same-length placeholders; nothing else was edited.

## Launch and resume

- `--session-id <uuid>` starts a conversation with that id. Used again after a conversation has been saved, it
  exits 1 (`Error: Session Id … already exists`).
- `--resume <id>` resumes a saved conversation. For an unknown id it prints `No saved session found with ID …`
  and exits 1.
- **A session that never received a prompt has no saved conversation.** `--resume` exits 1 for it, and
  `--session-id` with the same id works again. So a relaunch depends on whether the transcript file exists.
- `-i "<message>"` starts the conversation with a message. A multi-line bracketed paste lands in the composer
  as one draft, and Enter submits it.
- `--approval-mode default|plan|auto-edit|auto|yolo` is honoured. Without the flag the mode comes from the
  user's settings (it was `auto` here), so a launch that means "ask me" has to pass `default`.
- `/quit` and a double Ctrl-C exit 0.

## Transcript

`<root>/projects/<slug>/chats/<session id>.jsonl`. The slug is the working directory with every character
outside `[a-zA-Z0-9]` replaced by `-`. The root is `$QWEN_RUNTIME_DIR` when set (read in the source, not
tested), else `$QWEN_HOME`, else `~/.qwen`. The file appears with the first prompt. Next to it, a
`<id>.runtime.json` exists from launch and proves nothing.

Each line is a JSON object with `type` (`user`, `assistant`, `system`), `timestamp`, `sessionId` and
`message{role, parts[]}`. A part is `{"text": …}`; an assistant part with `"thought": true` is reasoning, not
the reply. `system` lines also carry a `message`, which is injected context and not something anyone typed.

## Hooks

`QWEN_CODE_SYSTEM_DEFAULTS_PATH=<file>` names a settings file that sits below the user's own settings. Its
`hooks` **merge** with the user's: with a `Stop` hook in both, both ran. The shape is Claude's, but `timeout`
is in **milliseconds**:

    {"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "…", "timeout": 5000}]}]}}

The variable replaces `/etc/qwen-code/system-defaults.json`, so setting it on a host that has that file (or in
a session that already sets the variable) would drop somebody's defaults.

Payloads are Claude-shaped (`hook_event_name`, `session_id`, `transcript_path`, `cwd`, `permission_mode`).
`captures/qwen/hook-payloads.json` holds one of each kind seen.

| moment | events, in order |
|---|---|
| launch | `SessionStart` (`source: startup`, or `resume`) |
| ordinary turn | `UserPromptSubmit`, `Stop`, `Notification` (`idle_prompt`) |
| permission dialog | `PreToolUse`, `PermissionRequest`, `Notification` (`permission_prompt`); `PostToolUse` after approval |
| question dialog | the same, with `tool_name: ask_user_question` |
| Esc during a turn or a dialog | **no `Stop`**, only `Notification` (`idle_prompt`) |
| API failure | `Notification` (`idle_prompt`), then `StopFailure` (`error: unknown`) |
| `/clear` | `SessionEnd` (`reason: clear`), then `SessionStart` (`source: clear`) with a **new** `session_id` |
| exit | `SessionEnd` (`reason: prompt_input_exit`) |

**`idle_prompt` is not proof of idle.** It also fired twice in the middle of a turn, right after a `PreToolUse`
(`run_shell_command` and `ask_user_question`), while the agent was still working. It must not set a status.
`Stop` can fire twice for one turn.

## Pane

- Idle: the composer line `>   Type your message or @path/to/file` (`*` instead of `>` in YOLO mode) between two
  rules. The bottom rule carries the mode and `(shift + tab to cycle)`.
- Working: a line ending `esc to cancel)`, such as `.. (3s · ↑ 51 tokens · esc to cancel)`, above the composer.
  The composer stays on screen, so working has to be tested before idle.
- Permission and question dialogs: `Waiting for user confirmation...`, with no composer.
- Failed turn: a line starting `✕ [API Error:`, above the composer.
- After an early Esc the prompt text goes back into the composer, so an idle pane can hold a draft.
- It draws on the alternate screen and turns on mouse reporting. `stream.raw` is a start, one turn and an exit
  at 80x24.

## Updates

Qwen Code downloads updates at runtime and uses them on the next start. `general.enableAutoUpdate: false` turns
that off.

## Not tested

A folder-trust dialog, a launch name flag, a resize during a turn.
