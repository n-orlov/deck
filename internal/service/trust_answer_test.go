package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/testexec"
	"github.com/n-orlov/deck/internal/tmux"
)

// stubTrustPrompt is a prompt on a stand-in tmux that keeps showing claude's
// trust dialog. Each command of after is shell text run ahead of the stand-in's
// own answer, from the moment the prompt is returned.
func stubTrustPrompt(t *testing.T, after map[string]string) *TrustPrompt {
	t.Helper()
	screen, err := os.ReadFile("../../docs/spikes/captures/claude/waiting-trust-folder.txt")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, "tmux")
	shim := "#!/bin/sh\ndir='" + dir + "'\n" + `[ -e "$dir/on.$3" ] && . "$dir/on.$3"
case $3 in
  display-message) echo 'sock|100|%1|200|deck_asking|0' ;;
  capture-pane) cat "$dir/screen" ;;
esac
`
	if err := testexec.WriteFile(binary, []byte(shim), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil { //nolint:gosec // G703: names the test itself wrote, inside its own temporary directory
			t.Fatal(err)
		}
	}
	write("screen", string(screen))
	client := tmux.Client{Socket: "stub", Binary: binary}
	pane, err := tmux.NewDispatcher(context.Background(), client, "%1")
	if err != nil {
		t.Fatal(err)
	}
	for command, body := range after {
		write("on."+command, strings.ReplaceAll(body, "$STUB", dir)+"\n")
	}
	return &TrustPrompt{adapter: agent.NewClaude(), pane: pane, client: client}
}

// R522: one deadline of 5 seconds after Enter bounds the whole wait for the
// dialog to go, whichever tmux call is running when it passes. Every stalled
// call here outlasts what is left of it.
func TestTrustDismissalDeadlineBoundsEveryCall(t *testing.T) {
	refused := "echo 'capture refused' >&2; exit 1"
	late := `[ -e "$STUB/first" ] || date +%s%3N >"$STUB/first"
[ $(($(date +%s%3N) - $(cat "$STUB/first"))) -lt 4000 ] || sleep 4`
	for name, tc := range map[string]struct {
		after map[string]string
		want  string
	}{
		"the identity check stalls":  {after: map[string]string{"display-message": "sleep 4"}, want: "not seen to go"},
		"the liveness check stalls":  {after: map[string]string{"capture-pane": refused, "list-panes": "sleep 4; exit 1"}, want: "capture refused"},
		"a read stalls near the end": {after: map[string]string{"capture-pane": late}, want: "still on the screen"},
		"every read is slow":         {after: map[string]string{"capture-pane": "sleep 2.4"}, want: "still on the screen"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			prompt := stubTrustPrompt(t, tc.after)
			began := time.Now()
			err := prompt.Dismissed(context.Background())
			elapsed := time.Since(began)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Dismissed = %v, want %q", err, tc.want)
			}
			if elapsed < trustGoneWait || elapsed > trustGoneWait+1500*time.Millisecond {
				t.Fatalf("Dismissed took %s, want %s", elapsed, trustGoneWait)
			}
		})
	}
}

// R522: a slow read that ends inside the deadline and shows no dialog, or a
// pane that has ended, is a dismissal.
func TestTrustDismissalSeenInsideTheDeadline(t *testing.T) {
	for name, after := range map[string]map[string]string{
		"a slow read without the dialog": {"capture-pane": `sleep 1; : >"$STUB/screen"`},
		"a pane that ended":              {"capture-pane": "exit 1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if err := stubTrustPrompt(t, after).Dismissed(context.Background()); err != nil {
				t.Fatalf("Dismissed = %v, want the dialog gone", err)
			}
		})
	}
}
