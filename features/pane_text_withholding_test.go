package features

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// paneTextMinLine is the shortest trimmed screen line the ledger withholds on
// its own. Shorter lines (a lone border, a one-word label) carry too little to
// be a conversation's text, and withholding them would garble every message.
const paneTextMinLine = 8

// paneTextLedger is what a scenario whose panes carry conversation text (it
// minted a first prompt or noted a saved turn: a resume-replay scenario) has
// handed out of its screens: every frame and raw stream a deck client
// returned and every tmux pane capture, from the moment the scenario turned
// private. A failure message is built from those reads, so the harness's
// scrub withholds any of them it finds, whatever step or helper quoted it and
// whatever text the pane happened to render (a first prompt, the latest saved
// turn a resume replays, an agent reply). A frame line wraps a long turn, so
// each of its lines is withheld on its own as well.
type paneTextLedger struct {
	private atomic.Bool

	mu    sync.Mutex
	texts map[string]struct{}
	lines map[string]struct{}
}

// isPrivate reports whether the scenario's panes carry conversation text. A
// nil ledger (a driver no harness tracks) is never private.
func (l *paneTextLedger) isPrivate() bool {
	return l != nil && l.private.Load()
}

// record keeps text, when the scenario is private, as screen text a message
// may quote.
func (l *paneTextLedger) record(text string) {
	if !l.isPrivate() || text == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, seen := l.texts[text]; seen {
		return
	}
	if l.texts == nil {
		l.texts, l.lines = map[string]struct{}{}, map[string]struct{}{}
	}
	l.texts[text] = struct{}{}
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); len(trimmed) >= paneTextMinLine {
			l.lines[trimmed] = struct{}{}
		}
	}
}

// withheldForms is every form of the recorded screen text a message can hold:
// each read verbatim and Go-quoted (a %q of a frame or a raw stream), and each
// screen line verbatim and Go-quoted.
func (l *paneTextLedger) withheldForms() []string {
	if !l.isPrivate() {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	forms := make([]string, 0, 2*(len(l.texts)+len(l.lines)))
	for _, set := range []map[string]struct{}{l.texts, l.lines} {
		for text := range set {
			forms = append(forms, text, quotedBody(text))
		}
	}
	return forms
}

// quotedBody is text as %q renders it, without the surrounding quotes.
func quotedBody(text string) string {
	quoted := strconv.Quote(text)
	return quoted[1 : len(quoted)-1]
}

// withheldScreen stands in for a frame, a raw stream or an input timeline a
// private scenario's driver would otherwise quote: its size only.
func withheldScreen(kind, text string) string {
	return fmt.Sprintf("<%s withheld: %d bytes, %d lines; this scenario's panes carry conversation text>", kind, len(text), strings.Count(text, "\n")+1)
}

// paneTextLedger returns the scenario's ledger, creating it on first use, so
// every client started before the scenario turns private records into it too.
func (h *ScenarioHarness) paneTextLedger() *paneTextLedger {
	if h.paneText == nil {
		h.paneText = &paneTextLedger{}
	}
	return h.paneText
}

// markPaneTextPrivate turns the scenario private: from here on its drivers
// quote no screen, and its scrub withholds every screen read and saved turn.
func (h *ScenarioHarness) markPaneTextPrivate() {
	h.paneTextLedger().private.Store(true)
}

// paneTextPrivate reports whether the scenario's panes carry conversation
// text.
func (h *ScenarioHarness) paneTextPrivate() bool {
	return h.paneText.isPrivate()
}

// trackScreen gives a driver the scenario's scrub and ledger.
func (h *ScenarioHarness) trackScreen(d *ScreenDriver) {
	d.scrub = h.withholdPrompts
	d.paneText = h.paneTextLedger()
}

// rememberConversationTurns adds every turn the scenario's conversations have
// saved so far (each fake agent transcript under the fixture HOME: a prompt's
// message string and an assistant reply's text blocks) to the turns the scrub
// withholds. Teardown calls it before it removes DECK_HOME, so a turn is still
// withheld once its transcript is gone.
func (h *ScenarioHarness) rememberConversationTurns() {
	if h.agentHOMEDir == "" {
		return
	}
	root, err := os.OpenRoot(filepath.Join(h.agentHOMEDir, ".claude", "projects"))
	if err != nil {
		return
	}
	defer root.Close()
	_ = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".jsonl") {
			return nil
		}
		data, err := root.ReadFile(path)
		if err != nil {
			return nil
		}
		for _, line := range strings.Split(string(data), "\n") {
			for _, turn := range transcriptEntryTexts(line) {
				if h.savedTurns == nil {
					h.savedTurns = map[string]struct{}{}
				}
				h.savedTurns[turn] = struct{}{}
			}
		}
		return nil
	})
}

// transcriptEntryTexts is the text a transcript line holds: a prompt's
// message string, or an assistant message's text blocks.
func transcriptEntryTexts(line string) []string {
	var entry struct {
		Message json.RawMessage `json:"message"`
	}
	if json.Unmarshal([]byte(line), &entry) != nil || len(entry.Message) == 0 {
		return nil
	}
	var prompt string
	if json.Unmarshal(entry.Message, &prompt) == nil {
		if prompt == "" {
			return nil
		}
		return []string{prompt}
	}
	var reply struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(entry.Message, &reply) != nil {
		return nil
	}
	var texts []string
	for _, block := range reply.Content {
		if block.Text != "" {
			texts = append(texts, block.Text)
		}
	}
	return texts
}

// withholdPaneText is s with every conversation turn the scenario noted or
// saved, and every screen read its ledger holds, replaced by a size marker,
// longest first so a shorter text inside a longer one cannot leave the rest.
func (h *ScenarioHarness) withholdPaneText(s string) string {
	if !h.paneTextPrivate() {
		return s
	}
	h.rememberConversationTurns()
	forms := h.paneText.withheldForms()
	for _, turn := range h.notedTurns {
		forms = append(forms, turn, quotedBody(turn), string(jsonEscaped([]byte(turn))))
	}
	for turn := range h.savedTurns {
		forms = append(forms, turn, quotedBody(turn), string(jsonEscaped([]byte(turn))))
	}
	sort.Slice(forms, func(i, j int) bool { return len(forms[i]) > len(forms[j]) })
	for _, form := range forms {
		s = withoutText(s, form)
	}
	return s
}

// Until a scenario's panes carry conversation text, its driver quotes the
// screen exactly as before; once they do, neither the driver's own failures
// nor a message a step builds from a frame, a %q of the raw stream, a noted
// turn or a saved transcript turn (reply text included, and still after the
// transcript is gone) holds any of it.
func TestPaneTextIsWithheldOnceAScenarioCarriesConversationText(t *testing.T) {
	const screenText = "beta-not-yet"
	h := &ScenarioHarness{Home: t.TempDir(), agentHOMEDir: t.TempDir()}
	d := allureFixtureDriver()
	h.trackScreen(d)
	timedOut := func() string {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return d.WaitForFrame(ctx, false, "never-shown").Error()
	}
	if got := timedOut(); !strings.Contains(got, screenText) || d.diagFrame(false) != d.Frame(false) || d.diagRaw() != d.Raw() {
		t.Fatalf("a scenario with no conversation text lost its screen diagnostics: %q", got)
	}
	if h.withholdPrompts("frame:\n"+d.Frame(false)) != "frame:\n"+d.Frame(false) {
		t.Fatal("a scenario with no conversation text had a message rewritten")
	}

	h.markPaneTextPrivate()
	if got := timedOut(); strings.Contains(got, screenText) || !strings.Contains(got, "frame withheld") || !strings.Contains(got, "raw stream withheld") {
		t.Fatalf("the driver quoted a private scenario's screen: %q", got)
	}
	for name, message := range map[string]string{
		"a frame a step quotes":       fmt.Sprintf("step failed:\n%s", d.Frame(false)),
		"one line of a frame":         "row: " + strings.Split(d.Frame(false), "\n")[2],
		"a %q of the raw stream":      fmt.Sprintf("raw: %q", d.Raw()),
		"a frame read before failing": func() string { f := d.Frame(false); _ = d.Frame(false); return f }(),
	} {
		if got := h.withholdPrompts(message); strings.Contains(got, screenText) {
			t.Errorf("%s survived: %q", name, got)
		}
	}

	h.notedTurns = map[string]string{"beta": `a "noted" secret turn`}
	for _, message := range []string{`turn ` + h.notedTurns["beta"], `audit {"text":"a \"noted\" secret turn"}`, fmt.Sprintf("%q", h.notedTurns["beta"])} {
		if got := h.withholdPrompts(message); strings.Contains(got, "noted") {
			t.Errorf("a noted turn survived: %q", got)
		}
	}

	project := filepath.Join(h.agentHOMEDir, ".claude", "projects", "-work")
	if err := os.MkdirAll(project, 0o750); err != nil {
		t.Fatal(err)
	}
	transcript := `{"message":"saved prompt turn"}` + "\n" + `{"message":{"role":"assistant","content":[{"type":"text","text":"saved reply text"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(project, "c.jsonl"), []byte(transcript), 0o600); err != nil {
		t.Fatal(err)
	}
	h.rememberConversationTurns()
	if err := os.RemoveAll(h.agentHOMEDir); err != nil {
		t.Fatal(err)
	}
	if got := h.withholdPrompts("pane showed saved prompt turn then saved reply text"); strings.Contains(got, "saved prompt") || strings.Contains(got, "saved reply") {
		t.Errorf("a saved turn survived its transcript's removal: %q", got)
	}
}

// A driver no harness tracks, and a ledger that is not private, record
// nothing and withhold nothing.
func TestPaneTextLedgerRecordsOnlyWhilePrivate(t *testing.T) {
	var none *paneTextLedger
	none.record("x")
	if none.isPrivate() || len(none.withheldForms()) != 0 {
		t.Fatal("a nil ledger is private or holds text")
	}
	l := &paneTextLedger{}
	l.record("recorded before private")
	l.private.Store(true)
	l.record("recorded once private\nshort\n   a longer line here  ")
	forms := strings.Join(l.withheldForms(), "|")
	if strings.Contains(forms, "before private") || !strings.Contains(forms, "a longer line here") || strings.Contains(forms, "|short|") {
		t.Fatalf("ledger forms = %q", forms)
	}
}
