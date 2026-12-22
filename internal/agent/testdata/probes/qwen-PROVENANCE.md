# Qwen Code probe goldens: provenance (R492)

The 14 `.txt` files in `qwen/` are byte captures (`tmux capture-pane`) of a real, logged-in Qwen Code in a private tmux
server, taken on 2026-12-21 and copied unchanged from `docs/spikes/captures/qwen/` (see `docs/spikes/qwen-code.md`).
The banner of each shows the version that drew it (0.29.6 or 0.30.9). User names, addresses and paths in them were
replaced with same-length placeholders before they were committed; nothing else was edited.

| file | what the pane shows | verdict |
|---|---|---|
| `idle.txt` | composer, `default` mode | idle |
| `idle-draft.txt` | composer holding a three-line draft | idle |
| `idle-plan.txt`, `idle-edits.txt`, `idle-yolo.txt` | composer in the other modes (`*` prompt in YOLO) | idle |
| `cancelled.txt` | a turn cancelled with Esc: the prompt is back in the composer | idle |
| `error.txt` | a failed turn (`✕ [API Error:` above the composer) | idle |
| `running.txt`, `running-80.txt`, `running-streaming.txt`, `running-tool.txt` | the working line above the composer | running |
| `waiting-permission.txt`, `waiting-question.txt` | a dialog in the composer's place | waiting |
| `resume-missing.txt` | `--resume` of an unknown id, exited | no verdict |

Not covered, because no capture holds one: a folder-trust dialog and a resize during a turn.
