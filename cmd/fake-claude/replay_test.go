package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConversationIDPrefersSessionIDOverResume(t *testing.T) {
	for name, tc := range map[string]struct {
		options options
		want    string
	}{
		"session id wins": {options{sessionID: firstUUID, resume: secondUUID}, firstUUID},
		"resume alone":    {options{resume: secondUUID}, secondUUID},
		"neither":         {options{}, ""},
	} {
		if got := tc.options.conversationID(); got != tc.want {
			t.Errorf("%s: conversationID() = %q, want %q", name, got, tc.want)
		}
	}
}

func TestReplayAndRecordWithoutAConversationDoesNothing(t *testing.T) {
	var stdout bytes.Buffer
	home := t.TempDir()
	if err := replayAndRecord(options{message: "orphan"}, testGetenv(home), testGetwd(t), &stdout); err != nil {
		t.Fatalf("replayAndRecord error = %v", err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("printed %q with no conversation id", stdout.String())
	}
	if entries, _ := os.ReadDir(home); len(entries) != 0 {
		t.Fatalf("wrote %d entries under HOME with no conversation id", len(entries))
	}
}

func TestReplayAndRecordReportsAnUnresolvableWorkingDirectory(t *testing.T) {
	boom := errors.New("no cwd")
	err := replayAndRecord(options{sessionID: firstUUID}, testGetenv(t.TempDir()), func() (string, error) { return "", boom }, &bytes.Buffer{})
	if !errors.Is(err, boom) {
		t.Fatalf("replayAndRecord error = %v, want the getwd failure", err)
	}
}

func TestReplayAndRecordReportsACorruptTranscript(t *testing.T) {
	home := t.TempDir()
	getwd := testGetwd(t)
	path, err := transcriptPath(testGetenv(home), getwd, firstUUID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	err = replayAndRecord(options{resume: firstUUID, message: "next"}, testGetenv(home), getwd, &stdout)
	if err == nil || !strings.Contains(err.Error(), "decode transcript entry") {
		t.Fatalf("replayAndRecord error = %v, want the decode failure", err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("printed %q although the transcript could not be read", stdout.String())
	}
	if got, _ := os.ReadFile(path); string(got) != "not json\n" {
		t.Fatalf("transcript = %q, want it untouched after the failed replay", got)
	}
}

// The launch prompt is recorded by recordInitialTurn (it is no longer
// replayAndRecord's job): an unwritable transcript is reported by it.
func TestRecordInitialTurnReportsAnUnwritableTranscript(t *testing.T) {
	home := t.TempDir()
	getwd := testGetwd(t)
	path, err := transcriptPath(testGetenv(home), getwd, firstUUID)
	if err != nil {
		t.Fatal(err)
	}
	// A regular file where the project directory must go: nothing can be appended.
	if err := os.MkdirAll(filepath.Dir(filepath.Dir(path)), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Dir(path), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	sessionNames := newNames(options{sessionID: firstUUID, message: "hello"}, testGetenv(home), getwd, &bytes.Buffer{})
	err = recordInitialTurn("hello", sessionNames)
	if err == nil || !strings.Contains(err.Error(), "create transcript directory") {
		t.Fatalf("recordInitialTurn error = %v, want the create-directory failure", err)
	}
}

// A resume leaves a receipt for the replay it rendered, keyed by the resumed
// conversation and holding the digest of the rendered line, in
// DECK_HOME/log/fake-claude-replay-receipts.log, so a scenario can check the
// replay after the resumed pane is gone.
func TestResumeLeavesAReceiptOfItsRenderedReplayUnderDeckHome(t *testing.T) {
	home := t.TempDir()
	deckHome := t.TempDir()
	getenv := func(key string) string {
		if key == "DECK_HOME" {
			return deckHome
		}
		return testGetenv(home)(key)
	}
	getwd := testGetwd(t)
	var out bytes.Buffer
	for id, message := range map[string]string{firstUUID: "hello from alpha", secondUUID: "hello from beta"} {
		if _, err := run([]string{"--session-id", id, message}, &out, getenv, getwd); err != nil {
			t.Fatalf("launch %s: %v", id, err)
		}
	}
	logPath := filepath.Join(deckHome, "log", replayReceiptName)
	if _, err := os.Stat(logPath); err == nil {
		t.Fatalf("receipt log exists after launches that resumed nothing")
	}
	if _, err := run([]string{"--resume", secondUUID}, &out, getenv, getwd); err != nil {
		t.Fatalf("resume beta: %v", err)
	}
	got, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read receipt log: %v", err)
	}
	if want := secondUUID + " - " + replayDigest("fake-claude replay: hello from beta\n") + "\n"; string(got) != want {
		t.Fatalf("receipt log = %q, want %q", got, want)
	}
	// The receipt names the other conversation's replay by a different digest.
	if strings.Contains(string(got), replayDigest("fake-claude replay: hello from alpha\n")) {
		t.Fatalf("receipt of beta's resume carries alpha's replay digest: %q", got)
	}
}

// The receipt is evidence of a rendered replay and never carries pane text: a
// synthetic value that the resume renders to its output is absent from the
// receipt log and from every file the fixture writes under DECK_HOME/log.
func TestResumeReceiptNeverCarriesTheRenderedText(t *testing.T) {
	for _, marker := range []string{"SYNTHETIC-PANE-MARKER-7f3a", "sk-synthetic-secret-0123456789", "two words and a\ttab"} {
		home := t.TempDir()
		deckHome := t.TempDir()
		getenv := func(key string) string {
			if key == "DECK_HOME" {
				return deckHome
			}
			return testGetenv(home)(key)
		}
		getwd := testGetwd(t)
		var launched, resumed bytes.Buffer
		if _, err := run([]string{"--session-id", firstUUID, marker}, &launched, getenv, getwd); err != nil {
			t.Fatalf("launch: %v", err)
		}
		if _, err := run([]string{"--resume", firstUUID}, &resumed, getenv, getwd); err != nil {
			t.Fatalf("resume: %v", err)
		}
		if !strings.Contains(resumed.String(), "fake-claude replay: "+marker) {
			t.Fatalf("marker %q not rendered to the pane output: %q", marker, resumed.String())
		}
		logDir := filepath.Join(deckHome, "log")
		entries, err := os.ReadDir(logDir)
		if err != nil {
			t.Fatalf("read log dir: %v", err)
		}
		for _, entry := range entries {
			data, readErr := os.ReadFile(filepath.Join(logDir, entry.Name()))
			if readErr != nil {
				t.Fatalf("read %s: %v", entry.Name(), readErr)
			}
			if strings.Contains(string(data), marker) {
				t.Errorf("marker %q is present verbatim in log file %s", marker, entry.Name())
			}
		}
		receipts, err := os.ReadFile(filepath.Join(deckHome, "log", replayReceiptName))
		if err != nil {
			t.Fatalf("read receipts: %v", err)
		}
		if want := firstUUID + " - " + replayDigest("fake-claude replay: "+marker+"\n") + "\n"; string(receipts) != want {
			t.Fatalf("receipts = %q, want %q", receipts, want)
		}
	}
}

// A replay that could not be rendered leaves no receipt: the receipt attests
// the rendering, not merely that the transcript was read.
func TestResumeWithAnUnwritableOutputLeavesNoReceipt(t *testing.T) {
	home := t.TempDir()
	deckHome := t.TempDir()
	getenv := func(key string) string {
		if key == "DECK_HOME" {
			return deckHome
		}
		return testGetenv(home)(key)
	}
	getwd := testGetwd(t)
	var out bytes.Buffer
	if _, err := run([]string{"--session-id", firstUUID, "hello"}, &out, getenv, getwd); err != nil {
		t.Fatalf("launch: %v", err)
	}
	if _, err := run([]string{"--resume", firstUUID}, failingWriter{}, getenv, getwd); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if _, err := os.Stat(filepath.Join(deckHome, "log", replayReceiptName)); err == nil {
		t.Fatal("a receipt exists for a replay that was never rendered")
	}
}

// Each resume's receipt names the launch generation deck exported into its
// pane, so two resumes of one conversation leave two distinguishable receipts,
// and a later resume whose replay could not be rendered leaves none of its own
// (the earlier resume's receipt still names only the earlier launch).
func TestResumeReceiptNamesItsOwnLaunchGeneration(t *testing.T) {
	home := t.TempDir()
	deckHome := t.TempDir()
	generation := ""
	getenv := func(key string) string {
		switch key {
		case "DECK_HOME":
			return deckHome
		case launchGenerationEnv:
			return generation
		}
		return testGetenv(home)(key)
	}
	getwd := testGetwd(t)
	var out bytes.Buffer
	if _, err := run([]string{"--session-id", firstUUID, "hello"}, &out, getenv, getwd); err != nil {
		t.Fatalf("launch: %v", err)
	}
	digest := replayDigest("fake-claude replay: hello\n")
	generation = "0011223344556677"
	if _, err := run([]string{"--resume", firstUUID}, &out, getenv, getwd); err != nil {
		t.Fatalf("first resume: %v", err)
	}
	generation = "8899aabbccddeeff"
	if _, err := run([]string{"--resume", firstUUID}, failingWriter{}, getenv, getwd); err != nil {
		t.Fatalf("unrendered resume: %v", err)
	}
	generation = "fedcba9876543210"
	if _, err := run([]string{"--resume", firstUUID}, &out, getenv, getwd); err != nil {
		t.Fatalf("third resume: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(deckHome, "log", replayReceiptName))
	if err != nil {
		t.Fatalf("read receipts: %v", err)
	}
	want := firstUUID + " 0011223344556677 " + digest + "\n" + firstUUID + " fedcba9876543210 " + digest + "\n"
	if string(got) != want {
		t.Fatalf("receipts = %q, want %q", got, want)
	}
}

// A generation that would break the receipt's three-field shape is recorded as
// "-" (no generation), never spliced into the line.
func TestResumeReceiptKeepsThreeFieldsForAMalformedGeneration(t *testing.T) {
	home := t.TempDir()
	deckHome := t.TempDir()
	getenv := func(key string) string {
		switch key {
		case "DECK_HOME":
			return deckHome
		case launchGenerationEnv:
			return "spaced token\nsecond line"
		}
		return testGetenv(home)(key)
	}
	getwd := testGetwd(t)
	var out bytes.Buffer
	if _, err := run([]string{"--session-id", firstUUID, "hello"}, &out, getenv, getwd); err != nil {
		t.Fatalf("launch: %v", err)
	}
	if _, err := run([]string{"--resume", firstUUID}, &out, getenv, getwd); err != nil {
		t.Fatalf("resume: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(deckHome, "log", replayReceiptName))
	if err != nil {
		t.Fatalf("read receipts: %v", err)
	}
	if want := firstUUID + " - " + replayDigest("fake-claude replay: hello\n") + "\n"; string(got) != want {
		t.Fatalf("receipts = %q, want %q", got, want)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed pane") }

// A resume replays what it resumed: the conversation's latest turn saved
// before this launch. A prompt the resume carries on its own argv is this
// launch's new turn, recorded after the replay was read, so it is never the
// replay and it never stands in for a newer turn saved before the resume.
func TestResumeReplaysTheLatestTurnSavedBeforeItsOwnPrompt(t *testing.T) {
	home := t.TempDir()
	deckHome := t.TempDir()
	generation := ""
	getenv := func(key string) string {
		switch key {
		case "DECK_HOME":
			return deckHome
		case launchGenerationEnv:
			return generation
		}
		return testGetenv(home)(key)
	}
	getwd := testGetwd(t)
	var out bytes.Buffer
	if _, err := run([]string{"--session-id", firstUUID, "older launch prompt"}, &out, getenv, getwd); err != nil {
		t.Fatalf("launch: %v", err)
	}
	// A newer turn saved after the launch, before any resume.
	path, err := transcriptPath(getenv, getwd, firstUUID)
	if err != nil {
		t.Fatal(err)
	}
	if err := appendMessage(path, "newer saved turn"); err != nil {
		t.Fatal(err)
	}
	generation = "0000000000000001"
	out.Reset()
	if _, err := run([]string{"--resume", firstUUID, "older launch prompt"}, &out, getenv, getwd); err != nil {
		t.Fatalf("resume carrying the launch prompt again: %v", err)
	}
	if !strings.Contains(out.String(), "fake-claude replay: newer saved turn\n") || strings.Contains(out.String(), "fake-claude replay: older launch prompt") {
		t.Fatalf("resume did not replay the newer saved turn alone: %q", out.String())
	}
	generation = "0000000000000002"
	out.Reset()
	if _, err := run([]string{"--resume", firstUUID, "a third prompt"}, &out, getenv, getwd); err != nil {
		t.Fatalf("second resume: %v", err)
	}
	// The first resume's own prompt is now the latest saved turn; the second
	// resume's own prompt is not.
	if !strings.Contains(out.String(), "fake-claude replay: older launch prompt\n") || strings.Contains(out.String(), "fake-claude replay: a third prompt") {
		t.Fatalf("second resume did not replay the turn saved before it: %q", out.String())
	}
	got, err := os.ReadFile(filepath.Join(deckHome, "log", replayReceiptName))
	if err != nil {
		t.Fatalf("read receipts: %v", err)
	}
	want := firstUUID + " 0000000000000001 " + replayDigest("fake-claude replay: newer saved turn\n") + "\n" +
		firstUUID + " 0000000000000002 " + replayDigest("fake-claude replay: older launch prompt\n") + "\n"
	if string(got) != want {
		t.Fatalf("receipts = %q, want %q", got, want)
	}
}

// A prompt typed into a resumed pane is saved as the conversation's latest
// turn, so the next resume replays it, while the resume it was typed into
// still replayed only the history it resumed.
func TestResumeReplaysAPromptTypedIntoTheResumedPaneOnlyOnTheNextResume(t *testing.T) {
	home := t.TempDir()
	getwd := testGetwd(t)
	getenv := func(key string) string {
		if key == commandsEnvironment {
			return "1"
		}
		return testGetenv(home)(key)
	}
	var out bytes.Buffer
	if _, err := run([]string{"--session-id", firstUUID, "launch prompt"}, &out, testGetenv(home), getwd); err != nil {
		t.Fatalf("launch: %v", err)
	}
	out.Reset()
	if _, err := runWithIO([]string{"--resume", firstUUID}, strings.NewReader("typed after resume\n"), &out, io.Discard, getenv, getwd); err != nil {
		t.Fatalf("resume with a typed prompt: %v", err)
	}
	if !strings.Contains(out.String(), "fake-claude replay: launch prompt\n") || strings.Contains(out.String(), "fake-claude replay: typed after resume") {
		t.Fatalf("resume replayed something other than the history it resumed: %q", out.String())
	}
	out.Reset()
	if _, err := run([]string{"--resume", firstUUID}, &out, testGetenv(home), getwd); err != nil {
		t.Fatalf("next resume: %v", err)
	}
	if !strings.Contains(out.String(), "fake-claude replay: typed after resume\n") {
		t.Fatalf("next resume did not replay the typed turn: %q", out.String())
	}
}
