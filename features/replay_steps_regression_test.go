package features

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/agent"
)

// buildReplayFixture builds the real cmd/fake-claude binary and the fixture
// HOME, DECK_HOME and shared working directory a deck pane would run it with.
func buildReplayFixture(t *testing.T) (dir, binary, home, deckHome, workDir string) {
	t.Helper()
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	binary = filepath.Join(dir, "fake-claude")
	if output, err := memoGoBuild(context.Background(), root, binary, "./cmd/fake-claude"); err != nil {
		t.Fatalf("build fake-claude: %v\n%s", err, output)
	}
	home, deckHome, workDir = filepath.Join(dir, "home"), filepath.Join(dir, "deck-home"), filepath.Join(dir, "work")
	for _, d := range []string{home, deckHome, workDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return dir, binary, home, deckHome, workDir
}

// The replay S10 accepts is the latest turn the conversation saved before the
// resume, read before the resume starts, never the transcript as the resume
// left it. Here beta's launch prompt is followed by a newer saved turn, and
// the resume carries the launch prompt on its argv again (as a session whose
// prompt rides persistent launch args would): the real fixture must replay the
// newer turn, the S10 check must acknowledge exactly that, and a receipt of
// the older launch prompt, or of a prompt the resume itself submitted, is
// refused, with no diagnostic or log file carrying any of the three values.
func TestReplayReceiptMustBeTheLatestTurnSavedBeforeTheResume(t *testing.T) {
	dir, binary, home, deckHome, workDir := buildReplayFixture(t)
	const (
		alphaID, betaID = "123e4567-e89b-12d3-a456-426614174000", "123e4567-e89b-12d3-a456-426614174001"
		alphaMarker     = "SYNTHETIC-ALPHA-PANE-MARKER-9d10"
		olderMarker     = "SYNTHETIC-OLDER-LAUNCH-PROMPT-5e2b"
		newerMarker     = "sk-synthetic-newer-turn-secret-0123456789"
		ownPrompt       = "SYNTHETIC-RESUME-OWN-PROMPT-77aa"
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
	runFakeClaude(t, binary, workDir, home, deckHome, "", pane("create-beta.out"), "--session-id", betaID, olderMarker)
	project := agent.ClaudeProjectDir(workDir)
	transcript := func(id string) string { return filepath.Join(home, ".claude", "projects", project, id+".jsonl") }
	appendTurn(t, transcript(betaID), newerMarker)

	// What the noting step reads before the resume.
	noted := map[string]string{}
	for name, id := range map[string]string{"beta": betaID, "alpha": alphaID} {
		turn, err := transcriptLastMessage(transcript(id), name)
		if err != nil {
			t.Fatal(err)
		}
		noted[name] = turn
	}
	if noted["beta"] != newerMarker || noted["alpha"] != alphaMarker {
		t.Fatalf("noted turns are not the latest saved ones (beta newer: %v, alpha own: %v)", noted["beta"] == newerMarker, noted["alpha"] == alphaMarker)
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

	runFakeClaude(t, binary, workDir, home, deckHome, "1111111111111111", pane("resume-beta.out"), "--resume", betaID, olderMarker)
	if err := awaitReplayReceipt(receipts, beta("1111111111111111"), noted["beta"], noted["alpha"], time.Second); err != nil {
		t.Fatalf("the replay of the latest saved turn was refused: %v", err)
	}
	// The resume recorded its own prompt, so the transcript as it left it no
	// longer names the turn it resumed: only the noted turn can judge it.
	if after, err := transcriptLastMessage(transcript(betaID), "beta"); err != nil || after == newerMarker {
		t.Fatalf("the resume's own prompt was not recorded after the replay (err %v)", err)
	}

	// The verifier's case: a replay of the older launch prompt.
	appendReceipt(t, receipts, betaID, "2222222222222222", replayLineDigest(olderMarker))
	refused("a replay of the older launch prompt", awaitReplayReceipt(receipts, beta("2222222222222222"), noted["beta"], noted["alpha"], 100*time.Millisecond))
	// A replay of a prompt the resume itself submitted, not of its history.
	appendReceipt(t, receipts, betaID, "3333333333333333", replayLineDigest(ownPrompt))
	refused("a replay of the resume's own prompt", awaitReplayReceipt(receipts, beta("3333333333333333"), noted["beta"], noted["alpha"], 100*time.Millisecond))
	// A replay of alpha's turn under beta's resume.
	appendReceipt(t, receipts, betaID, "4444444444444444", replayLineDigest(alphaMarker))
	refused("a replay of alpha's turn", awaitReplayReceipt(receipts, beta("4444444444444444"), noted["beta"], noted["alpha"], 100*time.Millisecond))

	// The receipts and the fixture's other logs hold none of the turns.
	logDir := filepath.Join(deckHome, "log")
	if err := logDirectoryLacks(logDir, map[string]string{"beta": newerMarker, "older": olderMarker, "alpha": alphaMarker, "own": ownPrompt}); err != nil {
		t.Fatalf("a log file under DECK_HOME/log holds a pane-rendered turn: %v", err)
	}
	for _, diagnostic := range diagnostics {
		for _, marker := range []string{alphaMarker, olderMarker, newerMarker, ownPrompt} {
			if strings.Contains(diagnostic, marker) {
				t.Errorf("diagnostic carries a value the pane rendered: %q", diagnostic)
			}
		}
	}
}

// The log-directory check catches a pane-rendered turn in any log file, raw
// or as a JSON string body (the form an audit line holds), and names the
// file, the session and the offset without quoting the turn or its context.
func TestLogDirectoryLacksFindsATurnInAnyFormWithoutQuotingIt(t *testing.T) {
	const paneTurn = "sk-synthetic \"quoted\"\ttabbed-secret-0123"
	encoded, err := json.Marshal(map[string]any{"event": "launch", "argv": []string{"claude", "--resume", "id", paneTurn}})
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"verbatim":     "before " + paneTurn + " after\n",
		"JSON-escaped": string(encoded) + "\n",
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "clean.log"), []byte("nothing here\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "deck.jsonl"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		err := logDirectoryLacks(dir, map[string]string{"beta": paneTurn})
		if err == nil {
			t.Errorf("%s: a log holding the turn passed", name)
			continue
		}
		if !strings.Contains(err.Error(), "deck.jsonl") || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: diagnostic does not name the file and form: %v", name, err)
		}
		if strings.Contains(err.Error(), "tabbed-secret") || strings.Contains(err.Error(), "before") {
			t.Errorf("%s: diagnostic quotes the turn or its context: %v", name, err)
		}
	}
	if err := logDirectoryLacks(t.TempDir(), map[string]string{"beta": paneTurn}); err != nil {
		t.Fatalf("an empty log directory failed: %v", err)
	}
	if got := withoutText("deck: refused "+paneTurn+" twice "+paneTurn, paneTurn); strings.Contains(got, "tabbed-secret") || !strings.Contains(got, "bytes withheld") {
		t.Fatalf("withoutText kept the text: %q", got)
	}
}

// appendTurn saves a prompt turn to a fixture transcript, in the fixture's own
// entry format, as a prompt typed into the conversation would be.
func appendTurn(t *testing.T, path, prompt string) {
	t.Helper()
	line, err := json.Marshal(map[string]string{"message": prompt})
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.Write(append(line, '\n')); err != nil {
		t.Fatal(err)
	}
}

// appendReceipt appends one receipt line as the fixture writes it.
func appendReceipt(t *testing.T, path, conversationID, generation, digest string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString(conversationID + " " + generation + " " + digest + "\n"); err != nil {
		t.Fatal(err)
	}
}
