package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/store"
)

// hostileReply is an agent reply carrying OSC 52 (clipboard write), OSC 8 (a
// hyperlink), an OSC title change and a CSI screen clear, around text with
// newlines and tabs that must survive.
const hostileReply = "first\tcol\n\x1b]52;c;ZXZpbA==\x07second\x1b]8;;http://evil.example\x1b\\link\x1b]8;;\x1b\\" +
	"\n\x1b]0;pwned\x07\x1b[2J\x1b[Hthird\r\n\tindented\x00\x7f\u009b"

const hostileReplyClean = "first\tcol\nsecondlink\nthird\n\tindented"

func assertNoTerminalBytes(t *testing.T, what, got string) {
	t.Helper()
	for i := 0; i < len(got); i++ {
		if c := got[i]; c == 0x1b || c == 0x7f || (c < 0x20 && c != '\n' && c != '\t') {
			t.Errorf("%s holds control byte %#x at %d: %q", what, c, i, got)
			return
		}
	}
	if strings.Contains(got, "\u009b") || strings.Contains(got, "52;c") || strings.Contains(got, "pwned") || strings.Contains(got, "evil.example") {
		t.Errorf("%s keeps escape-sequence text: %q", what, got)
	}
}

// R458 (#140): `read` and `new --wait --print` print a reply with no OSC or CSI
// sequence, keeping its newlines and tabs.
func TestCtlReadAndNewPrintStripTerminalEscapesFromTheReply(t *testing.T) {
	var out bytes.Buffer
	inv := ctlInvocation{verb: "read", stdout: &out, stderr: &bytes.Buffer{}}
	if code := printCtlRead(inv, store.Session{Name: "n"}, "transcript", hostileReply, false); code != 0 {
		t.Fatalf("read: exit %d", code)
	}
	assertNoTerminalBytes(t, "read output", out.String())
	if out.String() != hostileReplyClean+"\n" {
		t.Errorf("read printed %q, want %q", out.String(), hostileReplyClean+"\n")
	}

	out.Reset()
	inv.verb = "new"
	turn := ctlTurn{row: store.Session{Name: "n"}, outcome: "idle", reply: hostileReply, replied: true}
	if code := printCtlNew(inv, ctlNewArgs{wait: true, print: true}, turn); code != 0 {
		t.Fatalf("new: exit %d", code)
	}
	assertNoTerminalBytes(t, "new --wait --print output", out.String())
	if out.String() != "n\n"+hostileReplyClean+"\n" {
		t.Errorf("new printed %q", out.String())
	}
}

// R458 (#140): --json carries the reply byte-exact (the JSON string escapes the
// control bytes, and decoding gives the original back).
func TestCtlJSONKeepsTheReplyByteExact(t *testing.T) {
	var out bytes.Buffer
	inv := ctlInvocation{verb: "read", stdout: &out, stderr: &bytes.Buffer{}}
	if code := printCtlRead(inv, store.Session{Name: "n"}, "transcript", hostileReply, true); code != 0 {
		t.Fatalf("read --json: exit %d", code)
	}
	var read ctlReadView
	if err := json.Unmarshal(out.Bytes(), &read); err != nil || read.Text != hostileReply {
		t.Fatalf("read --json text = %q (%v), want the reply byte-exact", read.Text, err)
	}

	out.Reset()
	turn := ctlTurn{row: store.Session{Name: "n"}, outcome: "idle", reply: hostileReply, replied: true}
	if code := printCtlNew(inv, ctlNewArgs{wait: true, print: true, asJSON: true}, turn); code != 0 {
		t.Fatalf("new --json: exit %d", code)
	}
	var created struct{ Reply string }
	if err := json.Unmarshal(out.Bytes(), &created); err != nil || created.Reply != hostileReply {
		t.Fatalf("new --json reply = %q (%v), want the reply byte-exact", created.Reply, err)
	}
}

// R458 (#140): a ctl rename to a name carrying escapes stores it sanitised.
func TestCtlRenameStoresASanitisedName(t *testing.T) {
	env := seedCtlSessions(t, []string{"x"}, nil)
	code, _, stderr := runWithEnv(t, env, "-ctl", "rename", "x", "\x1b]0;pwned\x07\x1b[31mred\x1b[0m\x07 name\x1b[2J")
	if code != 0 {
		t.Fatalf("rename: exit %d %q", code, stderr)
	}
	_, stdout, _ := runWithEnv(t, env, "-ctl", "list", "--json")
	var rows []struct{ Name string }
	if err := json.Unmarshal([]byte(stdout), &rows); err != nil || len(rows) != 1 || rows[0].Name != "red name" {
		t.Fatalf("stored name after rename = %+v (%v) from %q, want \"red name\"", rows, err, stdout)
	}
	// A name that is nothing but escapes is blank: exit 2, nothing renamed.
	code, _, stderr = runWithEnv(t, env, "-ctl", "rename", "red name", "\x1b[2J\x07")
	if code != 2 || !strings.Contains(stderr, "blank") {
		t.Errorf("rename to only escapes: exit %d %q, want 2 blank", code, stderr)
	}
}

// R458 (#140): list and show print a stored name (and cwd, group) carrying
// escape or control bytes clean, while --json is unchanged.
func TestCtlListAndShowPrintStoredNamesClean(t *testing.T) {
	hostile := "ev\x1b]52;c;ZXZpbA==\x07il\x1b[2J\u009b\x00name"
	env := seedCtlSessions(t, []string{hostile}, nil)
	for _, args := range [][]string{{"-ctl", "list"}, {"-ctl", "show", hostile}} {
		code, stdout, stderr := runWithEnv(t, env, args...)
		if code != 0 {
			t.Fatalf("%v: exit %d %q", args, code, stderr)
		}
		assertNoTerminalBytes(t, strings.Join(args, " ")+" output", strings.ReplaceAll(stdout, "\t", ""))
		if !strings.Contains(stdout, "evilname") {
			t.Errorf("%v printed %q, want the cleaned name evilname", args, stdout)
		}
	}
	for _, args := range [][]string{{"-ctl", "list", "--json"}, {"-ctl", "show", "--json", hostile}} {
		code, stdout, _ := runWithEnv(t, env, args...)
		if code != 0 {
			t.Fatalf("%v: exit %d", args, code)
		}
		var raw any
		if err := json.Unmarshal([]byte(stdout), &raw); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if !strings.Contains(stdout, `"name":"ev\u001b]52;c;ZXZpbA==\u0007il\u001b[2J`) {
			t.Errorf("%v changed the stored name: %q", args, stdout)
		}
	}
}

// R458 (#140): `new --name` with a name carrying escapes and control bytes
// creates the session under the sanitised name: the row holds no escape byte
// and none of the sequences' parameter text.
func TestCtlNewNameIsStoredSanitised(t *testing.T) {
	code, stdout, stderr := ctlNewTypedShellNamed(t, "/bin/sh", "", "--agent", "shell", "--cwd", t.TempDir(),
		"--name", "\x1b]0;pwned\x07\x1b[31mred\x1b[0m\t name\x1b[2J\x00")
	if code != 0 {
		t.Fatalf("new: exit %d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if stdout != "red  name\n" {
		t.Errorf("new printed %q, want the stored name", stdout)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"deck", "-ctl", "list", "--json"}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("list --json: exit %d %q", code, errb.String())
	}
	var rows []struct{ Name string }
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].Name != "red  name" {
		t.Fatalf("stored rows = %+v (%v) from %q, want one named %q", rows, err, out.String(), "red  name")
	}
}

// R458, R459: newCreateInput checks and keeps the sanitised name: escapes are
// gone, a name `#`-leading once they are gone is refused, and a name of
// nothing but escapes is blank, so it is derived.
func TestNewCreateInputSanitisesTheName(t *testing.T) {
	wd := func() (string, error) { return "/w", nil }
	in, err := newCreateInput(newCreateArgs{name: "\x1b[31mred\x1b[0m name\x07"}, "shell", wd)
	if err != nil || in.Name != "red name" || in.NameSource != "user" {
		t.Errorf("escaped name: %+v %v, want \"red name\" from user", in, err)
	}
	if _, err := newCreateInput(newCreateArgs{name: "\x1b[31m#7"}, "shell", wd); !errors.Is(err, errNameStartsWithHash) {
		t.Errorf("escape then #7: err=%v, want errNameStartsWithHash", err)
	}
	in, err = newCreateInput(newCreateArgs{name: "\x1b[2J\x07 "}, "shell", wd)
	if err != nil || in.Name != "" || in.NameSource != "derived" {
		t.Errorf("escape-only name: %+v %v, want blank and derived", in, err)
	}
}
