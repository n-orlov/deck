package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// seedCtlSessions applies env to the process, then writes one row per name (id
// "id-<name>") into the default profile's state database; names in tombstoned
// are soft-deleted afterwards. It returns env for runWithEnv.
func seedCtlSessions(t *testing.T, names, tombstoned []string) []string {
	t.Helper()
	clearDeckProfile(t)
	env := tempDeckEnv(t)
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "default")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	at := time.Unix(1000, 0).UnixMilli()
	for _, name := range append(append([]string{}, names...), tombstoned...) {
		if _, err := db.CreateSession(ctx, store.CreateSessionInput{
			ID: "id-" + name, Name: name, CWD: "/work", Agent: "shell", CapturedPath: "/bin/sh",
			Status: "idle", StatusSource: "hook", StatusAt: at, CreatedAt: at, NameSource: "user", PermissionProfile: "safe",
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range tombstoned {
		if err := db.SoftDeleteSession(ctx, "id-"+name, time.Now().UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	return env
}

// R431: <session> is an exact name or #<id>; nothing else resolves, and an
// unresolved reference is exit 3 with nothing on stdout.
func TestCtlAddressingResolvesOnlyAnExactNameOrHashID(t *testing.T) {
	privateTmuxSocket(t)
	env := seedCtlSessions(t, []string{"Alpha", "alpha-two"}, []string{"gone"})
	for _, tc := range []struct {
		ref  string
		code int
	}{
		{"Alpha", 0},
		{"#id-Alpha", 0},
		{"alpha-two", 0},
		{"Alp", 3},        // a name prefix
		{"alpha", 3},      // a name in different case, and a prefix of alpha-two
		{"ALPHA", 3},      // a name in different case
		{"#id-nosuch", 3}, // #<id> of no row
		{"#", 3},          // a bare #
		{"#id-Alp", 3},    // an id prefix
		{"#id-alpha", 3},  // an id in different case
		{"gone", 3},       // the name of a tombstoned row
		{"#id-gone", 3},   // the id of a tombstoned row
		{"id-Alpha", 3},   // an id without the #
		{"Alpha ", 3},     // trailing space
	} {
		for _, json := range []bool{false, true} {
			args := []string{"-ctl", "show", tc.ref}
			if json {
				args = append(args, "--json")
			}
			code, stdout, stderr := runWithEnv(t, env, args...)
			if code != tc.code {
				t.Errorf("deck %q: exit %d, want %d (stderr %q)", args, code, tc.code, stderr)
			}
			if tc.code == 3 && stdout != "" {
				t.Errorf("deck %q: stdout %q, want nothing", args, stdout)
			}
			if tc.code == 3 && !strings.HasPrefix(stderr, "deck -ctl show: ") {
				t.Errorf("deck %q: stderr %q, want the `deck -ctl show: <cause>` format", args, stderr)
			}
			if tc.code == 0 && stderr != "" {
				t.Errorf("deck %q: stderr %q, want nothing", args, stderr)
			}
		}
	}
}

// decodeOneDocument fails unless stdout holds exactly one JSON document and
// nothing after it.
func decodeOneDocument(t *testing.T, stdout string) any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(stdout))
	var doc any
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("stdout %q is not a JSON document: %v", stdout, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		t.Fatalf("stdout %q has a second document or trailing bytes (%v)", stdout, err)
	}
	if strings.TrimRight(stdout, "\n") != strings.TrimSpace(stdout) || !strings.HasSuffix(stdout, "\n") {
		t.Fatalf("stdout %q has stray whitespace around the document", stdout)
	}
	return doc
}

// R431: --json writes exactly one JSON document on stdout, an array for list
// and an object for show, with nothing after it.
func TestCtlJSONStdoutIsExactlyOneDocument(t *testing.T) {
	privateTmuxSocket(t)
	env := seedCtlSessions(t, []string{"one", "two"}, nil)
	code, stdout, stderr := runWithEnv(t, env, "-ctl", "list", "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("list --json: exit %d stderr %q", code, stderr)
	}
	if list, ok := decodeOneDocument(t, stdout).([]any); !ok || len(list) != 2 {
		t.Fatalf("list --json stdout %q, want one array of 2", stdout)
	}
	code, stdout, stderr = runWithEnv(t, env, "-ctl", "show", "two", "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("show --json: exit %d stderr %q", code, stderr)
	}
	if obj, ok := decodeOneDocument(t, stdout).(map[string]any); !ok || obj["name"] != "two" {
		t.Fatalf("show --json stdout %q, want one object for two", stdout)
	}
}

// R431: an error from list or show is on stderr only, as
// `deck -ctl <verb>: <cause>`, and --json does not change that.
func TestCtlErrorsAreStderrOnly(t *testing.T) {
	env := seedCtlSessions(t, []string{"one"}, nil)
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"list", "extra"}, 2},
		{[]string{"list", "--bogus"}, 2},
		{[]string{"list", "--json", "extra"}, 2},
		{[]string{"show"}, 2},
		{[]string{"show", "--json"}, 2},
		{[]string{"show", "one", "two"}, 2},
		{[]string{"show", "--bogus", "one"}, 2},
		{[]string{"show", "nosuch"}, 3},
		{[]string{"show", "nosuch", "--json"}, 3},
	} {
		code, stdout, stderr := runWithEnv(t, env, append([]string{"-ctl"}, tc.args...)...)
		var buf bytes.Buffer
		buf.WriteString("deck -ctl " + tc.args[0] + ": ")
		if code != tc.code || stdout != "" || !strings.HasPrefix(stderr, buf.String()) ||
			strings.Count(stderr, "\n") != 1 || !strings.HasSuffix(stderr, "\n") {
			t.Errorf("deck -ctl %q: exit=%d stdout=%q stderr=%q, want %d, an empty stdout and one `%s<cause>` line",
				tc.args, code, stdout, stderr, tc.code, buf.String())
		}
	}
}
