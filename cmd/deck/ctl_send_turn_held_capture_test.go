package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/testexec"
)

// logPaneCalls puts a tmux on PATH that notes each capture-pane and send-keys
// call and hands it on unchanged. The returned func reports the captures made
// before the first key, and whether a key was handed to tmux at all.
func logPaneCalls(t *testing.T) func() (int, bool) {
	t.Helper()
	realTmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	log := filepath.Join(bin, "tmux-calls")
	t.Setenv("SEND_CAPTURE_REAL_TMUX", realTmux)
	t.Setenv("SEND_CAPTURE_TMUX_CALLS", log)
	wrapper := `#!/bin/sh
for arg in "$@"; do
  case "$arg" in
    capture-pane|send-keys) printf '%s\n' "$arg" >> "$SEND_CAPTURE_TMUX_CALLS"; break ;;
  esac
done
exec "$SEND_CAPTURE_REAL_TMUX" "$@"
`
	if err := testexec.WriteFile(filepath.Join(bin, "tmux"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() (int, bool) {
		t.Helper()
		body, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		before, _, typed := strings.Cut(string(body), "send-keys\n")
		return strings.Count(before, "capture-pane\n"), typed
	}
}

// R556: a send reads the pane once before its first key, for --wait-turn too:
// what says no dialog and no typed text is what the turn's boundary reads.
func TestSendWaitTurnTakesOnePaneCaptureBeforeTheMessage(t *testing.T) {
	idle := func(kind string) string {
		raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "agent", "testdata", "probes", kind, "idle.txt"))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	for _, tc := range []struct {
		name, kind, screen string
		options            []string
	}{
		{"claude", "claude", sendEmpty, nil},
		{"claude-wait", "claude", sendEmpty, []string{"--wait"}},
		{"claude-ignore-input", "claude", sendDraft, []string{"--ignore-input"}},
		{"codex", "codex", composerGolden(t, "codex", "empty"), nil},
		{"copilot", "copilot", composerGolden(t, "copilot", "empty"), nil},
		{"pi", "pi", idle("pi"), nil},
		{"qwen", "qwen", idle("qwen"), nil},
		{"agy", "agy", idle("agy"), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newTurnRig(t, tc.kind, "idle", tc.screen)
			calls := logPaneCalls(t)
			ctlSendBeforeRecord = func() { r.hook("idle", "stop") }
			r.ends(r.send(append([]string{"--timeout", "30s"}, tc.options...)...), 0, "")
			if captures, typed := calls(); !typed || captures != 1 {
				t.Errorf("%d pane captures before the first key (key handed to tmux: %t), want 1", captures, typed)
			}
		})
	}
}

// R556: a refusal of --wait-turn takes the one capture too, and types nothing.
func TestSendWaitTurnRefusesOnItsOneCapture(t *testing.T) {
	for _, tc := range []struct{ name, screen, cause string }{
		{"dialog", composerGolden(t, "claude", "dialog"), "waiting for an answer"},
		{"typed-text", sendDraft, "typed text in its input line"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newTurnRig(t, "claude", "idle", tc.screen)
			calls := logPaneCalls(t)
			code := r.send("--timeout", "30s")
			wantRefused(t, r.pane, code, r.stdout.String(), r.stderr.String(), 4, tc.cause)
			if captures, typed := calls(); typed || captures != 1 {
				t.Errorf("%d pane captures (key handed to tmux: %t), want 1 and no key", captures, typed)
			}
		})
	}
}

// scroll draws a screen taller than the pane: top, many filler lines, then
// bottom, which leaves top in the scrollback only. The screen that was there,
// composer and all, is not kept above it.
func scroll(t *testing.T, pane *sendPane, top, bottom string) {
	t.Helper()
	pane.show("about to draw")
	if out, err := exec.Command("tmux", "-L", os.Getenv("DECK_TMUX_SOCKET"), "clear-history", "-t", pane.target).CombinedOutput(); err != nil { //nolint:gosec // a test's own private tmux socket
		t.Fatalf("clear-history: %v: %s", err, out)
	}
	screen := top + strings.Repeat("\n  more of the made-up output", 70) + "\n\n" + bottom
	if err := os.WriteFile(pane.screen+".next", []byte(screen), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(pane.screen+".next", pane.screen); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		out, err := exec.Command("tmux", "-L", os.Getenv("DECK_TMUX_SOCKET"), "capture-pane", "-p", "-S", "-200", "-t", pane.target).Output() //nolint:gosec // a test's own private tmux socket
		if err == nil && strings.HasSuffix(drawn(string(out)), drawn(screen)) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the pane never drew the tall screen: %v: %q", err, out)
		}
	}
}

// R558: the error the pane held at the submission is probed in the rows above
// the screen too, as every later sample is, so it does not end the wait.
func TestSendWaitTurnKnowsAnOldErrorAboveTheScreen(t *testing.T) {
	composer := sendRule + "\n❯ \n" + sendRule + "\n  ⏸ manual mode on"
	r := newTurnRig(t, "claude", "idle", sendEmpty)
	scroll(t, r.pane, "  ⎿  API Error: a made-up failure", composer)
	r.script()
	r.goesOn(r.send("--timeout", "3500ms"))
	if len(r.samples) == 0 || r.samples[0] != "error" {
		t.Errorf("samples %q, want the old error sampled", r.samples)
	}
}

// R556: a dialog and typed text count on the visible screen only, though the
// capture that is judged reaches above it.
func TestSendJudgesTheScreenNotTheRowsAboveIt(t *testing.T) {
	t.Run("an old dialog above the screen", func(t *testing.T) {
		r := newTurnRig(t, "claude", "idle", sendEmpty)
		scroll(t, r.pane, composerGolden(t, "claude", "dialog"), sendEmpty)
		ctlSendBeforeRecord = func() { r.hook("idle", "stop") }
		r.ends(r.send("--timeout", "30s"), 0, "")
	})
	t.Run("typed text under a long scrollback", func(t *testing.T) {
		env, pane := sendSession(t, "claude", "idle", sendEmpty)
		scroll(t, pane, "● A made-up answer.", sendDraft)
		code, stdout, stderr := sendOne(t, env)
		wantRefused(t, pane, code, stdout, stderr, 4, "typed text in its input line")
	})
	t.Run("a suggestion under a long scrollback", func(t *testing.T) {
		env, pane := sendSession(t, "claude", "idle", sendEmpty)
		scroll(t, pane, "\x1b[31m● a made-up red answer", sendSuggestion)
		code, stdout, stderr := sendOne(t, env)
		if code != 0 || stdout != "one: sent\n" {
			t.Errorf("exit %d stdout %q stderr %q, want the message sent", code, stdout, stderr)
		}
		pane.awaitTyped()
	})
}
