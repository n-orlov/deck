package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func golden(t *testing.T, path ...string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(append([]string{"testdata"}, path...)...))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func readsInput(t *testing.T, a Adapter, name, screen string, want InputState) {
	t.Helper()
	if got := ReadInput(a, screen, 80); got != want {
		t.Errorf("%s: input = %q, want %q\nscreen:\n%s", name, got, want, screen)
	}
}

// R555: Claude's input read from its goldens, the captured bytes of a
// dimmed suggestion and of a typed line included.
func TestReadInputClaudeGoldens(t *testing.T) {
	for file, want := range map[string]InputState{
		"empty":             InputEmpty,
		"suggestion":        InputEmpty,
		"suggestion-cursor": InputEmpty,
		"draft":             InputTyped,
		"shell-mode":        InputTyped,
		"dialog":            InputUnknown,
	} {
		readsInput(t, NewClaude(), file, golden(t, "composer", "claude", file+".txt"), want)
	}
}

// R555: Codex's and Copilot's input read from their composer goldens.
func TestReadInputCodexAndCopilotGoldens(t *testing.T) {
	for name, a := range map[string]Adapter{"codex": NewCodex(), "copilot": NewCopilot()} {
		for file, want := range map[string]InputState{
			"empty":              InputEmpty,
			"draft":              InputTyped,
			"shell-mode":         InputTyped,
			"command-wrapped":    InputTyped,
			"command-line-break": InputTyped,
			"command-full-line":  InputTyped,
		} {
			readsInput(t, a, name+"/"+file, golden(t, "composer", name, file+".txt"), want)
		}
	}
}

// R555: the answered question of TestClaudeMarkersCountOnlyInTheLiveRegion is
// history above a live composer.
func TestReadInputClaudeAnsweredQuestionIsEmpty(t *testing.T) {
	pane := "● Bash(go test ./...)\n\n Do you want to proceed?\n ❯ 1. Yes\n   2. No\n\n" +
		"● Ran go test ./...\n  ⎿  ok  deck 0.4s\n\n● Tests pass.\n\n" + claudeComposer
	if DialogFocused(NewClaude(), pane) {
		t.Error("an answered question above a live composer is a focused dialog")
	}
	readsInput(t, NewClaude(), "answered question", pane, InputEmpty)
}

// R555: for each agent with a composer reader, a dialog's words count only
// when the dialog has the keyboard: in the history above an empty composer they
// are nothing, in a draft they are typed text, and a live dialog is unknown.
func TestReadInputDialogWordsCountOnlyInTheLiveRegion(t *testing.T) {
	// history puts words into the transcript above the empty composer of a
	// golden, draft puts them on its composer line, live is a dialog in the
	// composer's place.
	type shape struct {
		adapter              Adapter
		words                []string
		history, draft, live func(words string) string
	}
	claudeScreen := func(file string) string { return golden(t, "composer", "claude", file+".txt") }
	// above splices text in front of the last line holding marker.
	above := func(screen, marker, text string) string {
		i := strings.LastIndex(screen[:strings.LastIndex(screen, marker)], "\n") + 1
		return screen[:i] + text + screen[i:]
	}
	// dialogInstead replaces everything from the last line holding marker on.
	dialogInstead := func(screen, marker, dialog string) string {
		i := strings.LastIndex(screen[:strings.LastIndex(screen, marker)], "\n") + 1
		return screen[:i] + dialog
	}
	shapes := map[string]shape{
		"claude": {
			adapter: NewClaude(),
			words:   claudeDialogMarkers,
			history: func(w string) string {
				return above(claudeScreen("empty"), "Worked for 1s", "● You can answer it:\n "+w+"\n ❯ 1. Yes\n   2. No\n\n")
			},
			draft: func(w string) string { return strings.Replace(claudeScreen("draft"), "half a sentence", w, 1) },
			live: func(w string) string {
				return dialogInstead(claudeScreen("empty"), "❯", "● Bash(ls)\n\n "+w+"\n ❯ 1. Yes\n   2. No\n")
			},
		},
		"codex": {
			adapter: NewCodex(),
			words:   codexModalMarkers,
			history: func(w string) string {
				return above(golden(t, "composer", "codex", "empty.txt"), "Ask Codex to do anything", "• It asks:\n  "+w+"\n\n")
			},
			draft: func(w string) string {
				return strings.Replace(golden(t, "composer", "codex", "draft.txt"), "half typed prompt", w, 1)
			},
			live: func(w string) string {
				return dialogInstead(golden(t, "composer", "codex", "empty.txt"), "Ask Codex to do anything",
					"  "+w+"\n\n› 1. Yes, proceed (y)\n  2. No (esc)\n\n  Press enter to confirm or esc to cancel\n")
			},
		},
		"copilot": {
			adapter: NewCopilot(),
			words:   []string{"Confirm folder trust\n Do you trust the files in this folder?", "Copilot needs information.", "Do you want to run this command?\n ↑/↓ to navigate · enter to select · esc to cancel"},
			history: func(w string) string {
				return above(golden(t, "composer", "copilot", "empty.txt"), "/tmp/work", " ● It asks: "+strings.ReplaceAll(w, "\n", "\n ")+"\n")
			},
			draft: func(w string) string {
				return strings.Replace(golden(t, "composer", "copilot", "draft.txt"), "a draft that is not sent", strings.ReplaceAll(w, "\n", "\n  "), 1)
			},
			live: func(w string) string {
				return dialogInstead(golden(t, "composer", "copilot", "empty.txt"), "/tmp/work",
					"╭────╮\n│ "+strings.ReplaceAll(w, "\n", " │\n│ ")+" │\n╰────╯\n")
			},
		},
	}
	for name, s := range shapes {
		for _, words := range s.words {
			for _, tc := range []struct {
				kind   string
				screen string
				want   InputState
				dialog bool
			}{
				{"history", s.history(words), InputEmpty, false},
				{"draft", s.draft(words), InputTyped, false},
				{"live", s.live(words), InputUnknown, true},
			} {
				label := name + " " + tc.kind + " " + words
				if !strings.Contains(tc.screen, strings.Split(words, "\n")[0]) {
					t.Fatalf("%s: the words are not on the screen", label)
				}
				readsInput(t, s.adapter, label, tc.screen, tc.want)
				if got := DialogFocused(s.adapter, tc.screen); got != tc.dialog {
					t.Errorf("%s: DialogFocused = %v, want %v\nscreen:\n%s", label, got, tc.dialog, tc.screen)
				}
			}
		}
	}
}

// R555: a Claude pane with no composer on it reads unknown, never empty, also
// when an echoed turn carries the prompt glyph; and a kind with no composer
// reader is unknown whatever its pane shows.
func TestReadInputUnknownWithoutAComposerOrAReader(t *testing.T) {
	for name, screen := range map[string]string{
		"blank":          "",
		"startup":        "Starting Claude Code\n",
		"echoed turn":    "❯ run the tests\n\n● Tests pass.\n",
		"working, no UI": "● Bash(go test ./...)\n  ⎿  Running…\n",
	} {
		readsInput(t, NewClaude(), name, screen, InputUnknown)
	}
	composer := golden(t, "composer", "claude", "empty.txt")
	for name, a := range map[string]Adapter{"pi": NewPi(), "qwen": NewQwen(), "agy": NewAgy(), "shell": NewShell()} {
		readsInput(t, a, name, composer, InputUnknown)
		readsInput(t, a, name+" blank", "", InputUnknown)
	}
}

// R555: judging the live region only, every captured dialog is still found.
func TestReadInputCapturedDialogsAreStillFound(t *testing.T) {
	for _, path := range []string{
		"claude/waiting.txt", "claude/waiting-permission.txt", "claude/waiting-edit.txt", "claude/waiting-create.txt",
		"claude/waiting-plan.txt", "claude/waiting-question.txt", "claude/waiting-trust.txt",
		"claude/waiting-trust-folder.txt", "claude/waiting-trust-folder-160.txt",
		"codex/waiting.txt", "codex/waiting-patch.txt",
		"copilot/trust.txt", "copilot/permission.txt", "copilot/question.txt",
	} {
		kind, _, _ := strings.Cut(path, "/")
		a := map[string]Adapter{"claude": NewClaude(), "codex": NewCodex(), "copilot": NewCopilot()}[kind]
		screen := golden(t, "probes", filepath.FromSlash(path))
		if !DialogFocused(a, screen) {
			t.Errorf("%s: DialogFocused = false, want true", path)
		}
		readsInput(t, a, path, screen, InputUnknown)
	}
}

// R556: rules drawn for a wider pane wrap onto a second line each, which is the
// composer's frame still and no typed text.
func TestReadInputTakesAWrappedRuleForTheFrame(t *testing.T) {
	full, rest := strings.Repeat("─", 40), strings.Repeat("─", 12)
	for composer, want := range map[string]InputState{"❯ ": InputEmpty, "❯ half a sentence": InputTyped} {
		screen := "● A made-up answer.\n\n" + full + "\n" + rest + "\n" + composer + "\n" + full + "\n" + rest + "\n  ⏸ manual mode on"
		if got := ReadInput(Claude{}, screen, 40); got != want {
			t.Errorf("%q: input = %q, want %q", composer, got, want)
		}
	}
}
