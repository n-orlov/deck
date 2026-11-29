package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// A reply held for the Stop hook command is not in the transcript at launch,
// and reaches it once, when the Stop command releases it.
func TestHeldReplyReachesTheTranscriptOnlyOnStop(t *testing.T) {
	home := t.TempDir()
	getwd := testGetwd(t)
	sessionNames := newNames(options{sessionID: firstUUID, message: "hello"}, testGetenv(home), getwd, &bytes.Buffer{})
	sessionNames.holdReply = true
	if err := recordInitialTurn("hello", sessionNames); err != nil {
		t.Fatal(err)
	}
	read := func() string {
		body, err := os.ReadFile(sessionNames.path)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	if got := read(); strings.Contains(got, replyText("hello")) {
		t.Fatalf("transcript before Stop = %q, want the prompt only", got)
	}
	for i := 0; i < 2; i++ {
		if err := sessionNames.releaseReply(); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Count(read(), replyText("hello")); got != 1 {
		t.Errorf("transcript holds the reply %d times after Stop, want 1", got)
	}
}
