# Claude probe goldens: provenance (R310)

## Byte captures (R483, R484)

`claude/idle-no-shell.txt`, `idle-shell-auto.txt`, `idle-shell-auto-160.txt`, `idle-shell-edits-160.txt`,
`idle-shell-manual.txt`, `idle-shell-manual-160.txt`, `idle-shell-plan-160.txt`, `idle-shells-manual.txt`,
`running-no-shell.txt`, `running-shell.txt`, `running-shells.txt`, `waiting-permission.txt`, `waiting-plan.txt` and
`waiting-question.txt` are byte captures (`tmux capture-pane -p`) of a real Claude Code 2.1.352, taken on 2026-12-22
at 80 columns (160 where the name says so), copied unchanged from `docs/spikes/captures/claude/` (see its
`README.md`); paths in them were replaced with same-length placeholders.

`claude/waiting-trust-folder.txt` and `waiting-trust-folder-160.txt` are byte captures of the folder-trust dialog
(`Trust this folder?`, cursor on `No, exit`) at 80 and 160 columns, copied unchanged from
`docs/spikes/captures/claude/` (R514).

## Hand-written footer goldens (R310)

`claude/idle-scrolled.txt`, `idle-draft.txt` and `idle-altscreen.txt` **reproduce the pane shapes observed in the
field** (a scrolled pane whose startup banner is gone; the same with an unsent draft in the composer; the alternate
screen with no scrollback). They are hand-written reproductions of those shapes, **not byte captures**. Their footer
is the bypass-permissions mode text `⏵⏵ bypass permissions on (shift+tab to cycle)`.

`../indicator/claude-running.txt` and `claude-running-footer.txt` are hand-written panes whose only sign of a turn is
`esc to interrupt` outside the footer. They are not probe goldens (R483 does not read that as running); the
transcript-region and output-clock tests use them for the working-indicator line they carry.

## Waiting dialog goldens (R312)

`claude/waiting-edit.txt`, `waiting-create.txt` and `waiting-trust.txt` are hand-written reproductions, not byte
captures (`claude/waiting.txt`, the `Do you want to proceed?` permission dialog, is hand-written too). Their markers
are the ones `claude_gate.go`'s dialog list already names (`Do you want to make this edit`, `Do you want to create`,
`Do you trust the files in this folder`); the goldens add only those marker lines and a `Yes`/`No` option list,
nothing else about the layout is claimed.

Not covered, no golden and no rule, because the repository holds no evidence of the marker text: a **write**-file
confirmation wording.
