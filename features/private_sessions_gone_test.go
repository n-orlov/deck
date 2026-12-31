package features

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/testexec"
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
	if err := testexec.WriteFile(filepath.Join(dir, "tmux"), []byte(script.String()), 0o755); err != nil {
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

	// The settle's own case runs the retry loop on one observed shutdown
	// response, so the 50ms is spent on the listing rule and not on how
	// quickly the OS forks a subprocess.
	exitingRun := func(context.Context, string) ([]byte, error) {
		return []byte("server exited unexpectedly\n"), errors.New("exit status 1")
	}
	if _, err := listPrivateSessionNamesWith(ctx, "s", time.Now().Add(50*time.Millisecond), exitingRun); err == nil || !strings.Contains(err.Error(), "server exited unexpectedly") {
		t.Fatalf("a server that never goes away: err = %v, want the exit reported", err)
	}
}

// TestListPrivateSessionNamesReportsWhatWasObserved pins what a listing that
// runs out of budget reports: the last answer it observed, whether or not the
// attempts after it were cut off silent, and nothing when it observed none.
func TestListPrivateSessionNamesReportsWhatWasObserved(t *testing.T) {
	ctx := context.Background()
	const settle = 50 * time.Millisecond
	cutOff := func(ctx context.Context, _ string) ([]byte, error) {
		<-ctx.Done()
		return nil, errors.New("signal: killed")
	}
	answering := func(answers ...string) listSessionsRun {
		calls := 0
		return func(ctx context.Context, socket string) ([]byte, error) {
			calls++
			if calls > len(answers) {
				return cutOff(ctx, socket)
			}
			return []byte(answers[calls-1]), errors.New("exit status 1")
		}
	}

	t.Run("an exit followed by attempts cut off silent is reported as the exit", func(t *testing.T) {
		_, err := listPrivateSessionNamesWith(ctx, "s", time.Now().Add(settle), answering("server exited unexpectedly"))
		if !errors.Is(err, errListingDeadline) || !strings.Contains(err.Error(), "server exited unexpectedly") {
			t.Fatalf("err = %v, want the deadline error carrying the exit", err)
		}
	})

	t.Run("a listing that never answered reports no answer", func(t *testing.T) {
		_, err := listPrivateSessionNamesWith(ctx, "s", time.Now().Add(settle), cutOff)
		if !errors.Is(err, errListingDeadline) || strings.Contains(err.Error(), "server exited unexpectedly") {
			t.Fatalf("err = %v, want the deadline error with no invented answer", err)
		}
	})

	t.Run("a later observed answer replaces the earlier one", func(t *testing.T) {
		_, err := listPrivateSessionNamesWith(ctx, "s", time.Now().Add(time.Second), answering("server exited unexpectedly", "protocol version mismatch"))
		if err == nil || !strings.Contains(err.Error(), "protocol version mismatch") || strings.Contains(err.Error(), "server exited unexpectedly") {
			t.Fatalf("err = %v, want the later answer", err)
		}
	})

	t.Run("an exit that settles into a list is taken", func(t *testing.T) {
		calls := 0
		run := func(context.Context, string) ([]byte, error) {
			calls++
			if calls == 1 {
				return []byte("server exited unexpectedly"), errors.New("exit status 1")
			}
			return []byte("a\nb\n"), nil
		}
		got, err := listPrivateSessionNamesWith(ctx, "s", time.Now().Add(time.Second), run)
		if err != nil || !slices.Equal(got, []string{"a", "b"}) {
			t.Fatalf("got %v, %v; want [a b]", got, err)
		}
	})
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
	if err := testexec.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o755); err != nil {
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

// The replay step reads the fixture's replay receipts, so the resumed pane's
// short life never matters: a receipt is found by its conversation AND the
// launch generation of the one resume being checked; another conversation's
// line, an earlier launch's line and a malformed line are never taken for it.
func TestReplayReceiptForFindsOnlyTheNamedResumesReceipt(t *testing.T) {
	const log = "id-alpha g2 d-alpha\nid-beta g1 d-first\nid-beta g2 d-beta\nid-beta d-two-field\nid-beta g3 d-x extra\n"
	if got, found, others := replayReceiptFor(log, "id-beta", "g2"); !found || got != "d-beta" || others != 1 {
		t.Fatalf("replayReceiptFor(beta, g2) = %q, %v, %d, want its own receipt and one other launch", got, found, others)
	}
	if got, found, _ := replayReceiptFor(log, "id-beta", "g1"); !found || got != "d-first" {
		t.Fatalf("replayReceiptFor(beta, g1) = %q, %v, want the first launch's receipt", got, found)
	}
	if got, found, others := replayReceiptFor(log, "id-beta", "g3"); found || others != 2 {
		t.Fatalf("replayReceiptFor(beta, g3) = %q, %v, %d, want none: earlier launches never answer for a later one", got, found, others)
	}
	if got, found, _ := replayReceiptFor(log, "id-gamma", "g2"); found {
		t.Fatalf("replayReceiptFor(gamma) = %q, true, want none for a conversation never resumed", got)
	}
	if _, found, _ := replayReceiptFor("", "id-beta", "g2"); found {
		t.Fatal("replayReceiptFor on an empty log found a receipt")
	}
}

// runFakeClaude runs the real cmd/fake-claude binary the way a deck pane does:
// in workDir, with the fixture HOME, the scenario DECK_HOME and the launch
// generation deck exported for this launch, writing its pane output to stdout.
func runFakeClaude(t *testing.T, binary, workDir, home, deckHome, generation string, stdout *os.File, args ...string) {
	t.Helper()
	command := exec.Command(binary, args...)
	command.Dir = workDir
	command.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "DECK_HOME=" + deckHome}
	if generation != "" {
		command.Env = append(command.Env, "DECK_LAUNCH_GENERATION="+generation)
	}
	command.Stdout = stdout
	var stderr strings.Builder
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		t.Fatalf("fake-claude %v: %v (%d bytes of stderr)", args[0], err, stderr.Len())
	}
}

// The S10 assertion end to end against the real fixture: a resume's rendered
// replay is acknowledged under its own launch generation; a later resume of
// the same conversation whose replay never reached the pane is NOT
// acknowledged by the earlier resume's receipt; another conversation's resume
// under the same generation is not taken for it; a row with no launch
// generation is refused rather than matched loosely; and no receipt, log file
// or diagnostic carries a synthetic value the pane rendered, including a
// diagnostic about a malformed transcript entry holding that value.
func TestReplayReceiptAttestsTheSpecificResumeWithoutPaneText(t *testing.T) {
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, "fake-claude")
	if output, err := memoGoBuild(context.Background(), root, binary, "./cmd/fake-claude"); err != nil {
		t.Fatalf("build fake-claude: %v\n%s", err, output)
	}
	home, deckHome, workDir := filepath.Join(dir, "home"), filepath.Join(dir, "deck-home"), filepath.Join(dir, "work")
	for _, d := range []string{home, deckHome, workDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const (
		alphaID, betaID = "123e4567-e89b-12d3-a456-426614174000", "123e4567-e89b-12d3-a456-426614174001"
		alphaMarker     = "SYNTHETIC-ALPHA-PANE-MARKER-41c2"
		betaMarker      = "sk-synthetic-beta-secret-0123456789"
	)
	pane := func(name string) *os.File {
		t.Helper()
		file, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = file.Close() })
		return file
	}
	runFakeClaude(t, binary, workDir, home, deckHome, "", pane("create-alpha.out"), "--session-id", alphaID, alphaMarker)
	runFakeClaude(t, binary, workDir, home, deckHome, "", pane("create-beta.out"), "--session-id", betaID, betaMarker)
	project := agent.ClaudeProjectDir(workDir)
	transcript := func(id string) string { return filepath.Join(home, ".claude", "projects", project, id+".jsonl") }
	betaOwn, err := transcriptLastMessage(transcript(betaID), "beta")
	if err != nil || betaOwn != betaMarker {
		t.Fatalf("beta's transcript last message = %v, %v", betaOwn != "", err)
	}
	alphaOwn, err := transcriptLastMessage(transcript(alphaID), "alpha")
	if err != nil || alphaOwn != alphaMarker {
		t.Fatalf("alpha's transcript last message = %v, %v", alphaOwn != "", err)
	}
	receipts := filepath.Join(deckHome, "log", "fake-claude-replay-receipts.log")
	beta := func(generation string) replayResume {
		return replayResume{session: "beta", other: "alpha", conversationID: betaID, launchGeneration: generation}
	}
	var diagnostics []string
	refused := func(what string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s was acknowledged", what)
			return
		}
		diagnostics = append(diagnostics, err.Error())
	}

	// A rendered resume is acknowledged under its own generation.
	firstPane := pane("resume-beta-1.out")
	runFakeClaude(t, binary, workDir, home, deckHome, "1111111111111111", firstPane, "--resume", betaID)
	if rendered, _ := os.ReadFile(firstPane.Name()); !strings.Contains(string(rendered), betaMarker) {
		t.Fatal("the resume did not render beta's message to its pane")
	}
	if err := awaitReplayReceipt(receipts, beta("1111111111111111"), betaOwn, alphaOwn, time.Second); err != nil {
		t.Fatalf("a correct replay was refused: %v", err)
	}

	// A second resume whose replay could not be written to its pane leaves no
	// receipt of its own, and the first resume's receipt does not answer for it.
	full, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
	if err != nil {
		t.Skipf("no /dev/full to stand in for an unwritable pane: %v", err)
	}
	t.Cleanup(func() { _ = full.Close() })
	runFakeClaude(t, binary, workDir, home, deckHome, "2222222222222222", full, "--resume", betaID)
	refused("an unrendered later resume", awaitReplayReceipt(receipts, beta("2222222222222222"), betaOwn, alphaOwn, 100*time.Millisecond))

	// Alpha's resume under a generation beta's own resume would carry is never
	// taken for beta's.
	runFakeClaude(t, binary, workDir, home, deckHome, "3333333333333333", pane("resume-alpha.out"), "--resume", alphaID)
	refused("another conversation's receipt under the same generation", awaitReplayReceipt(receipts, beta("3333333333333333"), betaOwn, alphaOwn, 100*time.Millisecond))

	// A row with no launch generation cannot name one resume; it is refused.
	refused("a row with no launch generation", awaitReplayReceipt(receipts, beta(""), betaOwn, alphaOwn, 100*time.Millisecond))

	// A receipt whose digest is alpha's replay is refused as beta's.
	refused("a receipt of alpha's replay checked as beta's", awaitReplayReceipt(receipts, replayResume{session: "beta", other: "alpha", conversationID: alphaID, launchGeneration: "3333333333333333"}, betaOwn, alphaOwn, 100*time.Millisecond))

	// A malformed transcript entry holding a value the pane rendered is
	// reported by number and size, never quoted: a syntax error, a type error
	// (a bare JSON string where an entry object belongs) and a truncated entry.
	for name, entry := range map[string]string{
		"syntax":    `{"message": "` + betaMarker + `" garbage}`,
		"type":      `"` + betaMarker + `"`,
		"truncated": `{"message": "` + alphaMarker,
	} {
		path := filepath.Join(dir, "malformed-"+name+".jsonl")
		if err := os.WriteFile(path, []byte(`{"message": "fine"}`+"\n"+entry+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := transcriptLastMessage(path, "beta")
		refused("a malformed "+name+" entry", err)
	}

	for _, diagnostic := range diagnostics {
		for _, marker := range []string{alphaMarker, betaMarker} {
			if strings.Contains(diagnostic, marker) {
				t.Errorf("diagnostic carries a value the pane rendered: %q", diagnostic)
			}
		}
	}
	entries, err := os.ReadDir(filepath.Join(deckHome, "log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(deckHome, "log", entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, marker := range []string{alphaMarker, betaMarker} {
			if strings.Contains(string(data), marker) {
				t.Errorf("log file %s carries a value the pane rendered", entry.Name())
			}
		}
	}
}

// A receipt is acknowledged only when it is the digest of the session's own
// last message's replay line; another session's, a stale one and a garbled one
// are refused, and no diagnostic repeats the replayed text.
func TestCheckReplayReceiptAcknowledgesOnlyTheOwnReplay(t *testing.T) {
	const own, others = "SYNTHETIC-OWN-PANE-VALUE", "SYNTHETIC-OTHER-PANE-VALUE"
	if err := checkReplayReceipt("beta", "alpha", replayLineDigest(own), own, others); err != nil {
		t.Fatalf("a correct replay was refused: %v", err)
	}
	for name, digest := range map[string]string{
		"the other session's replay": replayLineDigest(others),
		"an unrelated replay":        replayLineDigest("something else"),
		"the bare message digest":    replayLineDigest(own)[:20],
		"an empty digest":            "",
	} {
		err := checkReplayReceipt("beta", "alpha", digest, own, others)
		if err == nil {
			t.Errorf("%s was acknowledged", name)
			continue
		}
		if strings.Contains(err.Error(), own) || strings.Contains(err.Error(), others) {
			t.Errorf("%s: diagnostic repeats the replayed text: %v", name, err)
		}
	}
	// A conversation whose own message equals the other's is still just its own.
	if err := checkReplayReceipt("beta", "alpha", replayLineDigest(own), own, own); err != nil {
		t.Fatalf("identical messages: %v", err)
	}
}
