package tui

import (
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/theme"
)

// R560 (#247, #249): hook output and other stored text are drawn as text. Each
// test below puts an OSC 52 sequence, a clear-screen sequence and U+202E into
// one stored text and looks at what its place draws.
const (
	drawnOSC52    = "\x1b]52;c;ZXZpbA==\a"
	drawnClear    = "\x1b[2J"
	drawnOverride = "\u202e"
)

// drawnHostile is the stored text the tests feed; it draws as drawnCleaned.
func drawnHostile(tag string) string {
	return tag + "-a" + drawnOSC52 + "b" + drawnClear + "c" + drawnOverride + "d"
}

func drawnCleaned(tag string) string { return tag + "-abcd" }

func assertDrawnAsText(t *testing.T, drawn, tag string) {
	t.Helper()
	for what, bad := range map[string]string{
		"an OSC 52 sequence": "\x1b]52", "a clear-screen sequence": drawnClear, "U+202E": drawnOverride,
	} {
		if strings.Contains(drawn, bad) {
			t.Errorf("the drawn text holds %s: %q", what, drawn)
		}
	}
	if !strings.Contains(drawn, drawnCleaned(tag)) {
		t.Errorf("the drawn text does not show %q: %q", drawnCleaned(tag), drawn)
	}
}

// assertDeckColour checks that drawn carries the colour deck gives tok.
func assertDeckColour(t *testing.T, m Model, drawn string, tok theme.Token) {
	t.Helper()
	sgr, ok := m.sgrForToken(m.activeTheme(), tok)
	if !ok {
		t.Fatalf("theme has no colour for token %v", tok)
	}
	if !strings.Contains(drawn, sgr) {
		t.Errorf("deck's own colour %q (%v) is not drawn: %q", sgr, tok, drawn)
	}
}

func drawnModel(session store.Session) Model {
	m := New(nil, config.Settings{Color: true, EventHook: "/opt/hooks/notify.sh"}, "")
	m.width, m.height = 160, 40
	m.sessions = []store.Session{session}
	m.selected = rowCursor(0)
	return m
}

func TestEventHookOutputInTheListIsDrawnAsText(t *testing.T) {
	m := drawnModel(store.Session{ID: "s1", Name: "worker", Agent: "claude", Status: "idle"})
	output := drawnHostile("listhook")
	m.hookHealth = hookHealth{found: true, run: hookRun(store.EventHookResult{Kind: "error", ExitCode: 3, Output: output})}

	drawn := strings.Join(m.eventHookHealthLines(120), "\n")
	assertDrawnAsText(t, drawn, "listhook")
	assertDrawnAsText(t, m.View(), "listhook")
	assertDeckColour(t, m, drawn, theme.Error)
	if m.hookHealth.run.Output != output {
		t.Errorf("stored hook output changed: %q", m.hookHealth.run.Output)
	}
}

func TestEventHookOutputInTheDetailIsDrawnAsText(t *testing.T) {
	m := drawnModel(store.Session{ID: "s1", Name: "worker", Agent: "claude", Status: "idle"})
	output := drawnHostile("detailhook")
	m.detail = true
	m.detailHookSessionID, m.detailHookFound = "s1", true
	m.detailHookRun = hookRun(store.EventHookResult{Kind: "error", ExitCode: 3, Output: output})

	drawn := m.detailBody()
	assertDrawnAsText(t, drawn, "detailhook")
	assertDrawnAsText(t, m.View(), "detailhook")
	assertDeckColour(t, m, drawn, theme.Error)
	if m.detailHookRun.Output != output {
		t.Errorf("stored hook output changed: %q", m.detailHookRun.Output)
	}
}

func TestWorkingDirectoryInTheDetailIsDrawnAsText(t *testing.T) {
	cwd := "/work/" + drawnHostile("cwd")
	m := drawnModel(store.Session{ID: "s1", Name: "worker", Agent: "shell", Status: "idle", CWD: cwd})
	m.detail = true

	drawn := m.detailBody()
	assertDrawnAsText(t, drawn, "cwd")
	assertDrawnAsText(t, m.View(), "cwd")
	assertDeckColour(t, m, drawn, theme.Text)
	if m.sessions[0].CWD != cwd {
		t.Errorf("stored working directory changed: %q", m.sessions[0].CWD)
	}
}

func TestCrashTailInTheDetailIsDrawnAsText(t *testing.T) {
	// More than eight lines, so deck draws its own coloured omission line.
	tail := drawnHostile("first") + strings.Repeat("\nnoise", 10) + "\n" + drawnHostile("last")
	m := drawnModel(store.Session{ID: "s1", Name: "worker", Agent: "shell", Status: "error", CrashTail: tail})
	m.detail = true

	drawn := m.detailBody()
	assertDrawnAsText(t, drawn, "first")
	assertDrawnAsText(t, drawn, "last")
	assertDrawnAsText(t, m.View(), "first")
	assertDeckColour(t, m, drawn, theme.Dimmed)
	if m.sessions[0].CrashTail != tail {
		t.Errorf("stored crash tail changed: %q", m.sessions[0].CrashTail)
	}
}

func TestCrashTailInThePreviewIsDrawnAsText(t *testing.T) {
	tail := drawnHostile("preview")
	m := drawnModel(store.Session{ID: "s1", Name: "worker", Agent: "shell", Status: "error", CrashTail: tail})

	lines, _, _ := m.previewBodyLines(80, 10)
	assertDrawnAsText(t, strings.Join(lines, "\n"), "preview")
	view := m.View()
	assertDrawnAsText(t, view, "preview")
	assertDeckColour(t, m, view, theme.Title)
	if m.sessions[0].CrashTail != tail {
		t.Errorf("stored crash tail changed: %q", m.sessions[0].CrashTail)
	}
}

func TestSessionNameInTheLostConversationQuestionIsDrawnAsText(t *testing.T) {
	name := drawnHostile("lostname")
	session := store.Session{ID: "s1", Name: name, Agent: "claude", Status: "stopped"}
	m := drawnModel(session)
	m, handled := m.askBlankStart(session, &service.ConversationLostError{}, false)
	if !handled || m.lostAsk == nil {
		t.Fatal("the lost-conversation refusal raised no question")
	}

	drawn := m.View()
	assertDrawnAsText(t, drawn, "lostname")
	assertDeckColour(t, m, drawn, theme.Title)
	if m.lostAsk.session.Name != name {
		t.Errorf("stored session name changed: %q", m.lostAsk.session.Name)
	}
}

func TestFooterNoteIsDrawnAsText(t *testing.T) {
	note := drawnHostile("note")
	m := drawnModel(store.Session{ID: "s1", Name: "worker", Agent: "shell", Status: "idle"})
	m.setAttachError(note)

	drawn := m.footerLine()
	assertDrawnAsText(t, drawn, "note")
	assertDrawnAsText(t, m.View(), "note")
	assertDeckColour(t, m, m.View(), theme.Title)
	if m.attachError != note {
		t.Errorf("stored note changed: %q", m.attachError)
	}

	// The list draws the bookmark message over the whole footer.
	bookmark := drawnHostile("bookmark")
	m.setAttachError("")
	m.settings.Bookmarks = true
	m.setBookmarkNote(bookmark)
	assertDrawnAsText(t, m.footerLine(), "bookmark")
	if m.bookmarkNote != bookmark {
		t.Errorf("stored bookmark note changed: %q", m.bookmarkNote)
	}
}
