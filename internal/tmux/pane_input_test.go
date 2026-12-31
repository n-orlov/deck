package tmux

import (
	"context"
	"os"
	"strings"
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
		input, err := client.PaneLastInput(ctx, pane.ID)
		if err != nil {
			t.Fatal(err)
		}
		return input.Last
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

// The record of a pane's input changes with whatever may have been a person's
// key there, and with nothing else (SPEC §8, R538).
func TestPaneInputRecordChangesWithAPersonsInput(t *testing.T) {
	client := privateClient(t, "record")
	ctx := context.Background()
	for _, slug := range []string{"a", "b"} {
		if _, err := client.Create(ctx, Launch{Slug: slug, CWD: t.TempDir(), Command: []string{"cat"}}); err != nil {
			t.Fatal(err)
		}
	}
	split, err := client.run(ctx, "split-window", "-d", "-P", "-F", "#{pane_id}", "-t", "=deck_a:", "cat")
	if err != nil {
		t.Fatal(err)
	}
	beside := strings.TrimSpace(string(split))
	pane, _, err := client.PreviewPane(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	read := func() PaneInput {
		t.Helper()
		input, err := client.PaneLastInput(ctx, pane.ID)
		if err != nil {
			t.Fatal(err)
		}
		return input
	}
	tmux := func(args ...string) {
		t.Helper()
		if _, err := client.run(ctx, args...); err != nil {
			t.Fatal(err)
		}
	}
	forward := func() {
		t.Helper()
		person, err := NewDispatcher(ctx, client, beside)
		if err != nil {
			t.Fatal(err)
		}
		person.ForPerson()
		if err := person.SendLiteral(ctx, "a"); err != nil {
			t.Fatal(err)
		}
	}
	if input := read(); input.Last != 0 || input.Record == "" {
		t.Fatalf("input before anyone attached: %+v", input)
	}
	for _, step := range []struct {
		what    string
		act     func()
		changes bool
	}{
		{"a session that is created", func() { tmux("new-session", "-d", "-s", "c", "cat") }, false},
		{"a forwarded key in the pane beside", forward, false},
		{"synchronized panes", func() { tmux("set-option", "-w", "-t", "=deck_a:", "synchronize-panes", "on") }, false},
		{"a forwarded key that every pane of the window gets", forward, true},
		{"a session that ends", func() { tmux("kill-session", "-t", "c") }, true},
		{"a session created and ended", func() {
			tmux("new-session", "-d", "-s", "d", "cat")
			tmux("kill-session", "-t", "d")
		}, true},
	} {
		before := read()
		nextSecond(time.Now().Unix())
		step.act()
		if after := read(); (after.Record != before.Record) != step.changes {
			t.Fatalf("%s: %+v, then %+v", step.what, before, after)
		}
	}
	// The window may have been in any session when its client typed.
	before := read()
	nextSecond(time.Now().Unix())
	terminal, _ := attachThroughPTY(t, client.Socket, "deck_b", 80, 24)
	t.Cleanup(func() { _ = terminal.Close() })
	waitForSessionAttachedCount(t, client, "deck_b")
	if after := read(); after.Record == before.Record || after.Last <= before.Last {
		t.Fatalf("a client of another session: %+v, then %+v", before, after)
	}
}

func TestPaneLastInputReadsTheListing(t *testing.T) {
	for name, tc := range map[string]struct {
		listing string
		want    int64
		fails   bool
	}{
		"no key time":                 {"%1|$0|$1|10|50|||\n", 0, true},
		"one session":                 {"%1|$0|$1|10|40|50||\n", 50, false},
		"any session's":               {"%1|$0|$2|10|40|50||\n%2|$1|$2|10|40|90||\n", 90, false},
		"nobody attached":             {"%1|$0|$1|10||10||\n", 0, false},
		"a key in a session unknown":  {"%1|$0|$1|10||50||\n", 50, false},
		"attached and no key":         {"%1|$0|$1|10|40|10||\n", 40, false},
		"the forwarded one":           {"%1|$0|$1|10|40|50|80|\n", 80, false},
		"another pane's forward":      {"%1|$0|$1|10|40|50||\n%2|$0|$1|10|40|50|80|\n", 50, false},
		"a forward to a whole window": {"%1|$0|$1|10|40|50|20|80\n", 80, false},
		"no such pane":                {"%11|$0|$1|10|40|50||\n", 0, true},
		"no time":                     {"%1\n", 0, true},
		"no creation time":            {"%1|$0|$1||40|50||\n", 0, true},
		"a broken option":             {"%1|$0|$1|10|40|50|soon|\n", 0, true},
		"a tmux before 3.3":           {"%1|$0||10|40|50||\n", 0, true},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := parsePaneInput(tc.listing, "%1")
			if (err != nil) != tc.fails || got.Last != tc.want {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
	// The latest key hides no earlier one: a clock that went back between two
	// readings leaves another record.
	first, _ := parsePaneInput("%1|$0|$2|10|40|50||\n%2|$1|$2|10|40|90||\n", "%1")
	second, _ := parsePaneInput("%1|$0|$2|10|40|60||\n%2|$1|$2|10|40|90||\n", "%1")
	if first.Last != second.Last || first.Record == second.Record {
		t.Fatalf("%+v, then %+v", first, second)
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
