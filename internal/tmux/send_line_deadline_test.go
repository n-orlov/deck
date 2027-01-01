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

// keysSent is the key commands the fake tmux was sent, in order, joined by
// spaces: none when it was never run at all.
func keysSent(t *testing.T, client Client) string {
	t.Helper()
	data, err := os.ReadFile(client.Binary + ".sent")
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, command := range strings.Fields(string(data)) {
		switch command {
		case "enter", "send-keys", "paste-buffer", "load-buffer":
			keys = append(keys, command)
		}
	}
	return strings.Join(keys, " ")
}

// R556, the rule of the first key: a line whose context has already ended is
// not typed, whether it is sent as keys or as a paste, short or long. No tmux
// call is slowed for this: the context is over before the line starts.
func TestALineWhoseContextHasEndedIsNotTypedWhateverItsSend(t *testing.T) {
	long := strings.Repeat("x", literalChunkBytes+1)
	for _, tc := range []struct {
		name string
		send func(client Client, ctx context.Context) error
		text string
	}{
		{"keys, short", func(c Client, ctx context.Context) error { return c.SendKeys(ctx, "a", "x") }, "x"},
		{"keys, long", func(c Client, ctx context.Context) error { return c.SendKeys(ctx, "a", long) }, long},
		{"paste, short", func(c Client, ctx context.Context) error { return c.SendPasted(ctx, "a", "x") }, "x"},
		{"paste, long", func(c Client, ctx context.Context) error { return c.SendPasted(ctx, "a", long) }, long},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := lineTmux(t, "no such call 0", "exit 0")
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if err := tc.send(client, ctx); !errors.Is(err, ErrLineNotBegun) {
				t.Errorf("err = %v, want ErrLineNotBegun", err)
			}
			if got := keysSent(t, client); got != "" {
				t.Errorf("keys were sent: %q", got)
			}
		})
	}
}

type lapsedContext struct{ context.Context }

func (lapsedContext) Deadline() (time.Time, bool) { return time.Now().Add(-time.Second), true }

// R556, the rule of the first key: a deadline that has passed by the clock ends
// the line too, though the context's timer has not fired.
func TestALineWhoseDeadlinePassedBeforeItsTimerIsNotTyped(t *testing.T) {
	long := strings.Repeat("x", literalChunkBytes+1)
	for _, text := range []string{"x", long} {
		client := lineTmux(t, "no such call 0", "exit 0")
		err := client.SendPasted(lapsedContext{context.Background()}, "a", text)
		if !errors.Is(err, ErrLineNotBegun) || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("err = %v, want ErrLineNotBegun for a passed deadline", err)
		}
		if got := keysSent(t, client); strings.Contains(got, "send-keys") || strings.Contains(got, "paste-buffer") || strings.Contains(got, "enter") {
			t.Errorf("keys were sent: %q", got)
		}
	}
}

// R556, the rule of a line that has begun: a context that ends once the first
// key is sent, and here even before the line's Enter, still gets the Enter and
// one submit. The Enter's own checks are not bounded by the context, so the
// line is never left typed without its submit.
func TestALineThatHasBegunIsSubmittedWhenItsContextEndsBeforeTheEnter(t *testing.T) {
	for _, tc := range []struct {
		name string
		send func(client Client, ctx context.Context) error
	}{
		{"keys", func(c Client, ctx context.Context) error { return c.SendKeys(ctx, "a", "x") }},
		{"paste", func(c Client, ctx context.Context) error { return c.SendPasted(ctx, "a", "x") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// display-message 3 is the verify straight before the Enter: the
			// first two are the identity capture and the verify before the key.
			client := lineTmux(t, "no such call 0", "exit 0")
			ctx := endsAfter(t, client, "display-message", 3)
			if err := tc.send(client, ctx); err != nil {
				t.Fatalf("send = %v, want the line typed and submitted", err)
			}
			if got, want := keysSent(t, client), "send-keys enter"; got != want {
				t.Errorf("sent %q, want %q", got, want)
			}
		})
	}
}
