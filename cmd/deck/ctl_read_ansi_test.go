package main

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

// ctlAnsiScreen is a made-up screen: a dimmed text, a hyperlink (OSC 8), the
// line-drawing charset (SO/SI in a capture) and a red text.
const ctlAnsiScreen = "ready\n" +
	"\x1b[2ma dim suggestion\x1b[0m\n" +
	"\x1b]8;;http://example.test\x1b\\a link\x1b]8;;\x1b\\ \x1b(0lqk\x1b(B\n" +
	"\x1b[31mred\x1b[0m\n" +
	"last row"

var ctlAnySGR = regexp.MustCompile("\x1b\\[[0-9;:]*m")

// ctlReadText runs a read that must succeed and returns its text: stdout, or
// the "text" of its --json document.
func ctlReadText(t *testing.T, env []string, args ...string) string {
	t.Helper()
	code, stdout, stderr := runWithEnv(t, env, append([]string{"-ctl", "read"}, args...)...)
	if code != 0 {
		t.Fatalf("read %v: exit=%d %q", args, code, stderr)
	}
	if args[len(args)-1] != "--json" {
		return strings.TrimSuffix(stdout, "\n")
	}
	var view ctlReadView
	if err := json.Unmarshal([]byte(stdout), &view); err != nil || view.Source != "pane" {
		t.Fatalf("read %v = %q (%v), want a pane document", args, stdout, err)
	}
	return view.Text
}

// R557: --ansi keeps the pane's SGR sequences and no other escape sequence, in
// the human output and in --json; without it the text is plain.
func TestCtlReadAnsiKeepsColourAndStyleOnly(t *testing.T) {
	for agentKind, pane := range map[string][]string{"claude": {"--pane"}, "shell": nil} {
		t.Run(agentKind, func(t *testing.T) {
			env, slug := seedCtlWaitSession(t, "styled", agentKind, "idle")
			ctlPromptPane(t, slug, ctlAnsiScreen)
			read := func(options ...string) string {
				return ctlReadText(t, env, append(append([]string{"styled"}, pane...), options...)...)
			}
			const text = "ready\na dim suggestion\na link lqk\nred\nlast row"
			for _, options := range [][]string{nil, {"--json"}, {"--lines", "50"}} {
				if plain := read(options...); plain != text {
					t.Errorf("without --ansi %v: %q, want %q", options, plain, text)
				}
				styled := read(append([]string{"--ansi"}, options...)...)
				for _, want := range []string{"\x1b[2ma dim suggestion\x1b[0m", "\x1b[31mred"} {
					if !strings.Contains(styled, want) {
						t.Errorf("--ansi %v: %q, want it to hold %q", options, styled, want)
					}
				}
				if got := ctlAnySGR.ReplaceAllString(styled, ""); got != text {
					t.Errorf("--ansi %v without its SGR sequences: %q, want %q", options, got, text)
				}
			}
		})
	}
}

// R557: --ansi without a pane read is exit 2 with nothing on stdout.
func TestCtlReadAnsiNeedsAPaneRead(t *testing.T) {
	env, slug := seedCtlWaitSession(t, "styled", "claude", "idle")
	ctlPromptPane(t, slug, ctlAnsiScreen)
	for _, args := range [][]string{{"styled", "--ansi"}, {"--ansi", "styled", "--json"}} {
		code, stdout, stderr := runWithEnv(t, env, append([]string{"-ctl", "read"}, args...)...)
		if code != ctlExitUsage || stdout != "" || !strings.Contains(stderr, "--ansi needs --pane") {
			t.Errorf("read %v: exit=%d stdout=%q stderr=%q, want 2, nothing and the reason", args, code, stdout, stderr)
		}
	}
}
