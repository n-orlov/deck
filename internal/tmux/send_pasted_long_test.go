package tmux

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"
)

// longPaste is a multi-line message that is too long for one send-keys.
var longPaste = "\tżółć;" + strings.Repeat("a", literalChunkBytes) + "\n! second line\nend;"

// A long message reaches the agent as one bracketed paste on a real tmux: both
// markers arrive as escape sequences, and one Enter follows them. On tmux 3.8
// it fails when the markers go through the buffer; the next test pins the same
// on every tmux.
func TestSendPastedKeepsTheMarkersOfALongMessage(t *testing.T) {
	socket := chunkSocket("pasted-long")
	cleanup := newBareGeometrySession(t, socket, "s0", 80, 10)
	defer cleanup()
	waitForBarePrompt(t, socket)
	sink := startRawSink(t, socket)
	if _, stderr, code := runTmuxRaw(t, socket, "rename-session", "-t", "s0", "deck_a"); code != 0 {
		t.Fatalf("rename-session: %s", stderr)
	}
	client := Client{Socket: socket, Timeout: 10 * time.Second}
	if err := client.SendPasted(context.Background(), "a", longPaste); err != nil {
		t.Fatal(err)
	}
	waitForSinkEquals(t, sink, pasteStart+strings.ReplaceAll(longPaste, "\n", "\r")+pasteEnd+"\r")
}

// The markers of a long message are keys, in one tmux invocation with the
// buffer that holds the text, and the buffer holds no escape sequence.
func TestSendPastedSendsTheMarkersOfALongMessageAsKeys(t *testing.T) {
	client := fakeTmuxClient(t, `case "$3" in
list-panes) `+livePaneList+`;;
display-message) `+liveIdentity+`;;
load-buffer) cat > "$0.sent"; echo >> "$0.sent";;
send-keys) echo "$*" >> "$0.sent"; case "$*" in *" Enter"*) echo 0;; esac;;
esac`)
	if err := client.SendPasted(context.Background(), "a", longPaste); err != nil {
		t.Fatal(err)
	}
	sent := regexp.MustCompile(`-b \S+`).ReplaceAllString(readFakeSent(t, client), "-b NAME")
	want := longPaste + "\n-L fake-socket send-keys -t %1 -l -- " + pasteStart +
		" ; paste-buffer -t %1 -d -b NAME ; send-keys -t %1 -l -- " + pasteEnd +
		"\n-L fake-socket send-keys -t %1 Enter ; display-message -t %1 -p #{pane_dead}\n"
	if sent != want {
		t.Fatalf("sent %q, want %q", sent, want)
	}
}
