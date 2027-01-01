# Claude composer goldens: provenance

Every screen of `claude/` is hand-written, not a capture: the transcript and the dialog hold made-up text. Only the
composer line follows Claude Code's real bytes under `capture-pane -e`, `ESC[39m❯<nbsp>` and then:

- `empty.txt`: nothing.
- `suggestion.txt`: a dimmed suggestion, `ESC[2m...ESC[0m`.
- `draft.txt`: typed text, with no style of its own.
- `suggestion-cursor.txt`: the suggestion with the cursor (inverse) on its first letter; the styles are made up.
- `shell-mode.txt`: `!` in place of the prompt glyph; the line is made up.

`dialog.txt` has a permission dialog in the composer's place. The captured dialogs are in `../probes/claude/`.
