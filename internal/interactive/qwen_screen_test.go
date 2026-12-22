package interactive

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// R500, the qwen half: the spike's raw stream of qwen 0.30.9 (a start, one
// turn and an exit at 80x24) replayed through deck's grid gives the screen a
// terminal shows after the turn and after the exit.

const qwenStreamPath = "../../docs/spikes/captures/qwen/stream.raw"

// qwenAfterTurn is the screen once the reply is drawn and the composer is
// idle again.
var qwenAfterTurn = []string{
	"  ┌──────────────────────────────────────────────────────────────────────────┐",
	"  │ >_ Qwen Code (v0.30.9)                                                   │",
	"  │                                                                          │",
	"  │ API Key | glm-5.4 (Alibaba token plan) (/model to change)                │",
	"  │ /home/user/projects/deck-spike/xxxxxxxxxxxxxxxxx/work                    │",
	"  └──────────────────────────────────────────────────────────────────────────┘",
	"  Tips: You can run any shell commands from Qwen Code using ! (e.g. !ls).",
	"  ●︎ Read context files: ../qhome/output-language.md",
	"",
	"  > Reply with exactly: pong",
	"",
	"  ∴︎ Thought briefly (click or ctrl+o to expand)",
	"",
	"  ◆︎ pong",
	"",
	"",
	"",
	"",
	"  ────────────────────────────────────────────────────────────────────────────",
	"  >   Type your message or @path/to/file",
	"  ─────────────────────────────── ⏸ Ask permissions (shift + tab to cycle) ──",
	"  ➜ work · git:(master) · glm-5.4 (Alibaba token plan) · 1.0m Context 1.3%",
	"  used",
	"   · 1 dream",
}

// qwenAfterExit is the main screen once qwen has left the alternate screen:
// only the resume hint it prints there.
var qwenAfterExit = []string{
	"",
	"To continue this session, run",
	"qwen --resume 0770c339-db98-4b2c-9021-01a3f55aebe7",
	"", "", "", "", "", "", "", "",
	"", "", "", "", "", "", "", "", "", "", "", "", "",
}

// splitQwenStream cuts the capture at the first frame that draws the typed
// `/quit`: head is the start and the whole turn, tail is the exit.
func splitQwenStream(t *testing.T) (head, tail []byte) {
	t.Helper()
	raw, err := os.ReadFile(qwenStreamPath)
	if err != nil {
		t.Fatalf("read the qwen capture: %v", err)
	}
	quit := bytes.Index(raw, []byte("/quit"))
	if quit < 0 {
		t.Fatal("the capture no longer types /quit")
	}
	cut := bytes.LastIndex(raw[:quit], []byte("\x1b[?2026h"))
	if cut < 0 {
		t.Fatal("no synchronized frame starts before /quit in the capture")
	}
	if !bytes.Contains(raw[:cut], []byte("\x1b]7501;state=done:app=qwen-code")) {
		t.Fatal("the turn is not done before the capture's /quit")
	}
	return raw[:cut], raw[cut:]
}

func assertScreen(t *testing.T, when string, g *Grid, want []string) {
	t.Helper()
	got := screenRows(g)
	if len(got) != len(want) {
		t.Fatalf("%s: %d rows, want %d:\n%s", when, len(got), len(want), strings.Join(got, "\n"))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s: row %d = %q, want %q", when, i, got[i], want[i])
		}
	}
}

func TestQwenStreamShowsTheTurnAndThenTheExit(t *testing.T) {
	head, tail := splitQwenStream(t)
	s := &Session{}
	g := s.newDrainedGrid(80, 24)
	t.Cleanup(func() {
		retireGrid(g)
		s.replyDrains.Wait()
	})

	writeAll(t, g, head)
	assertScreen(t, "after the turn", g, qwenAfterTurn)
	if !g.IsAltScreen() {
		t.Error("after the turn the grid is not on the alternate screen")
	}
	if got, want := g.MouseModes(), MouseButton|MouseSGR; got != want {
		t.Errorf("after the turn: mouse modes = %b, want 1002+1006 (%b)", got, want)
	}

	writeAll(t, g, tail)
	assertScreen(t, "after the exit", g, qwenAfterExit)
	if g.IsAltScreen() {
		t.Error("after the exit the grid is still on the alternate screen")
	}
	if g.MouseModes().Any() {
		t.Errorf("after the exit: mouse modes = %b, want none", g.MouseModes())
	}
}
