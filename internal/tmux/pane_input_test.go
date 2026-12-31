package tmux

import (
	"context"
	"os"
	"testing"
	"time"
)

// nextSecond waits until the clock's second is after second.
func nextSecond(second int64) {
	for time.Now().Unix() <= second {
		time.Sleep(20 * time.Millisecond)
	}
}

// Only a person counts as a pane's last input: the keys of an attached client,
// also of another session that shows the pane, and what deck forwards for one.
// Keys deck types itself do not (SPEC §8, R538).
func TestPaneLastInputCountsAPersonOnly(t *testing.T) {
	client := privateClient(t, "input")
	ctx := context.Background()
	if _, err := client.Create(ctx, Launch{Slug: "a", CWD: t.TempDir(), Command: []string{"cat"}}); err != nil {
		t.Fatal(err)
	}
	pane, ok, err := client.PreviewPane(ctx, "a")
	if err != nil || !ok {
		t.Fatalf("pane: %v %v", ok, err)
	}
	read := func() int64 {
		t.Helper()
		last, err := client.PaneLastInput(ctx, pane.ID)
		if err != nil {
			t.Fatal(err)
		}
		return last
	}
	// after runs act in a later second than the last input and returns both.
	after := func(act func()) (before, last int64) {
		before = read()
		nextSecond(max(before, time.Now().Unix()))
		act()
		return before, read()
	}
	// moves waits for a client's key, which arrives some time after its write.
	moves := func(what string, act func()) {
		t.Helper()
		before, last := after(act)
		for deadline := time.Now().Add(10 * time.Second); last <= before; last = read() {
			if time.Now().After(deadline) {
				t.Fatalf("%s left the last input at %d", what, last)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	if before, last := after(func() {
		if err := client.SendKeyPlanToPane(ctx, pane.ID, []string{"\x15", "/rename x", "Enter"}); err != nil {
			t.Fatal(err)
		}
	}); last != before {
		t.Fatalf("deck's own keys moved the last input from %d to %d", before, last)
	}

	person, err := NewDispatcher(ctx, client, pane.ID)
	if err != nil {
		t.Fatal(err)
	}
	person.ForPerson()
	moves("a forwarded key", func() {
		if err := person.SendLiteral(ctx, "a"); err != nil {
			t.Fatal(err)
		}
	})
	moves("a later forwarded key", func() {
		if err := person.SendNamedKey(ctx, "Enter"); err != nil {
			t.Fatal(err)
		}
	})

	terminal, _ := attachThroughPTY(t, client.Socket, "deck_a", 80, 24)
	t.Cleanup(func() { _ = terminal.Close() })
	waitForSessionAttachedCount(t, client, "deck_a")
	key := func() {
		if _, err := terminal.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	moves("a client's key", key)

	// A session that only shares the window has keys of its own.
	if _, err := client.run(ctx, "new-session", "-d", "-s", "shared", "-t", "deck_a"); err != nil {
		t.Fatal(err)
	}
	other, _ := attachThroughPTY(t, client.Socket, "shared", 80, 24)
	t.Cleanup(func() { _ = other.Close() })
	waitForSessionAttachedCount(t, client, "shared")
	terminal = other
	moves("a key in another session that shows the pane", key)
}

func TestPaneLastInputReadsTheListing(t *testing.T) {
	for name, tc := range map[string]struct {
		listing string
		want    int64
		fails   bool
	}{
		"its session's":        {"%1 50 \n%2 90 \n", 50, false},
		"the latest session's": {"%1 50 \n%1 70 \n", 70, false},
		"the forwarded one":    {"%1 50 80\n%1 70 80\n", 80, false},
		"an older forward":     {"%1 50 20\n", 50, false},
		"no such pane":         {"%11 50 \n", 0, true},
		"no time":              {"%1\n", 0, true},
		"a broken option":      {"%1 50 soon\n", 0, true},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := parsePaneInput(tc.listing, "%1")
			if (err != nil) != tc.fails || got != tc.want {
				t.Fatalf("got %d, %v", got, err)
			}
		})
	}
	if _, err := (Client{}).PaneLastInput(context.Background(), "%1"); err == nil {
		t.Fatal("no error without a socket")
	}
	gone := fakeTmuxClient(t, `echo "no server running" >&2; exit 1`)
	if _, err := gone.PaneLastInput(context.Background(), "%1"); err == nil {
		t.Fatal("no error without a server")
	}
}

// A key that could not be noted as a person's is not delivered: deck would take
// what it changes for its own.
func TestForPersonSendsNoKeyItCannotNote(t *testing.T) {
	server := privateClient(t, "note")
	ctx := context.Background()
	if _, err := server.Create(ctx, Launch{Slug: "a", CWD: t.TempDir(), Command: []string{"cat"}}); err != nil {
		t.Fatal(err)
	}
	pane, _, err := server.PreviewPane(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	client := fakeTmuxClient(t, `case "$*" in *set-option*) echo refused >&2; exit 1 ;; *send-keys*) echo key >>"$0.sent" ;; esac
exec tmux "$@"`)
	client.Socket = server.Socket
	for person, want := range map[bool]string{true: "", false: "key\n"} {
		d, err := NewDispatcher(ctx, client, pane.ID)
		if err != nil {
			t.Fatal(err)
		}
		if person {
			d.ForPerson()
		}
		if err := d.SendLiteral(ctx, "x"); (err != nil) != person {
			t.Fatalf("person %v: err = %v", person, err)
		}
		sent, err := os.ReadFile(client.Binary + ".sent")
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if string(sent) != want {
			t.Fatalf("person %v: delivered %q, want %q", person, sent, want)
		}
		_ = os.Remove(client.Binary + ".sent")
	}
}
