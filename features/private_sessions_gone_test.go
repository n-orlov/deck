package features

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestWaitForPrivateSessionsGone pins the batch form of "the private tmux
// session ... does not exist" against a real tmux server on a private socket:
// it passes only once every named session is absent, and a session whose name
// merely shares a prefix with a named one does not count.
func TestWaitForPrivateSessionsGone(t *testing.T) {
	socket := fmt.Sprintf("deck_test_gone_%d", time.Now().UnixNano())
	tmux := func(args ...string) {
		t.Helper()
		if output, err := exec.Command("tmux", append([]string{"-L", socket}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("tmux %s: %v: %s", strings.Join(args, " "), err, output)
		}
	}
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	ctx := context.Background()

	if err := waitForPrivateSessionsGone(ctx, socket, time.Second, "a", "b"); err != nil {
		t.Fatalf("no server running: %v", err)
	}

	tmux("new-session", "-d", "-s", "bystander", "sleep 60")
	tmux("new-session", "-d", "-s", "a-longer", "sleep 60")
	if err := waitForPrivateSessionsGone(ctx, socket, time.Second, "a", "b"); err != nil {
		t.Fatalf("only unrelated sessions exist: %v", err)
	}

	tmux("new-session", "-d", "-s", "b", "sleep 60")
	err := waitForPrivateSessionsGone(ctx, socket, 100*time.Millisecond, "a", "b")
	if err == nil || !strings.Contains(err.Error(), `"b"`) {
		t.Fatalf("session b exists: err = %v, want one naming b", err)
	}

	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = exec.Command("tmux", "-L", socket, "kill-session", "-t", "b").Run()
	}()
	if err := waitForPrivateSessionsGone(ctx, socket, 3*time.Second, "a", "b"); err != nil {
		t.Fatalf("b killed while waiting: %v", err)
	}
}

// fakeTmuxAnswering puts a tmux on PATH whose n-th list-sessions call prints
// and exits per answers[n-1] ("<exit> <text>"); calls past the last answer
// repeat it.
func fakeTmuxAnswering(t *testing.T, answers ...string) {
	t.Helper()
	dir := t.TempDir()
	var script strings.Builder
	script.WriteString("#!/bin/sh\ncount=$(cat \"$0.count\" 2>/dev/null || echo 0)\ncount=$((count + 1))\necho $count > \"$0.count\"\ncase $count in\n")
	for i, answer := range answers {
		status, text, _ := strings.Cut(answer, " ")
		pattern := fmt.Sprintf("%d)", i+1)
		if i == len(answers)-1 {
			pattern = "*)"
		}
		fmt.Fprintf(&script, "%s printf '%%b' '%s' ; exit %s ;;\n", pattern, text, status)
	}
	script.WriteString("esac\n")
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script.String()), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// TestListPrivateSessionNamesRetriesAServerThatIsExiting pins the settle rule:
// "server exited unexpectedly" is a server going away and is listed again,
// the other answers are taken as they come, and a server that never finishes
// exiting is an error once settle runs out.
func TestListPrivateSessionNamesRetriesAServerThatIsExiting(t *testing.T) {
	ctx := context.Background()
	const exiting = "1 server exited unexpectedly"

	fakeTmuxAnswering(t, exiting, exiting, "0 a\\nb\\n")
	if got, err := listPrivateSessionNames(ctx, "s", time.Second); err != nil || !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("exiting twice then listing: got %v, %v; want [a b]", got, err)
	}

	fakeTmuxAnswering(t, exiting, "1 no server running on /tmp/tmux-1000/s")
	if got, err := listPrivateSessionNames(ctx, "s", time.Second); err != nil || len(got) != 0 {
		t.Fatalf("exiting then gone: got %v, %v; want none", got, err)
	}

	fakeTmuxAnswering(t, "1 error connecting to /tmp/tmux-1000/s (No such file or directory)")
	if got, err := listPrivateSessionNames(ctx, "s", time.Second); err != nil || len(got) != 0 {
		t.Fatalf("no socket file: got %v, %v; want none", got, err)
	}

	fakeTmuxAnswering(t, "1 no sessions")
	if got, err := listPrivateSessionNames(ctx, "s", time.Second); err != nil || len(got) != 0 {
		t.Fatalf("no sessions: got %v, %v; want none", got, err)
	}

	fakeTmuxAnswering(t, "1 protocol version mismatch")
	if _, err := listPrivateSessionNames(ctx, "s", time.Second); err == nil || !strings.Contains(err.Error(), "protocol version mismatch") {
		t.Fatalf("an unrelated failure: err = %v, want it returned", err)
	}

	fakeTmuxAnswering(t, exiting)
	if _, err := listPrivateSessionNames(ctx, "s", 50*time.Millisecond); err == nil || !strings.Contains(err.Error(), "server exited unexpectedly") {
		t.Fatalf("a server that never goes away: err = %v, want the exit reported", err)
	}
}

// TestWaitForPrivateSessionsGoneSettlesAnExitingServer is the batch step over
// the same race: the server answering "exited unexpectedly" and then being
// gone means the named sessions are gone.
func TestWaitForPrivateSessionsGoneSettlesAnExitingServer(t *testing.T) {
	fakeTmuxAnswering(t, "1 server exited unexpectedly", "1 no server running on /tmp/tmux-1000/s")
	if err := waitForPrivateSessionsGone(context.Background(), "s", time.Second, "a", "b"); err != nil {
		t.Fatal(err)
	}
}

// fakeTmuxSlow puts a tmux on PATH whose list-sessions waits delay (seconds,
// fractions allowed) and then prints text and exits status.
func fakeTmuxSlow(t *testing.T, delay string, status int, text string) {
	t.Helper()
	dir := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nsleep %s\nprintf '%%b' '%s'\nexit %d\n", delay, text, status)
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// TestPrivateSessionListingKeepsItsObservationBudget pins that a session
// listing is observed within the budget its caller was given: the listing
// subprocess and every retry wait are spent from that one budget, and an
// answer that arrives after it expired is an error, not an observation.
func TestPrivateSessionListingKeepsItsObservationBudget(t *testing.T) {
	ctx := context.Background()
	const budget = 200 * time.Millisecond

	t.Run("a listing that succeeds only after the budget is an error", func(t *testing.T) {
		fakeTmuxSlow(t, "0.4", 0, "a\\n")
		start := time.Now()
		got, err := listPrivateSessionNames(ctx, "s", budget)
		if err == nil {
			t.Fatalf("listing answered after the budget: got %v, want an error", got)
		}
		if elapsed := time.Since(start); elapsed > 350*time.Millisecond {
			t.Fatalf("listing ran %s past a %s budget", elapsed, budget)
		}
	})

	t.Run("an empty answer after the budget does not pass the no-session assertion", func(t *testing.T) {
		fakeTmuxSlow(t, "0.4", 1, "no server running on /tmp/tmux-1000/s")
		if got, err := listPrivateSessionNames(ctx, "s", budget); err == nil {
			t.Fatalf("a late no-server answer was taken as no sessions: got %v", got)
		}
	})

	t.Run("a server that keeps exiting is abandoned at the budget, not after it", func(t *testing.T) {
		fakeTmuxSlow(t, "0.05", 1, "server exited unexpectedly")
		start := time.Now()
		if _, err := listPrivateSessionNames(ctx, "s", budget); err == nil {
			t.Fatal("a server that never settles was accepted")
		}
		if elapsed := time.Since(start); elapsed > 350*time.Millisecond {
			t.Fatalf("retries ran %s past a %s budget", elapsed, budget)
		}
	})

	t.Run("a transient exit that settles within the budget still succeeds", func(t *testing.T) {
		fakeTmuxAnswering(t, "1 server exited unexpectedly", "1 server exited unexpectedly", "0 a\\n")
		if got, err := listPrivateSessionNames(ctx, "s", time.Second); err != nil || !slices.Equal(got, []string{"a"}) {
			t.Fatalf("got %v, %v; want [a]", got, err)
		}
	})

	t.Run("the batch wait spends one budget across its polls", func(t *testing.T) {
		fakeTmuxSlow(t, "0.4", 0, "a\\n")
		if err := waitForPrivateSessionsGone(ctx, "s", budget, "b"); err == nil {
			t.Fatal("a listing that finished after the wait expired satisfied the assertion")
		}
	})

	t.Run("the batch wait reports sessions still present at the budget", func(t *testing.T) {
		fakeTmuxSlow(t, "0.02", 0, "a\\n")
		start := time.Now()
		err := waitForPrivateSessionsGone(ctx, "s", budget, "a")
		if err == nil || !strings.Contains(err.Error(), `"a"`) {
			t.Fatalf("err = %v, want one naming a", err)
		}
		if elapsed := time.Since(start); elapsed > 350*time.Millisecond {
			t.Fatalf("wait ran %s past a %s budget", elapsed, budget)
		}
	})
}
