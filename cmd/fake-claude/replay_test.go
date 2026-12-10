package main

import (
	"bytes"
	"errors"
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

// A resume records the message it replays, keyed by the resumed conversation,
// in DECK_HOME/log/fake-claude-replays.log, so a scenario can read the replay
// after the resumed pane is gone.
func TestResumeRecordsItsReplayInTheReplayLogUnderDeckHome(t *testing.T) {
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
	logPath := filepath.Join(deckHome, "log", replayLogName)
	if _, err := os.Stat(logPath); err == nil {
		t.Fatalf("replay log exists after launches that resumed nothing")
	}
	if _, err := run([]string{"--resume", secondUUID}, &out, getenv, getwd); err != nil {
		t.Fatalf("resume beta: %v", err)
	}
	got, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read replay log: %v", err)
	}
	if want := secondUUID + " hello from beta\n"; string(got) != want {
		t.Fatalf("replay log = %q, want %q", got, want)
	}
}
