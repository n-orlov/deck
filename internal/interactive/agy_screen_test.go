package interactive

import (
	"bytes"
	"os"
	"testing"
)

// R500, the agy half: the spike's raw stream of Antigravity CLI 1.6.1 (a
// start, one turn and an exit at 80x24) replayed through deck's grid gives the
// screen a terminal shows after the turn and after the exit. agy draws on the
// main screen and visits the alternate screen only during startup.

const agyStreamPath = "../../docs/spikes/captures/agy/stream.raw"

// agyAfterTurn is the screen once the reply is drawn and the composer is idle
// again.
var agyAfterTurn = []string{
	"",
	"      ▄▀▀▄        Antigravity CLI 1.6.1",
	"     ▀▀▀▀▀▀       someone1@example.com (Antigravity Starter Quota)",
	"    ▀▀▀▀▀▀▀▀      Gemini Hydrogen (High)",
	"   ▄▀▀    ▀▀▄     /home/user/projects/deck-spike/xxxxxxxxxxxxxxxxx/awork",
	"  ▄▀▀      ▀▀▄",
	"",
	"────────────────────────────────────────────────────────────",
	"> Reply with exactly: pong",
	"",
	"  pong",
	"",
	"────────────────────────────────────────────────────────────────────────────────",
	">",
	"────────────────────────────────────────────────────────────────────────────────",
	"? for shortcuts                                           Gemini Hydrogen · high",
	"", "", "", "", "", "", "", "",
}

// agyAfterExit is the screen once agy has exited: the transcript it left
// behind has scrolled up, with the resume hint below the last frame.
var agyAfterExit = []string{
	"",
	"Resume with -c (or command below):",
	"agy --conversation=fe51fcdf-0aa3-467f-a039-21d853220f31",
	"",
	"",
	"      ▄▀▀▄        Antigravity CLI 1.6.1",
	"     ▀▀▀▀▀▀       someone1@example.com (Antigravity Starter Quota)",
	"    ▀▀▀▀▀▀▀▀      Gemini Hydrogen (High)",
	"   ▄▀▀    ▀▀▄     /home/user/projects/deck-spike/xxxxxxxxxxxxxxxxx/awork",
	"  ▄▀▀      ▀▀▄",
	"",
	"────────────────────────────────────────────────────────────",
	"> Reply with exactly: pong",
	"",
	"  pong",
	"",
	"────────────────────────────────────────────────────────────────────────────────",
	">",
	"────────────────────────────────────────────────────────────────────────────────",
	"",
	"Resume with -c (or command below):",
	"agy --conversation=fe51fcdf-0aa3-467f-a039-21d853220f31",
	"", "",
}

// splitAgyStream cuts the capture in three: enter ends once agy has switched
// to the alternate screen at startup, turn is the rest of the start and the
// whole turn, and exit begins where the user starts typing `/quit`.
func splitAgyStream(t *testing.T) (enter, turn, exit []byte) {
	t.Helper()
	raw, err := os.ReadFile(agyStreamPath)
	if err != nil {
		t.Fatalf("read the agy capture: %v", err)
	}
	const altEnter = "\x1b[?1049h"
	alt := bytes.Index(raw, []byte(altEnter))
	if alt < 0 {
		t.Fatal("the capture no longer enters the alternate screen")
	}
	alt += len(altEnter)
	quit := bytes.Index(raw, []byte("\x1b[?25l/q"))
	if quit < alt {
		t.Fatal("the capture no longer types /quit after its startup")
	}
	if !bytes.Contains(raw[alt:quit], []byte("pong")) {
		t.Fatal("the reply is not drawn before the capture types /quit")
	}
	return raw[:alt], raw[alt:quit], raw[quit:]
}

func TestAgyStreamShowsTheTurnAndThenTheExit(t *testing.T) {
	enter, turn, exit := splitAgyStream(t)
	s := &Session{}
	g := s.newDrainedGrid(80, 24)
	t.Cleanup(func() {
		retireGrid(g)
		s.replyDrains.Wait()
	})

	writeAll(t, g, enter)
	if !g.IsAltScreen() {
		t.Error("at startup the grid did not follow agy to the alternate screen")
	}

	writeAll(t, g, turn)
	assertScreen(t, "after the turn", g, agyAfterTurn)
	if g.IsAltScreen() {
		t.Error("after the turn the grid is not on the main screen")
	}
	if g.MouseModes().Any() {
		t.Errorf("after the turn: mouse modes = %b, want none", g.MouseModes())
	}

	writeAll(t, g, exit)
	assertScreen(t, "after the exit", g, agyAfterExit)
	if g.IsAltScreen() {
		t.Error("after the exit the grid is not on the main screen")
	}
	if g.MouseModes().Any() {
		t.Errorf("after the exit: mouse modes = %b, want none", g.MouseModes())
	}
}
