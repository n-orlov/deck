package tmux

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const envMarker = "tmux-env-marker"

// R547: a failed new-session and set-environment name the subcommand and
// tmux's message, and hold no env value, also when the message quotes the
// arguments back.
func TestAFailedTmuxCommandHoldsNoEnvValue(t *testing.T) {
	client := fakeTmuxClient(t, `case "$3" in new-session|set-environment) echo "refused here: $*" >&2; exit 1 ;; esac`)
	_, createErr := client.Create(context.Background(), Launch{Slug: "leak", CWD: t.TempDir(),
		Command: []string{"/bin/sh"}, Env: map[string]string{"MARKED": envMarker}})
	setErr := client.SetEnvironment(context.Background(), "leak", "MARKED", envMarker)
	for subcommand, err := range map[string]error{"new-session": createErr, "set-environment": setErr} {
		if err == nil {
			t.Fatalf("%s did not fail", subcommand)
		}
		text := err.Error()
		if !strings.Contains(text, "tmux -L fake-socket "+subcommand+": exit status 1: refused here: ") {
			t.Errorf("%s error = %q, want the subcommand and tmux's message", subcommand, text)
		}
		if strings.Contains(text, envMarker) {
			t.Errorf("%s error holds the env value: %q", subcommand, text)
		}
	}
}

// The same with a real tmux, which refuses a command longer than it accepts.
func TestARealTmuxRefusalHoldsNoEnvValue(t *testing.T) {
	socket := "priv_runerr_" + filepath.Base(filepath.Dir(t.TempDir()))
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	client := Client{Socket: socket}
	long := envMarker + strings.Repeat("v", 20000)
	_, createErr := client.Create(context.Background(), Launch{Slug: "leak", CWD: t.TempDir(),
		Command: []string{"/bin/sh"}, Env: map[string]string{"MARKED": long}})
	setErr := client.SetEnvironment(context.Background(), "leak", "MARKED", long)
	for subcommand, err := range map[string]error{"new-session": createErr, "set-environment": setErr} {
		if err == nil {
			t.Fatalf("%s did not fail", subcommand)
		}
		text := err.Error()
		if !strings.Contains(text, " "+subcommand+": ") || !strings.Contains(text, "command too long") {
			t.Errorf("%s error = %.200q, want the subcommand and tmux's message", subcommand, text)
		}
		if strings.Contains(text, envMarker) {
			t.Errorf("%s error holds the env value", subcommand)
		}
	}
}

func TestMaskValuesMasksOverlappingOccurrencesAsOne(t *testing.T) {
	got := maskValues("a abcde f ab", []string{"abc", "cde", "", "zz"})
	if want := "a *** f ab"; got != want {
		t.Fatalf("maskValues = %q, want %q", got, want)
	}
}

// Deck's own session context is not masked: tmux's message keeps the slug.
func TestEnvArgValuesLeavesDeckOwnContext(t *testing.T) {
	got := envArgValues([]string{"new-session", "-e", "DECK_SESSION_SLUG=leak", "-e", "DECK_HOME=/h",
		"-e", "A=one", "-e", "DECK_TOKEN=two", "--", "env", "-e", "B=not-read"})
	if strings.Join(got, ",") != "one,two" {
		t.Fatalf("envArgValues = %v, want one,two", got)
	}
}
