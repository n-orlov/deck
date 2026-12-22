# Antigravity CLI probe goldens: provenance (R497)

The 12 `.txt` files in `agy/` are captures (`tmux capture-pane`) of a real, logged-in Antigravity CLI 1.6.1 in a
private tmux server, taken on 2026-12-21 and copied unchanged from `docs/spikes/captures/agy/` (see
`docs/spikes/agy.md`). User names, addresses and paths in them were replaced with same-length placeholders before
they were committed; nothing else was edited.

| file | what the pane shows | verdict |
|---|---|---|
| `idle.txt` | composer, the `? for shortcuts` footer | idle |
| `idle-draft.txt` | composer holding a three-line draft; the footer has the model name only | idle |
| `idle-plan.txt`, `idle-edits.txt` | composer in `plan` and `accept-edits` mode, with the mode's placeholder | idle |
| `idle-yolo.txt` | composer under `--dangerously-skip-permissions`, which draws no marker | idle |
| `idle-resumed.txt` | a resumed conversation, an answered question in the transcript | idle |
| `cancelled.txt` | a turn cancelled with Esc (`Interrupted` above the composer) | idle |
| `running.txt`, `running-streaming.txt` | a turn in flight, footer `esc to cancel` | running |
| `waiting-permission.txt` | permission dialog in the composer's place | waiting |
| `waiting-question.txt` | question dialog in the composer's place | waiting |
| `waiting-trust.txt` | folder-trust dialog, before anything else runs | waiting |

Not covered, because no capture holds one: the error pane and a resize during a turn.
