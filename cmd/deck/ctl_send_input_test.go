package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
)

// sendPaneScript draws the screen a file holds, again whenever the file
// changes, and logs every byte typed into its pane.
const sendPaneScript = `#!/bin/sh
stty -echo -icanon min 1 time 0
exec 3<&0
cat <&3 >>"$2" &
last=
while :; do
	cur=$(cat "$1")
	if [ "$cur" != "$last" ]; then printf '\033[H\033[2J%s' "$cur"; last=$cur; fi
	sleep 0.02
done
`

// sendPane is a live session's pane whose screen the test changes.
type sendPane struct {
	t                        *testing.T
	target, screen, typedLog string
}

func newSendPane(t *testing.T, slug, screen string) *sendPane {
	t.Helper()
	dir := t.TempDir()
	p := &sendPane{t: t, target: "=deck_" + slug + ":", screen: filepath.Join(dir, "screen"), typedLog: filepath.Join(dir, "typed")}
	script := filepath.Join(dir, "pane.sh")
	for file, content := range map[string]string{script: sendPaneScript, p.screen: screen, p.typedLog: ""} {
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	socket := os.Getenv("DECK_TMUX_SOCKET")
	if out, err := exec.Command("tmux", "-L", socket, "-f", "/dev/null", "new-session", "-d", "-x", "200", "-y", "60", "-s", "deck_"+slug, "sh '"+script+"' '"+p.screen+"' '"+p.typedLog+"'").CombinedOutput(); err != nil { //nolint:gosec // a test's own private tmux socket
		t.Skipf("no usable tmux to hold a live pane: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() }) //nolint:gosec // a test's own private tmux socket
	p.await(screen)
	return p
}

// drawn is a screen as capture-pane prints it without styles.
func drawn(screen string) string {
	lines := strings.Split(ansi.Strip(screen), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], "  ")
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}

func (p *sendPane) await(screen string) {
	p.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		out, err := exec.Command("tmux", "-L", os.Getenv("DECK_TMUX_SOCKET"), "capture-pane", "-p", "-t", p.target).Output() //nolint:gosec // a test's own private tmux socket
		if err == nil && drawn(string(out)) == drawn(screen) {
			return
		}
		if time.Now().After(deadline) {
			p.t.Fatalf("the pane never drew %q: %v: %q", drawn(screen), err, out)
		}
	}
}

// show replaces the screen and waits until the pane has drawn it.
func (p *sendPane) show(screen string) {
	p.t.Helper()
	if err := os.WriteFile(p.screen+".next", []byte(screen), 0o600); err != nil {
		p.t.Fatal(err)
	}
	if err := os.Rename(p.screen+".next", p.screen); err != nil {
		p.t.Fatal(err)
	}
	p.await(screen)
}

// typed is what has been typed into the pane so far.
func (p *sendPane) typed() string {
	p.t.Helper()
	raw, err := os.ReadFile(p.typedLog)
	if err != nil {
		p.t.Fatal(err)
	}
	return string(raw)
}

func (p *sendPane) nothingTyped(when string) {
	p.t.Helper()
	// A key that was sent is read by the pane's cat shortly after.
	time.Sleep(200 * time.Millisecond)
	if got := p.typed(); got != "" {
		p.t.Errorf("%s: typed %q into the pane, want nothing", when, got)
	}
}

// awaitTyped waits until the pane has read the made-up message and its Enter.
func (p *sendPane) awaitTyped() {
	p.t.Helper()
	const message = "made-up message"
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if got := p.typed(); strings.Contains(got, message) && strings.HasSuffix(got, "\n") {
			return
		}
		if time.Now().After(deadline) {
			p.t.Fatalf("the pane was never typed %q: %q", message, p.typed())
		}
	}
}

// Made-up Claude screens.
var sendRule = strings.Repeat("─", 60)

func claudeSendScreen(composer, footer string) string {
	return "● A made-up answer.\n\n" + sendRule + "\n❯ " + composer + "\n" + sendRule + "\n  " + footer
}

var (
	sendEmpty      = claudeSendScreen("", "⏸ manual mode on")
	sendDraft      = claudeSendScreen("half a sentence", "⏸ manual mode on")
	sendSuggestion = claudeSendScreen("\x1b[2mTry \"fix the build\"\x1b[0m", "⏸ manual mode on")
	sendWorking    = claudeSendScreen("", "⏸ manual mode on · esc to interrupt")
)

// sendStore opens the store of the profile the send runs in.
func sendStore(t *testing.T) *store.Store {
	t.Helper()
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "default")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// hookStatus writes a status as the agent's hook does.
func hookStatus(t *testing.T, db *store.Store, status string) {
	t.Helper()
	if err := db.UpdateSessionStatus(context.Background(), store.StatusUpdateInput{
		SessionID: "id-one", Status: status, Reason: "made up", Source: "hook",
		At: time.Now().UnixMilli(), EventKind: "hook." + status,
	}); err != nil {
		t.Error(err)
	}
}

// betweenLooks runs look each time the send has let the pane go, with the
// number of the time, and returns how often it did.
func betweenLooks(t *testing.T, look func(n int, deadline time.Time)) *int {
	t.Helper()
	count := new(int)
	was := ctlSendBetweenLooks
	t.Cleanup(func() { ctlSendBetweenLooks = was })
	ctlSendBetweenLooks = func(deadline time.Time) {
		*count++
		look(*count, deadline)
	}
	return count
}

// sendSession seeds one row of kind with status and a pane drawing screen.
func sendSession(t *testing.T, kind, status, screen string) ([]string, *sendPane) {
	t.Helper()
	env, slug := seedCtlWaitSession(t, "one", kind, status)
	t.Setenv("DECK_RECONCILE_MS", "100")
	env = append(env, "DECK_RECONCILE_MS=100")
	return env, newSendPane(t, slug, screen)
}

func sendOne(t *testing.T, env []string, options ...string) (int, string, string) {
	t.Helper()
	return runWithEnv(t, env, append(append([]string{"-ctl", "send", "one"}, options...), "-m", "made-up message")...)
}

// wantRefused checks a send that ends with code and the cause, nothing typed.
func wantRefused(t *testing.T, pane *sendPane, code int, stdout, stderr string, wantCode int, cause string) {
	t.Helper()
	if code != wantCode || stdout != "" || !strings.Contains(stderr, cause) {
		t.Errorf("exit %d stdout %q stderr %q, want %d, nothing and %q", code, stdout, stderr, wantCode, cause)
	}
	pane.nothingTyped("a refused send")
}

func wantSent(t *testing.T, pane *sendPane, code int, stdout, stderr string) {
	t.Helper()
	if code != 0 || stdout != "one: sent\n" {
		t.Fatalf("exit %d stdout %q stderr %q, want a sent message", code, stdout, stderr)
	}
	pane.awaitTyped()
}

// R556: a dialog on the pane of a row stored as idle is never typed into.
func TestCtlSendNeverTypesIntoADialog(t *testing.T) {
	for _, options := range [][]string{nil, {"--ignore-input"}, {"--wait"}} {
		t.Run(strings.Join(options, ""), func(t *testing.T) {
			env, pane := sendSession(t, "claude", "idle", composerGolden(t, "claude", "dialog"))
			code, stdout, stderr := sendOne(t, env, options...)
			wantRefused(t, pane, code, stdout, stderr, 4, "waiting for an answer")
		})
	}
}

// R556: a dialog that comes up during a wait is exit 6.
func TestCtlSendDialogDuringAWaitIsExit6(t *testing.T) {
	env, pane := sendSession(t, "claude", "idle", sendDraft)
	betweenLooks(t, func(n int, _ time.Time) {
		if n == 1 {
			pane.show(composerGolden(t, "claude", "dialog"))
		}
	})
	code, stdout, stderr := sendOne(t, env, "--wait", "--timeout", "30s")
	wantRefused(t, pane, code, stdout, stderr, 6, "waiting for an answer")
}

// R556: the dialog detector's own refusal, after a wait for idle, is exit 6.
func TestCtlSendDialogAfterTheWaitForIdleIsExit6(t *testing.T) {
	env, pane := sendSession(t, "pi", "running", "Pick one\n  a made-up choice\n↑↓ navigate  enter select  escape/ctrl+c cancel")
	db := sendStore(t)
	timer := time.AfterFunc(500*time.Millisecond, func() { hookStatus(t, db, "idle") })
	defer timer.Stop()
	code, stdout, stderr := sendOne(t, env, "--wait", "--timeout", "30s")
	wantRefused(t, pane, code, stdout, stderr, 6, "waiting for an answer")
}

// keepLeftRename records on the row a rename command deck typed into the
// session's pane and never submitted.
func keepLeftRename(t *testing.T, pane *sendPane) {
	t.Helper()
	ctx := context.Background()
	db := sendStore(t)
	out, err := exec.Command("tmux", "-L", os.Getenv("DECK_TMUX_SOCKET"), "display-message", "-p", "-t", pane.target, "#{pane_id}").Output() //nolint:gosec // a test's own private tmux socket
	if err != nil {
		t.Fatal(err)
	}
	row, err := db.GetSession(ctx, "id-one")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AddSentName(ctx, row.ID, "night"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	if locked, err := db.LockPane(ctx, row.ID, "test", now, now+60000); err != nil || !locked {
		t.Fatalf("lock the pane: %v, %v", locked, err)
	}
	kept, err := db.SetLeftCommand(ctx, store.CommandGuard{SessionID: row.ID, Owner: "test", At: now}, store.LeftCommand{
		Command: "/rename night", Name: "night", Pane: strings.TrimSpace(string(out)), Generation: row.LaunchGeneration,
	})
	if err != nil || !kept {
		t.Fatalf("keep the command: %v, %v", kept, err)
	}
	if err := db.UnlockPane(ctx, row.ID, "test"); err != nil {
		t.Fatal(err)
	}
}

// R556: a dialog that hides a kept command is answered with the dialog's codes
// at once, not as a command deck cannot clear.
func TestCtlSendDialogOverAKeptCommand(t *testing.T) {
	for _, options := range [][]string{nil, {"--wait"}, {"--ignore-input"}} {
		t.Run(strings.Join(options, ""), func(t *testing.T) {
			env, pane := sendSession(t, "claude", "idle", composerGolden(t, "claude", "dialog"))
			keepLeftRename(t, pane)
			code, stdout, stderr := sendOne(t, env, options...)
			wantRefused(t, pane, code, stdout, stderr, 4, "waiting for an answer")
		})
	}
}

// R556: typed text refuses a send that does not wait.
func TestCtlSendRefusesTypedText(t *testing.T) {
	for _, tc := range []struct{ name, kind, screen string }{
		{"claude", "claude", sendDraft},
		{"claude-shell-mode", "claude", composerGolden(t, "claude", "shell-mode")},
		{"codex", "codex", composerGolden(t, "codex", "draft")},
		{"copilot", "copilot", composerGolden(t, "copilot", "draft")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, pane := sendSession(t, tc.kind, "idle", tc.screen)
			code, stdout, stderr := sendOne(t, env)
			wantRefused(t, pane, code, stdout, stderr, 4, "input line")
		})
	}
}

// R556: a suggestion is no typed text, and --ignore-input types over what is.
func TestCtlSendTypesOverASuggestionAndWithIgnoreInput(t *testing.T) {
	for _, tc := range []struct {
		name, screen string
		options      []string
	}{
		{"suggestion", sendSuggestion, nil},
		{"suggestion-golden", composerGolden(t, "claude", "suggestion"), nil},
		{"ignore-input", sendDraft, []string{"--ignore-input"}},
		{"ignore-input-wait", sendDraft, []string{"--ignore-input", "--wait"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, pane := sendSession(t, "claude", "idle", tc.screen)
			looks := betweenLooks(t, func(int, time.Time) {})
			code, stdout, stderr := sendOne(t, env, tc.options...)
			wantSent(t, pane, code, stdout, stderr)
			if *looks != 0 {
				t.Errorf("the send waited %d times", *looks)
			}
		})
	}
}

// R556: a rename command deck cannot clear is refused as before, whatever the
// options ask of typed text.
func TestCtlSendUnclearableRenameStaysRefused(t *testing.T) {
	for _, option := range []string{"--wait", "--ignore-input"} {
		t.Run(option, func(t *testing.T) {
			env, pane := sendSession(t, "claude", "idle", claudeSendScreen("/rename night and more", "⏸ manual mode on"))
			keepLeftRename(t, pane)
			code, stdout, stderr := sendOne(t, env, option)
			wantRefused(t, pane, code, stdout, stderr, 4, "unsent rename command")
		})
	}
}

// R556: where the input line cannot be read the message is typed at once, as
// before.
func TestCtlSendTypesWhereTheInputCannotBeRead(t *testing.T) {
	for _, tc := range []struct{ kind, screen string }{
		{"pi", sendDraft},
		{"qwen", sendDraft},
		{"agy", sendDraft},
		{"shell", sendDraft},
		{"claude", "❯ run the tests\n\n● Starting Claude Code"},
	} {
		for _, options := range [][]string{nil, {"--wait", "--timeout", "30s"}} {
			t.Run(tc.kind+strings.Join(options, ""), func(t *testing.T) {
				env, pane := sendSession(t, tc.kind, "idle", tc.screen)
				if tc.kind == "shell" {
					hookStatus(t, sendStore(t), "running")
				}
				looks := betweenLooks(t, func(int, time.Time) {})
				code, stdout, stderr := sendOne(t, env, options...)
				wantSent(t, pane, code, stdout, stderr)
				if *looks != 0 {
					t.Errorf("the send waited %d times", *looks)
				}
			})
		}
	}
}

// R556: where the input line cannot be read, the state rules and the dialog
// checks still refuse.
func TestCtlSendStillRefusesWhereTheInputCannotBeRead(t *testing.T) {
	probeGolden := func(kind string) string {
		raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "agent", "testdata", "probes", kind, "waiting-permission.txt"))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	for _, tc := range []struct{ name, kind, status, screen, cause string }{
		{"pi-dialog", "pi", "idle", "Pick one\n  a made-up choice\n\x1b[2m↑↓ navigate\x1b[0m  enter select  escape/ctrl+c \x1b[2mcancel\x1b[0m", "waiting for an answer"},
		{"qwen-dialog", "qwen", "idle", probeGolden("qwen"), "waiting for an answer"},
		{"agy-dialog", "agy", "idle", probeGolden("agy"), "waiting for an answer"},
		{"pi-running", "pi", "running", sendEmpty, "running"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, pane := sendSession(t, tc.kind, tc.status, tc.screen)
			code, stdout, stderr := sendOne(t, env)
			wantRefused(t, pane, code, stdout, stderr, 4, tc.cause)
		})
	}
}

// R556: --wait sends once the typed text is gone, and lets the pane go between
// its looks.
func TestCtlSendWaitsForTypedTextToGo(t *testing.T) {
	env, pane := sendSession(t, "claude", "idle", sendDraft)
	db := sendStore(t)
	looks := betweenLooks(t, func(n int, _ time.Time) {
		ctx := context.Background()
		now := time.Now().UnixMilli()
		if locked, err := db.LockPane(ctx, "id-one", "test", now, now+1000); err != nil || !locked {
			t.Errorf("look %d: the pane is still held: %v, %v", n, locked, err)
		}
		if err := db.UnlockPane(ctx, "id-one", "test"); err != nil {
			t.Error(err)
		}
		pane.nothingTyped("while the text is there")
		if n == 2 {
			pane.show(sendEmpty)
		}
	})
	code, stdout, stderr := sendOne(t, env, "--wait", "--timeout", "30s")
	wantSent(t, pane, code, stdout, stderr)
	if *looks < 2 {
		t.Errorf("the send waited %d times, want at least 2", *looks)
	}
}

// R556: typed text that the user submits starts a turn, which the send waits
// for, whether its prompt hook arrives or only the pane shows it.
func TestCtlSendWaitsForTheTurnOfSubmittedText(t *testing.T) {
	for _, hook := range []bool{true, false} {
		name := "late-prompt-hook"
		if hook {
			name = "prompt-hook"
		}
		t.Run(name, func(t *testing.T) {
			env, pane := sendSession(t, "claude", "idle", sendDraft)
			db := sendStore(t)
			looks := betweenLooks(t, func(n int, _ time.Time) {
				pane.nothingTyped("while the turn runs")
				switch n {
				case 1: // the user submits
					pane.show(sendWorking)
					if hook {
						hookStatus(t, db, "running")
					}
				case 5: // the turn ends
					pane.show(sendEmpty)
					hookStatus(t, db, "idle")
				}
			})
			code, stdout, stderr := sendOne(t, env, "--wait", "--timeout", "60s")
			wantSent(t, pane, code, stdout, stderr)
			if *looks < 5 {
				t.Errorf("the send typed after %d looks, during the turn", *looks)
			}
		})
	}
}

// R556: a row that became running during the wait for typed text is waited
// for, whatever its pane shows.
func TestCtlSendTypedWaitWaitsForARunningRow(t *testing.T) {
	env, pane := sendSession(t, "claude", "idle", sendDraft)
	db := sendStore(t)
	idle := false
	betweenLooks(t, func(n int, _ time.Time) {
		pane.nothingTyped("while the row runs")
		switch n {
		case 1:
			hookStatus(t, db, "running")
			pane.show(sendEmpty)
		case 5:
			idle = true
			hookStatus(t, db, "idle")
		}
	})
	code, stdout, stderr := sendOne(t, env, "--wait", "--timeout", "60s")
	wantSent(t, pane, code, stdout, stderr)
	if !idle {
		t.Error("the send typed while the row was running")
	}
}

// R556: a row that changes during the wait for typed text is treated as
// --wait treats it.
func TestCtlSendTypedWaitMeetsAChangedRow(t *testing.T) {
	for _, tc := range []struct {
		status, cause string
		code          int
	}{
		{"waiting", "waiting for an answer", 6},
		{"stopped", "is stopped", 7},
		{"error", "is error", 7},
	} {
		t.Run(tc.status, func(t *testing.T) {
			env, pane := sendSession(t, "claude", "idle", sendDraft)
			db := sendStore(t)
			betweenLooks(t, func(n int, _ time.Time) {
				if n != 1 {
					return
				}
				if tc.status == "stopped" {
					if out, err := exec.Command("tmux", "-L", os.Getenv("DECK_TMUX_SOCKET"), "kill-session", "-t", pane.target).CombinedOutput(); err != nil { //nolint:gosec // a test's own private tmux socket
						t.Errorf("kill the pane: %v: %s", err, out)
					}
					return
				}
				pane.show(sendEmpty)
				hookStatus(t, db, tc.status)
			})
			code, stdout, stderr := sendOne(t, env, "--wait", "--timeout", "30s")
			wantRefused(t, pane, code, stdout, stderr, tc.code, tc.cause)
		})
	}
}

// R556: an `error` row stays sendable while its verdict is the same one.
func TestCtlSendTypedWaitKeepsSendingToTheSameError(t *testing.T) {
	env, pane := sendSession(t, "claude", "error", sendDraft)
	betweenLooks(t, func(n int, _ time.Time) {
		if n == 3 {
			pane.show(sendEmpty)
		}
	})
	code, stdout, stderr := sendOne(t, env, "--wait", "--timeout", "30s")
	wantSent(t, pane, code, stdout, stderr)
}

// R556: --timeout ends the wait for typed text with exit 5.
func TestCtlSendTypedTextOutlastsTheTimeout(t *testing.T) {
	env, pane := sendSession(t, "claude", "idle", sendDraft)
	code, stdout, stderr := sendOne(t, env, "--wait", "--timeout", "1500ms")
	wantRefused(t, pane, code, stdout, stderr, 5, "input line held text")
}

// R556: one --timeout covers the wait for idle and the wait for typed text.
func TestCtlSendOneTimeoutCoversTheWholeWait(t *testing.T) {
	const timeout = 6 * time.Second
	env, pane := sendSession(t, "claude", "running", sendDraft)
	db := sendStore(t)
	idleAt := make(chan time.Time, 1)
	timer := time.AfterFunc(time.Second, func() {
		idleAt <- time.Now()
		hookStatus(t, db, "idle")
	})
	defer timer.Stop()
	var deadline time.Time
	betweenLooks(t, func(_ int, d time.Time) { deadline = d })
	code, stdout, stderr := sendOne(t, env, "--wait", "--timeout", timeout.String())
	wantRefused(t, pane, code, stdout, stderr, 5, "input line held text")
	select {
	case at := <-idleAt:
		if deadline.IsZero() || !deadline.Before(at.Add(timeout)) {
			t.Errorf("the deadline %v of the wait for typed text does not count the wait for idle, which ended after %v", deadline, at)
		}
	default:
		t.Error("the send ended before the session was idle")
	}
}

// heldSend runs a send while another delivery holds the pane. meanwhile runs
// once the send is waiting for the pane, which is let go when it returns.
func heldSend(t *testing.T, env []string, db *store.Store, meanwhile func(), options ...string) (code int, stdout, stderr string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UnixMilli()
	if locked, err := db.LockPane(ctx, "id-one", "test", now, now+60000); err != nil || !locked {
		t.Fatalf("hold the pane: %v, %v", locked, err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		code, stdout, stderr = sendOne(t, env, options...)
	}()
	time.Sleep(time.Second)
	meanwhile()
	if err := db.UnlockPane(ctx, "id-one", "test"); err != nil {
		t.Error(err)
	}
	<-done
	return code, stdout, stderr
}

// R556: each agent's pane is judged as it is when the send has it, so a dialog
// that came up while another delivery held the pane is never typed into.
func TestCtlSendDialogWhileThePaneWasHeld(t *testing.T) {
	probes := filepath.Join("..", "..", "internal", "agent", "testdata", "probes")
	screen := func(kind, name string) string {
		raw, err := os.ReadFile(filepath.Join(probes, kind, name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	for _, tc := range []struct{ name, kind, before, dialog string }{
		{"claude", "claude", sendEmpty, composerGolden(t, "claude", "dialog")},
		{"qwen-permission", "qwen", screen("qwen", "idle"), screen("qwen", "waiting-permission")},
		{"qwen-question", "qwen", screen("qwen", "idle"), screen("qwen", "waiting-question")},
		{"agy-permission", "agy", screen("agy", "idle"), screen("agy", "waiting-permission")},
		{"agy-question", "agy", screen("agy", "idle"), screen("agy", "waiting-question")},
		{"agy-trust", "agy", screen("agy", "idle"), screen("agy", "waiting-trust")},
	} {
		for _, options := range [][]string{nil, {"--ignore-input"}} {
			t.Run(tc.name+strings.Join(options, ""), func(t *testing.T) {
				env, pane := sendSession(t, tc.kind, "idle", tc.before)
				code, stdout, stderr := heldSend(t, env, sendStore(t), func() { pane.show(tc.dialog) }, options...)
				wantRefused(t, pane, code, stdout, stderr, 4, "waiting for an answer")
			})
		}
	}
}

// R556: --timeout also ends the first look's wait for the pane, whether the
// send waited for idle before it or not: nothing is typed after the deadline,
// though the input line is empty by then.
func TestCtlSendTimeoutWhileThePaneIsHeld(t *testing.T) {
	for _, tc := range []struct {
		name, status, screen, cause string
		options                     []string
	}{
		{"typed-text", "idle", sendDraft, "input line held text", nil},
		{"typed-text-after-idle", "running", sendDraft, "input line held text", nil},
		{"empty", "idle", sendEmpty, "timed out waiting to type", nil},
		{"ignore-input", "idle", sendDraft, "timed out waiting to type", []string{"--ignore-input"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, pane := sendSession(t, "claude", tc.status, tc.screen)
			db := sendStore(t)
			code, stdout, stderr := heldSend(t, env, db, func() {
				if tc.status == "running" {
					hookStatus(t, db, "idle")
				}
				time.Sleep(3 * time.Second)
				pane.show(sendEmpty)
			}, append([]string{"--wait", "--timeout", "2500ms"}, tc.options...)...)
			wantRefused(t, pane, code, stdout, stderr, 5, tc.cause)
			if tc.name == "ignore-input" && strings.Contains(stderr, "input line") {
				t.Errorf("stderr %q names the input line, which --ignore-input does not read", stderr)
			}
		})
	}
}

// lapsedContext is a context whose deadline has passed by the clock while its
// timer has not fired: Err is still nil.
type lapsedContext struct{ context.Context }

func (lapsedContext) Deadline() (time.Time, bool) { return time.Now().Add(-time.Second), true }

// R556: a --timeout that has passed by the clock is a timeout at the pane-lock
// write, which answers by the clock, before the send's context says so.
func TestCtlSendDeadlinePassedBeforeItsTimer(t *testing.T) {
	usual := ctlSendContext
	t.Cleanup(func() { ctlSendContext = usual })
	ctlSendContext = func(w *ctlWaiter) (context.Context, context.CancelFunc) {
		ctx, cancel := usual(w)
		return lapsedContext{ctx}, cancel
	}
	env, pane := sendSession(t, "claude", "idle", sendEmpty)
	code, stdout, stderr := sendOne(t, env, "--wait", "--timeout", "1m")
	wantRefused(t, pane, code, stdout, stderr, 5, "timed out waiting to type")
}

// slowDispatch puts a tmux on PATH that takes longer than bound to answer the
// dispatcher's read of the pane's identity, the last step before a key.
func slowDispatch(t *testing.T, bound time.Duration) {
	t.Helper()
	realTmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	shim := fmt.Sprintf("#!/bin/sh\ncase \"$*\" in *'display-message -p -t %%'*'#{socket_path}|#{pid}|'*) sleep %d;; esac\nexec '%s' \"$@\"\n",
		int(bound/time.Second)+1, realTmux)
	if err := testexec.WriteFile(filepath.Join(dir, "tmux"), []byte(shim), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// R556: a --timeout that passes between the look at the input line and the
// first key still ends the send with nothing typed.
func TestCtlSendTimeoutStraightBeforeTheFirstKey(t *testing.T) {
	const timeout = 3 * time.Second
	for _, tc := range []struct{ name, screen, cause string }{
		{"typed-text-cleared", sendDraft, "input line held text"},
		{"empty", sendEmpty, "timed out waiting to type"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, pane := sendSession(t, "claude", "idle", tc.screen)
			slowDispatch(t, timeout)
			betweenLooks(t, func(n int, _ time.Time) {
				if n == 1 {
					pane.show(sendEmpty)
				}
			})
			code, stdout, stderr := sendOne(t, env, "--wait", "--timeout", timeout.String())
			wantRefused(t, pane, code, stdout, stderr, 5, tc.cause)
		})
	}
}

// R556: a --timeout that runs out on a rename deck cannot clear leaves the
// rename as the cause.
func TestCtlSendUnclearableRenameOutlastsTheTimeout(t *testing.T) {
	env, pane := sendSession(t, "claude", "idle", claudeSendScreen("/rename night and more", "⏸ manual mode on"))
	keepLeftRename(t, pane)
	code, stdout, stderr := sendOne(t, env, "--wait", "--timeout", "1500ms")
	wantRefused(t, pane, code, stdout, stderr, 4, "unsent rename command")
}
