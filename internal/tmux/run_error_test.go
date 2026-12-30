package tmux

import (
	"context"
	"errors"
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
		if !strings.Contains(text, "tmux -L fake-socket "+subcommand+": refused here: ") {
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

// The values deck itself sets are held to the same rule: a real "duplicate
// session" refusal quotes the slug, and the socket and exit status can repeat
// the profile and the launch generation.
func TestAFailedNewSessionMasksDeckOwnValuesToo(t *testing.T) {
	socket := "priv_runerr2_" + filepath.Base(filepath.Dir(t.TempDir())) + "-work"
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	launch := Launch{Slug: "leak", CWD: t.TempDir(), Command: []string{"sleep", "60"}, Env: map[string]string{
		"DECK_SESSION_SLUG": "leak", "DECK_PROFILE": "work", "DECK_LAUNCH_GENERATION": "1"}}
	client := Client{Socket: socket}
	if _, err := client.Create(context.Background(), launch); err != nil {
		t.Fatal(err)
	}
	_, err := client.Create(context.Background(), launch)
	if err == nil {
		t.Fatal("the second create did not fail")
	}
	text := err.Error()
	if !strings.Contains(text, " new-session: duplicate session: deck_***") {
		t.Errorf("error = %q, want the subcommand and tmux's message", text)
	}
	for key, value := range launch.Env {
		if strings.Contains(text, value) {
			t.Errorf("error holds %s: %q", key, text)
		}
	}
	// A set-environment value that repeats the session's name is no exception.
	other := Client{Socket: "priv_runerr3_" + filepath.Base(filepath.Dir(t.TempDir()))}
	if err := other.SetEnvironment(context.Background(), "leak", "MARKED", "leak"); err == nil || strings.Contains(err.Error(), "leak") {
		t.Errorf("set-environment error = %v, want one without the value", err)
	}
}

// A tmux that says nothing, is killed or never started leaves only the cause,
// which stays reachable and is masked too.
func TestRunErrorNamesTheCauseWhenTmuxGaveNoReason(t *testing.T) {
	silent := exec.Command("/bin/sh", "-c", "exit 1").Run()
	killed := exec.Command("/bin/sh", "-c", "kill -9 $$").Run()
	missing := &exec.Error{Name: "/opt/leak/tmux", Err: exec.ErrNotFound}
	args := []string{"new-session", "-e", "DECK_LAUNCH_GENERATION=1", "-e", "A=leak", "--", "env"}
	for _, tc := range []struct {
		cause        error
		output, want string
	}{
		{silent, "", "tmux -L s new-session: exit status ***: "},
		{killed, "partial", "tmux -L s new-session: signal: killed: partial"},
		{missing, "", `tmux -L s new-session: exec: "/opt/***/tmux": executable file not found in $PATH: `},
	} {
		err := runError("s", args, tc.cause, []byte(tc.output))
		if err.Error() != tc.want || !errors.Is(err, tc.cause) {
			t.Errorf("runError(%v) = %q, want %q wrapping its cause", tc.cause, err, tc.want)
		}
	}
}

func TestEnvArgValuesReadsEveryValueBeforeTheCommand(t *testing.T) {
	got := envArgValues([]string{"new-session", "-e", "DECK_SESSION_SLUG=leak", "-e", "A=one=1", "-c", "/w", "--", "env", "-e", "B=not-read"})
	if strings.Join(got, ",") != "leak,one=1" {
		t.Fatalf("envArgValues = %v, want leak,one=1", got)
	}
}
