# Claude Code 2.1.352 pane captures

Byte captures (`tmux capture-pane -p`) of a real Claude Code 2.1.352, taken on 2026-12-22 at 80 columns, or 160
where the name says so. Paths were replaced with same-length placeholders.

- The mode footer starts with `⏵⏵` in the auto, accept-edits and bypass modes, and with `⏸` in the manual and
  plan modes.
- With no background work it reads `… on (shift+tab to cycle)`. With background shells the hint is **replaced**:
  `… on · 1 shell · ↓ to manage`.
- A turn in flight adds `· esc to interrupt` to that same footer line, with or without background shells.
- The question and plan-approval dialogs replace the composer and the footer.

`waiting-trust-folder.txt` and `waiting-trust-folder-160.txt` are from Claude Code 2.1.354, taken on 2026-12-26 in a
new git repository that had never been trusted, at 80 and 160 columns. Only the path was replaced, not at the same
length. The dialog replaces the composer and the footer, and its cursor starts on `No, exit`. A new folder that was
not a git repository, in the same place, showed no dialog.
