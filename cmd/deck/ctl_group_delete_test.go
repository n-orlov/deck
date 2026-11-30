package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// ctlGroupDeleteRun runs `-ctl group delete args...` with stdin as given.
func ctlGroupDeleteRun(t *testing.T, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	code = run(append([]string{"deck", "-ctl", "group", "delete"}, args...), strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

func ctlGroupNames(t *testing.T, settings config.Settings) []string {
	t.Helper()
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	groups, err := db.ListGroups(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, g := range groups {
		names = append(names, g.Name)
	}
	return names
}

func ctlGroupSession(t *testing.T, settings config.Settings, name string) store.Session {
	t.Helper()
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	s, err := db.GetSession(context.Background(), "id-"+name)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// ctlGroupSeedRunning seeds a running session named name in group with a real
// tmux session behind it, and returns its pane id and pid.
func ctlGroupSeedRunning(t *testing.T, settings config.Settings, name string, group *int64) (paneID, panePID string) {
	t.Helper()
	ctlGroupSeed(t, settings, name, group)
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	err = db.UpdateSessionStatus(context.Background(), store.StatusUpdateInput{SessionID: "id-" + name, Status: "running", Reason: "test", Source: "hook", At: time.Now().UnixMilli(), EventKind: "status"})
	_ = db.Close()
	if err != nil {
		t.Fatal(err)
	}
	socket := os.Getenv("DECK_TMUX_SOCKET")
	target := "deck_" + store.Slug(name)
	if out, err := exec.Command("tmux", "-L", socket, "new-session", "-d", "-s", target, "sleep 600").CombinedOutput(); err != nil { //nolint:gosec // a test's own private tmux socket
		t.Fatalf("start the pane: %v: %s", err, out)
	}
	return ctlGroupPane(t, name)
}

// ctlGroupPane is the pane id and pid of the session's tmux session ("" when gone).
func ctlGroupPane(t *testing.T, name string) (paneID, panePID string) {
	t.Helper()
	out, err := exec.Command("tmux", "-L", os.Getenv("DECK_TMUX_SOCKET"), "list-panes", "-t", "deck_"+store.Slug(name), "-F", "#{pane_id} #{pane_pid}").Output() //nolint:gosec // a test's own private tmux socket
	if err != nil {
		return "", ""
	}
	id, pid, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
	return id, pid
}

// R448: an empty group is deleted with no flag; --json says so.
func TestCtlGroupDeleteEmptyGroupNeedsNoFlag(t *testing.T) {
	settings, _ := ctlGroupProfile(t, "empty", "keep", "other")
	code, stdout, stderr := ctlGroupDeleteRun(t, "", "EMPTY")
	if code != 0 || stdout != "deleted group \"empty\"\n" || stderr != "" {
		t.Errorf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if got := strings.Join(ctlGroupNames(t, settings), ","); got != "keep,other" {
		t.Errorf("groups after = %q, want keep,other", got)
	}
	code, stdout, _ = ctlGroupDeleteRun(t, "", "other", "--json")
	var view struct {
		ID       int64  `json:"id"`
		Name     string `json:"name"`
		Members  int    `json:"members"`
		Sessions string `json:"sessions"`
	}
	ctlOneJSON(t, stdout, &view)
	if code != 0 || view.Name != "other" || view.Members != 0 || view.Sessions != "none" || view.ID == 0 {
		t.Errorf("exit=%d view=%+v", code, view)
	}
}

// R448: a group with members and no flag is refused with exit 4, nothing
// changes and the members are listed on stderr (a tombstoned one is not).
func TestCtlGroupDeleteWithMembersAndNoFlagIsRefused(t *testing.T) {
	settings, ids := ctlGroupProfile(t, "crew")
	ctlGroupSeed(t, settings, "alpha", &ids[0])
	ctlGroupSeed(t, settings, "bravo", &ids[0])
	ctlGroupSeed(t, settings, "gone", &ids[0])
	ctlGroupTombstone(t, settings.Paths, "gone")
	code, stdout, stderr := ctlGroupDeleteRun(t, "", "crew")
	if code != 4 || stdout != "" {
		t.Errorf("exit=%d stdout=%q, want 4 and nothing", code, stdout)
	}
	for _, want := range []string{"alpha", "bravo", "--move-to-default", "--delete-sessions"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr %q lacks %q", stderr, want)
		}
	}
	if strings.Contains(stderr, "gone") {
		t.Errorf("stderr %q lists a tombstoned session", stderr)
	}
	if got := ctlGroupNames(t, settings); len(got) != 1 || got[0] != "crew" {
		t.Errorf("groups = %v, want crew kept", got)
	}
	for _, name := range []string{"alpha", "bravo"} {
		if s := ctlGroupSession(t, settings, name); s.GroupID == nil || *s.GroupID != ids[0] || s.Status != "idle" {
			t.Errorf("%s changed: group=%v status=%s", name, s.GroupID, s.Status)
		}
	}
}

// R448: --move-to-default with a running member leaves it running, with the same
// pane id and pid, its group NULL, and the group row deleted.
func TestCtlGroupDeleteMoveToDefaultKeepsARunningMemberRunning(t *testing.T) {
	settings, ids := ctlGroupProfile(t, "crew")
	paneID, panePID := ctlGroupSeedRunning(t, settings, "live", &ids[0])
	ctlGroupSeed(t, settings, "idle1", &ids[0])
	if paneID == "" || panePID == "" {
		t.Fatalf("no pane started: %q %q", paneID, panePID)
	}
	code, stdout, stderr := ctlGroupDeleteRun(t, "", "crew", "--move-to-default")
	if code != 0 || !strings.Contains(stdout, `deleted group "crew"`) || stderr != "" {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	gotID, gotPID := ctlGroupPane(t, "live")
	if gotID != paneID || gotPID != panePID {
		t.Errorf("pane = %q/%q, want unchanged %q/%q", gotID, gotPID, paneID, panePID)
	}
	for _, name := range []string{"live", "idle1"} {
		s := ctlGroupSession(t, settings, name)
		if s.GroupID != nil {
			t.Errorf("%s group = %d, want NULL", name, *s.GroupID)
		}
		if s.DeletedAt != 0 {
			t.Errorf("%s was tombstoned", name)
		}
	}
	if s := ctlGroupSession(t, settings, "live"); s.Status != "running" {
		t.Errorf("live status = %q, want running", s.Status)
	}
	if got := ctlGroupNames(t, settings); len(got) != 0 {
		t.Errorf("groups = %v, want none", got)
	}
}

// R448: --delete-sessions --yes with a running member stops and tombstones it
// through -ctl delete's path (restorable within the restore window), writes its
// ctl.delete event, then deletes the row.
func TestCtlGroupDeleteSessionsYesDeletesThroughTheDeletePath(t *testing.T) {
	settings, ids := ctlGroupProfile(t, "crew", "other")
	paneID, _ := ctlGroupSeedRunning(t, settings, "live", &ids[0])
	ctlGroupSeed(t, settings, "idle1", &ids[0])
	ctlGroupSeed(t, settings, "bystander", &ids[1])
	if paneID == "" {
		t.Fatal("no pane started")
	}
	code, stdout, stderr := ctlGroupDeleteRun(t, "", "crew", "--delete-sessions", "--yes")
	if code != 0 || !strings.Contains(stdout, `deleted group "crew" and its 2 sessions`) || stderr != "" {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if id, _ := ctlGroupPane(t, "live"); id != "" {
		t.Errorf("the pane %q is still up", id)
	}
	if got := strings.Join(ctlGroupNames(t, settings), ","); got != "other" {
		t.Errorf("groups = %q, want only other", got)
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	events, err := db.ListEvents(ctx, 500)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"live", "idle1"} {
		if s := ctlGroupSession(t, settings, name); s.DeletedAt == 0 {
			t.Errorf("%s is not tombstoned", name)
		}
		if err := db.RestoreSession(ctx, "id-"+name, time.Now().UnixMilli()); err != nil {
			t.Errorf("%s is not restorable: %v", name, err)
		}
	}
	kinds := map[string]bool{}
	for _, e := range events {
		if e.SessionID == "id-live" {
			kinds[e.Kind] = true
		}
	}
	if !kinds["killed"] || !kinds["ctl.delete"] {
		t.Errorf("live's events = %v, want killed and ctl.delete", kinds)
	}
	if s := ctlGroupSession(t, settings, "bystander"); s.DeletedAt != 0 || s.GroupID == nil {
		t.Errorf("a session of another group was touched: %+v", s)
	}
}

// ctlGroupDeleteOnTerminal runs `-ctl group delete args...` with a terminal on
// stdin where answer has been typed.
func ctlGroupDeleteOnTerminal(t *testing.T, answer string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Fatalf("open a pseudo-terminal: %v", err)
	}
	defer ptmx.Close()
	defer tty.Close()
	if _, err := ptmx.Write([]byte(answer + "\n")); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code = run(append([]string{"deck", "-ctl", "group", "delete"}, args...), tty, &out, &errb)
	return code, out.String(), errb.String()
}

// R448: on a terminal, --delete-sessions without --yes asks even for an empty
// group: an answer other than y keeps it (exit 1), y deletes it.
func TestCtlGroupDeleteSessionsOnATerminalAsksForAnEmptyGroup(t *testing.T) {
	settings, _ := ctlGroupProfile(t, "empty")
	const prompt = `delete group "empty" and its 0 sessions? [y/N] `
	code, stdout, stderr := ctlGroupDeleteOnTerminal(t, "yes", "empty", "--delete-sessions")
	if code != 1 || stdout != "" || !strings.Contains(stderr, prompt) {
		t.Fatalf("answer yes: exit=%d stdout=%q stderr=%q, want 1 after the prompt", code, stdout, stderr)
	}
	if got := strings.Join(ctlGroupNames(t, settings), ","); got != "empty" {
		t.Fatalf("groups = %q after a refused answer, want empty kept", got)
	}
	code, stdout, stderr = ctlGroupDeleteOnTerminal(t, "y", "empty", "--delete-sessions")
	if code != 0 || !strings.Contains(stdout, `deleted group "empty"`) || !strings.Contains(stderr, prompt) {
		t.Fatalf("answer y: exit=%d stdout=%q stderr=%q, want 0 after the prompt", code, stdout, stderr)
	}
	if got := ctlGroupNames(t, settings); len(got) != 0 {
		t.Fatalf("groups = %v after y, want none", got)
	}
}

// R448: --delete-sessions without --yes on a pipe, both flags, a missing group
// name argument, default, an unknown group and an unknown flag.
func TestCtlGroupDeleteUsageAndExitCodes(t *testing.T) {
	settings, ids := ctlGroupProfile(t, "crew")
	ctlGroupSeed(t, settings, "alpha", &ids[0])
	for _, tc := range []struct {
		args []string
		want int
		in   string
	}{
		{[]string{"crew", "--delete-sessions"}, 2, "y\n"},
		{[]string{"crew", "--move-to-default", "--delete-sessions", "--yes"}, 2, ""},
		{[]string{"default"}, 2, ""},
		{[]string{"DEFAULT", "--move-to-default"}, 2, ""},
		{[]string{}, 2, ""},
		{[]string{"a", "b"}, 2, ""},
		{[]string{"crew", "--bogus"}, 2, ""},
		{[]string{"nosuch"}, 3, ""},
		{[]string{"nosuch", "--move-to-default"}, 3, ""},
	} {
		code, stdout, stderr := ctlGroupDeleteRun(t, tc.in, tc.args...)
		if code != tc.want || stdout != "" || stderr == "" {
			t.Errorf("%q: exit=%d stdout=%q stderr=%q, want %d with a message", tc.args, code, stdout, stderr, tc.want)
		}
	}
	if got := ctlGroupNames(t, settings); len(got) != 1 {
		t.Errorf("groups = %v, want crew untouched", got)
	}
	if s := ctlGroupSession(t, settings, "alpha"); s.GroupID == nil || s.DeletedAt != 0 {
		t.Errorf("alpha changed: %+v", s)
	}
}

// R448: group delete --help is exit 0 with the usage on stdout, naming the prompt.
func TestCtlGroupDeleteHelp(t *testing.T) {
	ctlGroupProfile(t)
	for _, args := range [][]string{{"-ctl", "group", "delete", "--help"}, {"-ctl", "group", "delete", "crew", "-h"}} {
		code, stdout, stderr := runWithEnv(t, nil, args...)
		if code != 0 || stderr != "" || !strings.Contains(stdout, "-ctl group delete [--move-to-default | --delete-sessions] [--yes] [--json]") ||
			!strings.Contains(stdout, `delete group "<name>" and its N sessions? [y/N]`) {
			t.Errorf("%q: exit=%d stdout=%q stderr=%q", args, code, stdout, stderr)
		}
	}
}
