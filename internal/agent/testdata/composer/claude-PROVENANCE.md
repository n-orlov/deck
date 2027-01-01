# Claude composer goldens: provenance

Each file of `claude/` but `dialog.txt` is `docs/spikes/captures/claude/idle-shell-manual.txt` (a byte capture of a
real Claude Code 2.1.352 at 80 columns) with its one composer line replaced:

- `empty.txt`: the line as captured.
- `suggestion.txt`: a dimmed suggestion, in the bytes Claude Code draws it with under `capture-pane -e`.
- `draft.txt`: typed text, in the same bytes' typed form.
- `suggestion-cursor.txt`: hand-written, the suggestion with the cursor (inverse) on its first letter.
- `shell-mode.txt`: hand-written, a `!` composer.

`dialog.txt` is a copy of `../probes/claude/waiting-permission.txt`.
