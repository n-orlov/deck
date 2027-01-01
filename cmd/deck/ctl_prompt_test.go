package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// ctlPromptPane starts a real pane for slug that draws screen and stays up,
// and waits until it is drawn.
func ctlPromptPane(t *testing.T, slug, screen string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "screen.txt")
	if err := os.WriteFile(file, []byte(strings.TrimRight(screen, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	socket := os.Getenv("DECK_TMUX_SOCKET")
	if out, err := exec.Command("tmux", "-L", socket, "-f", "/dev/null", "new-session", "-d", "-x", "200", "-y", "60", "-s", "deck_"+slug, "cat '"+file+"'; sleep 60").CombinedOutput(); err != nil { //nolint:gosec // a test's own private tmux socket
		t.Skipf("no usable tmux to hold a live pane: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() }) //nolint:gosec // a test's own private tmux socket
	rows := strings.Split(strings.TrimRight(screen, " \n"), "\n")
	last := strings.TrimSpace(ansi.Strip(rows[len(rows)-1]))
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		out, err := exec.Command("tmux", "-L", socket, "capture-pane", "-p", "-t", "deck_"+slug).Output() //nolint:gosec // a test's own private tmux socket
		if err == nil && strings.Contains(string(out), last) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the pane never drew %q: %v: %s", last, err, out)
		}
	}
}

// ctlPromptRecords is everything deck stores about the session: its row, the
// event rows and the audit log.
func ctlPromptRecords(t *testing.T, name string) (row store.Session, events []store.Event, audit string) {
	t.Helper()
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "default")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	row, err = db.GetSession(context.Background(), "id-"+name)
	if err != nil {
		t.Fatal(err)
	}
	events, err = db.ListEvents(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	logged, err := os.ReadFile(filepath.Join(settings.Paths.LogDir, "deck.jsonl"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return row, events, string(logged)
}

func ctlPromptCapture(t *testing.T, path ...string) string {
	t.Helper()
	pane, err := os.ReadFile(filepath.Join(append([]string{"..", "..", "docs", "spikes", "captures"}, path...)...))
	if err != nil {
		t.Fatal(err)
	}
	return string(pane)
}

// R522: prompt prints the screen of a pane that shows a dialog, --json adds the
// trust dialog's options, an idle pane is exit 4, and nothing is written.
func TestCtlPromptReadsTheDialogAndWritesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		agent, capture, reason, selected string
		options                          []string
		code                             int
	}{
		"claude trust": {agent: "claude", capture: "claude/waiting-trust-folder.txt", reason: "folder trust",
			options: []string{"No, exit", "Yes, I trust this folder"}, selected: "No, exit"},
		"agy trust": {agent: "agy", capture: "agy/waiting-trust.txt", reason: "folder trust",
			options: []string{"Yes, I trust this folder", "No, exit"}, selected: "Yes, I trust this folder"},
		"permission": {agent: "claude", capture: "claude/waiting-permission.txt", reason: "permission prompt", options: []string{}},
		"idle":       {agent: "claude", capture: "claude/idle-no-shell.txt", code: ctlExitRefused},
	} {
		t.Run(name, func(t *testing.T) {
			env, slug := seedCtlWaitSession(t, "asking", tc.agent, "idle")
			ctlPromptPane(t, slug, ctlPromptCapture(t, strings.Split(tc.capture, "/")...))
			row, events, audit := ctlPromptRecords(t, "asking")

			code, stdout, stderr := runWithEnv(t, env, "-ctl", "prompt", "asking")
			jsonCode, document, jsonErr := runWithEnv(t, env, "-ctl", "prompt", "#id-asking", "--json")
			if code != tc.code || jsonCode != tc.code {
				t.Fatalf("exit=%d and %d, want %d: %q %q", code, jsonCode, tc.code, stderr, jsonErr)
			}
			if tc.code != 0 {
				if stdout != "" || document != "" || !strings.Contains(stderr, "shows no dialog") {
					t.Fatalf("stdout=%q document=%q stderr=%q", stdout, document, stderr)
				}
			} else {
				_, read, _ := runWithEnv(t, env, "-ctl", "read", "asking", "--pane")
				if stdout != read || stdout == "" {
					t.Fatalf("prompt = %q, want what read --pane prints: %q", stdout, read)
				}
				checkCtlPromptDocument(t, document, ctlPromptView{Session: "asking", ID: "id-asking", Reason: tc.reason,
					Text: strings.TrimSuffix(read, "\n"), Options: tc.options, Selected: tc.selected})
			}

			rowAfter, eventsAfter, auditAfter := ctlPromptRecords(t, "asking")
			if !reflect.DeepEqual(row, rowAfter) || !reflect.DeepEqual(events, eventsAfter) || audit != auditAfter {
				t.Fatalf("prompt wrote something:\nrow %+v -> %+v\nevents %v -> %v\naudit %q -> %q", row, rowAfter, events, eventsAfter, audit, auditAfter)
			}
		})
	}
}

// checkCtlPromptDocument checks `prompt --json` holds exactly the six keys with
// want's values.
func checkCtlPromptDocument(t *testing.T, document string, want ctlPromptView) {
	t.Helper()
	var keyed map[string]any
	var got ctlPromptView
	if err := json.Unmarshal([]byte(document), &keyed); err != nil {
		t.Fatalf("%q: %v", document, err)
	}
	if err := json.Unmarshal([]byte(document), &got); err != nil {
		t.Fatalf("%q: %v", document, err)
	}
	keys := make([]string, 0, len(keyed))
	for key := range keyed {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	if wantKeys := []string{"id", "options", "reason", "selected", "session", "text"}; !slices.Equal(keys, wantKeys) {
		t.Fatalf("keys = %v, want %v", keys, wantKeys)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("document = %+v, want %+v", got, want)
	}
}

// R522: a session with no pane, or one whose pane has ended with the dialog on
// it, shows none (exit 4); a wrong command line is exit 2 and an unknown
// session exit 3; --help names the verb's keys and exits.
func TestCtlPromptRefusals(t *testing.T) {
	env, slug := seedCtlWaitSession(t, "gone", "claude", "stopped")
	refused := func(label string) {
		t.Helper()
		code, stdout, stderr := runWithEnv(t, env, "-ctl", "prompt", "gone")
		if code != ctlExitRefused || stdout != "" || !strings.Contains(stderr, "shows no dialog") {
			t.Fatalf("%s: exit=%d stdout=%q stderr=%q, want 4", label, code, stdout, stderr)
		}
	}
	refused("no pane")

	ctlPromptPane(t, slug, ctlPromptCapture(t, "claude", "waiting-trust-folder.txt"))
	socket := os.Getenv("DECK_TMUX_SOCKET")
	if out, err := exec.Command("tmux", "-L", socket, "set-option", "-w", "-t", "deck_"+slug, "remain-on-exit", "on").CombinedOutput(); err != nil { //nolint:gosec // a test's own private tmux socket
		t.Fatalf("remain-on-exit: %v: %s", err, out)
	}
	if out, err := exec.Command("tmux", "-L", socket, "send-keys", "-t", "deck_"+slug, "C-c").CombinedOutput(); err != nil { //nolint:gosec // a test's own private tmux socket
		t.Fatalf("end the pane: %v: %s", err, out)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		out, err := exec.Command("tmux", "-L", socket, "display-message", "-p", "-t", "deck_"+slug, "#{pane_dead}").Output() //nolint:gosec // a test's own private tmux socket
		if err == nil && strings.TrimSpace(string(out)) == "1" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the pane never ended: %v: %s", err, out)
		}
	}
	refused("ended pane")

	for _, tc := range []struct {
		args []string
		code int
	}{
		{nil, ctlExitUsage},
		{[]string{"gone", "other"}, ctlExitUsage},
		{[]string{"gone", "--force"}, ctlExitUsage},
		{[]string{"absent"}, ctlExitNotFound},
	} {
		if code, stdout, stderr := runWithEnv(t, env, append([]string{"-ctl", "prompt"}, tc.args...)...); code != tc.code || stdout != "" {
			t.Errorf("prompt %v: exit=%d stdout=%q stderr=%q, want %d", tc.args, code, stdout, stderr, tc.code)
		}
	}

	code, stdout, stderr := runWithEnv(t, env, "-ctl", "prompt", "--help")
	flat := strings.Join(strings.Fields(stdout), " ")
	for _, want := range []string{"-ctl prompt <session> [--json]", "session, id, reason, text, options and selected",
		"exit 0", "exit 4", "exit 3", "exit 2", "exit 1", "writes nothing"} {
		if code != 0 || !strings.Contains(flat, want) {
			t.Errorf("prompt --help (exit=%d stderr=%q) lacks %q:\n%s", code, stderr, want, stdout)
		}
	}
}
