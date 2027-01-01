package tmux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// lineTmux is a tmux with one live pane that logs its commands' names. It runs
// slow for the command that pattern matches: its name, then how often that name
// was called.
func lineTmux(t *testing.T, pattern, slow string) Client {
	t.Helper()
	client := fakeTmuxClient(t, `case "$*" in *" Enter"*) name=enter;; *) name=$3;; esac
echo "$name" >> "$0.sent"
n=$(grep -c "^$name\$" "$0.sent")
case "$name $n" in "`+pattern+`") `+slow+`;; esac
case "$name" in
list-panes) `+livePaneList+`;;
display-message) `+liveIdentity+`;;
load-buffer) cat >/dev/null;;
enter) echo 0;;
esac`)
	client.Timeout = 30 * time.Second
	return client
}

// endsAfter is a context that ends once client has logged command n times.
func endsAfter(t *testing.T, client Client, command string, n int) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		for ctx.Err() == nil {
			log, _ := os.ReadFile(client.Binary + ".sent")
			if strings.Count(string(log), command+"\n") >= n {
				cancel()
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	return ctx
}

// R556: a context that ends before the first key leaves the line untyped,
// whichever step it ends in, and its text in no tmux buffer.
func TestALineWhoseContextEndsBeforeItsFirstKeyIsNotTyped(t *testing.T) {
	long := strings.Repeat("x", literalChunkBytes+1)
	for _, tc := range []struct {
		name, text string
		step       string // the step it ends in, and which call of it that is
		call       int
		left       string // what must still be run
	}{
		{"finding the pane", "x", "list-panes", 1, ""},
		{"capturing the identity", "x", "display-message", 1, ""},
		{"verifying before the key", "x", "display-message", 2, ""},
		{"loading a long text", long, "load-buffer", 1, "delete-buffer"},
		{"verifying before a long text", long, "display-message", 2, "delete-buffer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := lineTmux(t, fmt.Sprintf("%s %d", tc.step, tc.call), "exec sleep 30")
			err := client.SendPasted(endsAfter(t, client, tc.step, tc.call), "a", tc.text)
			if !errors.Is(err, ErrLineNotBegun) {
				t.Errorf("err = %v, want ErrLineNotBegun", err)
			}
			log := readFakeSent(t, client)
			for _, key := range []string{"send-keys", "paste-buffer", "enter"} {
				if strings.Contains(log, key) {
					t.Errorf("%s was sent: %q", key, log)
				}
			}
			if !strings.Contains(log, tc.left) {
				t.Errorf("no %s in %q", tc.left, log)
			}
		})
	}
}

// R556: a context that ends once the line has begun does not leave it half
// typed: the rest of the text and the Enter follow.
func TestALineThatHasBegunIsTypedToItsEnd(t *testing.T) {
	for _, tc := range []struct {
		name, text, firstKey string
		want                 string // the keys that are sent
	}{
		{"short", "x", "send-keys", "send-keys enter"},
		{"a trailing semicolon", "x;", "send-keys", "send-keys send-keys enter"},
		{"long", strings.Repeat("x", literalChunkBytes+1), "paste-buffer", "paste-buffer enter"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := lineTmux(t, tc.firstKey+" 1", "sleep 1")
			ctx := endsAfter(t, client, tc.firstKey, 1)
			if err := client.SendKeys(ctx, "a", tc.text); err != nil {
				t.Errorf("SendKeys = %v, want the line typed", err)
			}
			var keys []string
			for _, command := range strings.Fields(readFakeSent(t, client)) {
				if command == "enter" || command == "send-keys" || command == "paste-buffer" {
					keys = append(keys, command)
				}
			}
			if got := strings.Join(keys, " "); got != tc.want {
				t.Errorf("sent %q, want %q", got, tc.want)
			}
			if ctx.Err() == nil {
				t.Error("the context had not ended")
			}
		})
	}
}
