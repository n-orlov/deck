package agent

import (
	"reflect"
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
		{name: "a suggestion after the typed text", screen: composer("❯ /rename \x1b[2m[name]\x1b[22m"), want: []string{"/rename"}},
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
		{name: "another name", lines: []string{"/rename gamma"}, want: ComposerOther},
	} {
		if got := ComposerHolds(tc.lines, command); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
