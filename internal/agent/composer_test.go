package agent

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// R538 line 10: the composer is read with its styles, so a hint Claude draws
// (faint, the cursor on its first character) is not typed text and a draft that
// reads the same is.
func TestClaudeComposerTellsAHintFromADraft(t *testing.T) {
	composer := func(line string) string {
		return claudeGateRule + line + "\n" + claudeGateRule + "  ? for shortcuts\n"
	}
	for _, tc := range []struct {
		name   string
		screen string
		want   []string
		ready  bool
	}{
		{name: "nothing", screen: composer("❯ "), want: []string{""}, ready: true},
		{name: "the placeholder under the cursor", screen: composer("❯ \x1b[7mT\x1b[0;2mry \"how do I log an error?\"\x1b[0m"), want: []string{""}, ready: true},
		{name: "a bright black placeholder", screen: composer("❯ \x1b[90mTry \"x\"\x1b[39m"), want: []string{""}, ready: true},
		{name: "a 256-colour bright black placeholder", screen: composer("❯ \x1b[38;5;8mTry \"x\"\x1b[39m"), want: []string{""}, ready: true},
		{name: "a draft that begins like it", screen: composer("❯ Try \"harder\x1b[7m \x1b[0m"), want: []string{"Try \"harder"}},
		{name: "a draft with the cursor at its start", screen: composer("❯ \x1b[7mT\x1b[27mry \"x\""), want: []string{"Try \"x\""}},
		{name: "one character under the cursor", screen: composer("❯ \x1b[7my\x1b[0m"), want: []string{"y"}},
		{name: "a suggestion after the typed text", screen: composer("❯ /rename \x1b[2m[name]\x1b[22m"), want: []string{"/rename "}},
		{name: "a coloured command", screen: composer("\x1b[38;2;1;2;3m❯\x1b[39m \x1b[38;5;99m/rename\x1b[39m a b"), want: []string{"/rename a b"}},
		{name: "a draft under an empty first line", screen: composer("❯\n  >"), want: []string{"", ">"}},
		{name: "a wrapped command", screen: composer("❯ /rename one two\n  three"), want: []string{"/rename one two", "three"}},
		{name: "a composer with no rules", screen: "banner\n> earlier\n> half", want: []string{"half"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines, ok := Claude{}.Composer(tc.screen)
			if !ok || !reflect.DeepEqual(lines, tc.want) {
				t.Fatalf("Composer = %q, %v; want %q", lines, ok, tc.want)
			}
			if got := (Claude{}).PromptReady(tc.screen); got != tc.ready {
				t.Fatalf("PromptReady = %v, want %v", got, tc.ready)
			}
		})
	}
	for name, screen := range map[string]string{
		"shell mode": claudeGateRule + "! ls\n" + claudeGateRule,
		"a dialog":   " Do you want to proceed?\n ❯ 1. Yes\n",
		"no prompt":  "Starting Claude Code\n",
	} {
		if lines, ok := (Claude{}).Composer(screen); ok {
			t.Errorf("%s: a composer was read: %q", name, lines)
		}
	}
}

// R538 line 8: only what Claude itself draws is taken off a composer's line.
// A character typed next to the command is text also when it looks like a
// border, a glyph or a blank, in each way a composer is drawn.
func TestClaudeComposerHoldsExactlyWhatWasTyped(t *testing.T) {
	const command = "/rename new name"
	const cursor = "\x1b[7m \x1b[0m"
	ruled := func(text string) string {
		return "● ok\n\n" + claudeGateRule + "❯\u00a0" + text + "\n" + claudeGateRule + "  ? for shortcuts\n"
	}
	boxed := func(text string) string {
		return "╭" + strings.Repeat("─", 40) + "╮\n│ > " + text + "          │\n╰" + strings.Repeat("─", 40) + "╯\n  ? for shortcuts\n"
	}
	faintBox := func(text string) string {
		return "╭" + strings.Repeat("─", 40) + "╮\n\x1b[2m│\x1b[0m > " + text + "    \x1b[2m│\x1b[0m\n╰" + strings.Repeat("─", 40) + "╯\n"
	}
	unframed := func(text string) string { return "banner\n> " + text + "\n\n\n" }
	frames := map[string]func(string) string{"ruled": ruled, "boxed": boxed, "faint box": faintBox, "unframed": unframed}

	for frame, draw := range frames {
		for _, text := range []string{command, command + cursor, "/rename new\x1b[7m \x1b[0mname"} {
			if got := claudeHolds(t, draw(text), command); got != ComposerCommand {
				t.Errorf("%s: %q reads as %v, want the command", frame, text, got)
			}
		}
		for _, text := range []string{
			command + "|", command + "│", command + " |", command + " │", command + "||", command + "\u00a0│" + cursor,
			"|" + command, "│" + command, "│ " + command, "> " + command, "❯ " + command, ">" + command, " " + command,
			command + ".", command + "-", command + "─", "/rename new  name", "/rename new| name",
		} {
			if got := claudeHolds(t, draw(text), command); got != ComposerOther {
				t.Errorf("%s: %q reads as %v, want other text", frame, text, got)
			}
		}
		for _, draft := range []string{"|", "│", ">", "> │", "-"} {
			if (Claude{}).PromptReady(draw(draft)) {
				t.Errorf("%s: the draft %q is taken for an empty composer", frame, draft)
			}
		}
		if !(Claude{}).PromptReady(draw(cursor)) {
			t.Errorf("%s: an empty composer with its cursor is not ready", frame)
		}
	}

	for name, screen := range map[string]string{
		"a space typed at the end":        ruled(command + " " + cursor),
		"a line break typed at the end":   ruled(command + "\n  " + cursor),
		"a line break typed at the start": ruled("\n  " + command),
		"two line breaks typed inside":    ruled("/rename new\n\n  name"),
		"a border typed on a second line": ruled(command + "\n  │"),
		"a rule typed on a second line":   ruled(command + "\n  ---"),
		"a rule typed without a frame":    unframed(command + "\n  ---"),
		"a glyph typed on a line before":  ruled("hi\n  > " + command),
		"a glyph typed in a box's line":   "╭────╮\n│ > hi │\n│   > " + command + " │\n╰────╯\n",
		"a line break typed inside a box": "╭" + strings.Repeat("─", 40) + "╮\n│ > " + command + " │\n│   │\n╰" + strings.Repeat("─", 40) + "╯\n",
	} {
		if got := claudeHolds(t, screen, command); got != ComposerOther {
			t.Errorf("%s reads as %v, want other text", name, got)
		}
	}
	// The cursor of a full line stands on an empty one: that is wrapping.
	long := "/rename " + strings.Repeat("x", 48)
	if got := claudeHolds(t, ruled(long+"\n  "+cursor), long); got != ComposerCommand {
		t.Errorf("a full line with the cursor under it reads as %v, want the command", got)
	}
	if lines, ok := (Claude{}).Composer("╭────╮\n│ > " + command + "\n╰────╯\n"); ok {
		t.Errorf("a box's line without its right border was read: %q", lines)
	}
}

func claudeHolds(t *testing.T, screen, command string) ComposerHolding {
	t.Helper()
	lines, ok := Claude{}.Composer(screen)
	if !ok {
		t.Fatalf("no composer on %q", screen)
	}
	return ComposerHolds(lines, command)
}

// The composers of the captured screens are read as they stand.
func TestClaudeComposerOnCapturedScreens(t *testing.T) {
	for file, want := range map[string]string{
		"idle-altscreen.txt":        "",
		"idle-scrolled.txt":         "",
		"idle-shell-auto.txt":       "",
		"idle-shell-manual-160.txt": "",
		"idle-draft.txt":            "now also update the golden for the draft",
	} {
		screen, err := os.ReadFile(filepath.Join("testdata", "probes", "claude", file))
		if err != nil {
			t.Fatal(err)
		}
		if lines, ok := (Claude{}).Composer(string(screen)); !ok || !reflect.DeepEqual(lines, []string{want}) {
			t.Errorf("%s: %q, %v; want %q", file, lines, ok, want)
		}
	}
}

func TestComposerHolds(t *testing.T) {
	const command = "/rename alpha beta"
	for _, tc := range []struct {
		name  string
		lines []string
		want  ComposerHolding
	}{
		{name: "empty", lines: []string{"", ""}, want: ComposerEmpty},
		{name: "the command", lines: []string{command}, want: ComposerCommand},
		{name: "wrapped at a space", lines: []string{"/rename alpha", "beta"}, want: ComposerCommand},
		{name: "wrapped inside a word", lines: []string{"/rename al", "pha beta"}, want: ComposerCommand},
		{name: "not all drawn yet", lines: []string{"/rename al"}, want: ComposerPart},
		{name: "one character more", lines: []string{command + "x"}, want: ComposerOther},
		{name: "a draft in front", lines: []string{"hi /rename alpha beta"}, want: ComposerOther},
		{name: "an empty line under it", lines: []string{command, ""}, want: ComposerOther},
		{name: "an empty line over it", lines: []string{"", command}, want: ComposerOther},
		{name: "another name", lines: []string{"/rename gamma"}, want: ComposerOther},
	} {
		if got := ComposerHolds(tc.lines, command); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
