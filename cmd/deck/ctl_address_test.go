package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// seedProfileSessions writes one idle shell row per name into profile's state
// database, with the id "<profile>-<name>".
func seedProfileSessions(t *testing.T, profile string, names ...string) {
	t.Helper()
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, profile)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	at := time.Unix(1000, 0).UnixMilli()
	for _, name := range names {
		if _, err := db.CreateSession(context.Background(), store.CreateSessionInput{
			ID: profile + "-" + name, Name: name, CWD: "/" + profile, Agent: "shell", CapturedPath: "/bin/sh",
			Status: "idle", StatusSource: "hook", StatusAt: at, CreatedAt: at, NameSource: "user", PermissionProfile: "safe",
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// privateTmuxSocket keeps a test's tmux calls off the socket deck derives for a
// profile. No server runs on it, so no session has a pane.
func privateTmuxSocket(t *testing.T) {
	t.Helper()
	tmuxTmp := t.TempDir()
	if err := os.Mkdir(filepath.Join(tmuxTmp, fmt.Sprintf("tmux-%d", os.Getuid())), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX_TMPDIR", tmuxTmp)
	t.Setenv("DECK_TMUX_SOCKET", "ctl-address-test")
}

// addressEnv is a default profile and a profile "work" with their sessions. No
// session has a pane, and every call asks a private tmux socket about that. That
// an addressed call uses the addressed profile's own socket is proven in
// features/ctl_address.feature.
func addressEnv(t *testing.T) []string {
	t.Helper()
	privateTmuxSocket(t)
	env := seedCtlSessions(t, []string{"here", "work/shadow"}, nil)
	seedProfileSessions(t, "work", "far", "shadow", "a/b")
	return env
}

// R571: <profile>/<name> and <profile>/#<id> reach another profile's session,
// with the output and exit code of `deck <profile> -ctl <verb> <name>`.
func TestCtlAddressReachesAnotherProfilesSession(t *testing.T) {
	env := addressEnv(t)
	for _, tc := range []struct {
		verb []string
		ref  string
		name string
	}{
		{[]string{"show", "--json"}, "work/far", "far"},
		{[]string{"show"}, "work/#work-far", "far"},
		{[]string{"show"}, "work/a/b", "a/b"},
		{[]string{"wait"}, "work/far", "far"},
		{[]string{"wait", "--json"}, "work/#work-far", "far"},
		{[]string{"read"}, "work/far", "far"},
		{[]string{"send", "-m", "hi"}, "work/far", "far"},
	} {
		code, stdout, stderr := runWithEnv(t, env, append([]string{"-ctl", tc.verb[0], tc.ref}, tc.verb[1:]...)...)
		wantCode, wantOut, wantErr := runWithEnv(t, env, append([]string{"work", "-ctl", tc.verb[0], tc.name}, tc.verb[1:]...)...)
		if code != wantCode || stdout != wantOut || stderr != wantErr {
			t.Errorf("%v %q = %d, %q, %q; `deck work` gives %d, %q, %q", tc.verb, tc.ref, code, stdout, stderr, wantCode, wantOut, wantErr)
		}
		if wantCode == ctlExitNotFound {
			t.Errorf("%v %q: `deck work` found no session (%q)", tc.verb, tc.name, wantErr)
		}
	}
}

// R571: the call's own profile may be named in the address.
func TestCtlAddressMayNameTheCallsOwnProfile(t *testing.T) {
	env := addressEnv(t)
	for _, args := range [][]string{
		{"-ctl", "show", "default/here"},
		{"work", "-ctl", "show", "work/far"},
		{"work", "-ctl", "show", "default/here"},
	} {
		if code, _, stderr := runWithEnv(t, env, args...); code != 0 {
			t.Errorf("deck %q: exit %d, stderr %q", args, code, stderr)
		}
	}
}

// R571: the whole reference is looked up in the call's own profile first.
func TestCtlAddressLosesToALocalNameWithASlash(t *testing.T) {
	env := addressEnv(t)
	code, stdout, stderr := runWithEnv(t, env, "-ctl", "show", "work/shadow")
	if code != 0 || stderr != "" {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "id-work/shadow") || strings.Contains(stdout, "work-shadow") {
		t.Fatalf("stdout %q, want the local session named work/shadow", stdout)
	}
}

// R571: an address that finds nothing is exit 3 with one line, and a profile
// that does not exist is named and not created.
func TestCtlAddressThatFindsNothingIsExit3(t *testing.T) {
	env := addressEnv(t)
	for _, tc := range []struct {
		ref  string
		want string
	}{
		{"nosuch/far", `no profile "nosuch"`},
		{"work/missing", `"work/missing"`},
		{"work/#work-missing", `"work/#work-missing"`},
		{"work/", `"work/"`},
		{"WORK/far", `"WORK/far"`},
		{"/far", `"/far"`},
		{"x y/far", `"x y/far"`},
		{"here/far/more", `no profile "here"`},
	} {
		for _, verb := range [][]string{{"show"}, {"read"}, {"wait"}, {"send", "-m", "hi"}} {
			args := append([]string{"-ctl", verb[0], tc.ref}, verb[1:]...)
			code, stdout, stderr := runWithEnv(t, env, args...)
			if code != ctlExitNotFound || stdout != "" {
				t.Errorf("deck %q: exit %d, stdout %q (stderr %q), want 3 and nothing", args, code, stdout, stderr)
			}
			if strings.Count(stderr, "\n") != 1 || !strings.HasPrefix(stderr, "deck -ctl "+verb[0]+": no session ") || !strings.Contains(stderr, tc.want) {
				t.Errorf("deck %q: stderr %q, want one line containing %s", args, stderr, tc.want)
			}
		}
	}
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "nosuch")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{settings.Paths.DataDir, settings.Paths.LogDir, filepath.Dir(settings.Paths.ConfigFile)} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("%s: %v, want no such directory", dir, err)
		}
	}
	if code, _, stderr := runWithEnv(t, env, "nosuch", "-ctl", "show", "far"); code != ctlExitFailure || !strings.Contains(stderr, `no profile "nosuch"`) {
		t.Errorf("deck nosuch -ctl show: exit %d, stderr %q, want 1", code, stderr)
	}
}

// deckFiles lists every file and directory under the directories env names.
func deckFiles(t *testing.T, env []string) []string {
	t.Helper()
	var files []string
	for _, kv := range env {
		_, root, _ := strings.Cut(kv, "=")
		if !filepath.IsAbs(root) {
			continue
		}
		err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			files = append(files, path)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return files
}

// R571: a lookup that finds nothing creates nothing, also in a profile that
// exists and has no state database yet, addressed or the call's own.
func TestCtlAddressThatFindsNothingCreatesNothing(t *testing.T) {
	env := addressEnv(t)
	if code, _, stderr := runWithEnv(t, env, "--create-profile", "empty"); code != 0 {
		t.Fatalf("--create-profile: exit %d, %q", code, stderr)
	}
	before := deckFiles(t, env)
	for _, lead := range [][]string{{"-ctl"}, {"empty", "-ctl"}} {
		for _, verb := range [][]string{{"show"}, {"read"}, {"wait"}, {"send", "-m", "hi"}} {
			for _, ref := range []string{"empty/missing", "empty/#missing", "nosuch/missing", "work/missing", "missing"} {
				args := append(append(append([]string{}, lead...), verb[0], ref), verb[1:]...)
				code, stdout, stderr := runWithEnv(t, env, args...)
				if code != ctlExitNotFound || stdout != "" || strings.Count(stderr, "\n") != 1 {
					t.Errorf("deck %q: exit %d, stdout %q, stderr %q, want 3, nothing and one line", args, code, stdout, stderr)
				}
				if after := deckFiles(t, env); !slices.Equal(after, before) {
					t.Fatalf("deck %q changed the files from %q to %q", args, before, after)
				}
			}
		}
	}
}

// An addressed profile that cannot be read is a failure, not "no session".
func TestCtlAddressReportsAnUnreadableProfile(t *testing.T) {
	env := addressEnv(t)
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "work")
	if err != nil {
		t.Fatal(err)
	}
	writeProfileFixture(t, settings.Paths.ConfigFile, "no equals sign")
	code, stdout, stderr := runWithEnv(t, env, "-ctl", "show", "work/far")
	if code != ctlExitFailure || stdout != "" || !strings.Contains(stderr, "configuration:") {
		t.Fatalf("exit %d, stdout %q, stderr %q, want 1 and the configuration", code, stdout, stderr)
	}
}

// R571 gives these verbs no address yet: they refuse one and change nothing.
func TestCtlVerbsWithoutTheAddressFormRefuseIt(t *testing.T) {
	env := addressEnv(t)
	for _, args := range [][]string{
		{"prompt", "work/far"},
		{"answer", "work/far", "Yes"},
		{"resume", "work/far"},
		{"stop", "work/far"},
		{"rename", "work/far", "other"},
		{"delete", "work/far", "--yes"},
	} {
		code, stdout, stderr := runWithEnv(t, env, append([]string{"-ctl"}, args...)...)
		if code != ctlExitNotFound || stdout != "" {
			t.Errorf("%q: exit %d, stdout %q, stderr %q, want 3", args, code, stdout, stderr)
		}
	}
	if code, stdout, _ := runWithEnv(t, env, "work", "-ctl", "show", "far"); code != 0 || !strings.Contains(stdout, "far") {
		t.Fatalf("the addressed session changed: %d, %q", code, stdout)
	}
}

// R571: the usage of the four verbs names the address form.
func TestCtlHelpNamesTheAddressForm(t *testing.T) {
	env := addressEnv(t)
	for _, verb := range []string{"show", "read", "wait", "send"} {
		code, stdout, _ := runWithEnv(t, env, "-ctl", verb, "--help")
		if code != 0 || !strings.Contains(stdout, "<profile>/<name>") || !strings.Contains(stdout, "<profile>/#<id>") {
			t.Errorf("%s --help: exit %d, %q", verb, code, stdout)
		}
	}
}
