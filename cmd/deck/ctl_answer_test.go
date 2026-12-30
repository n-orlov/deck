package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
)

const (
	answerYes = "Yes, I trust this folder"
	answerNo  = "No, exit"
)

// ctlDialogScript is a pane that behaves as a dialog: $1 holds its screens,
// $2 names the first. Each key is logged to $1/keys; a file <screen>.<key>
// names what the key leads to: another screen, or one of the actions below.
const ctlDialogScript = `#!/usr/bin/env bash
dir=$1 state=$2
stty -echo -icanon min 1 time 0
# One write per redraw: a capture never sees a blank or half-drawn pane.
draw() { { printf '\033[H\033[2J'; cat "$dir/$state"; } >"$dir/frame"; cat "$dir/frame"; }
draw
while :; do
  IFS= read -rsn1 key || exit 0
  case $key in
    $'\033') IFS= read -rsn2 key; case $key in *A) key=Up ;; *B) key=Down ;; esac ;;
    '') key=Enter ;;
  esac
  echo "$key" >>"$dir/keys"
  [[ -e "$dir/$state.$key" ]] || continue
  state=$(<"$dir/$state.$key")
  case $state in
    exit) exit 0 ;;
    closing) printf '\033[H\033[2J'; sleep 0.7; exit 0 ;;
    respawn) tmux respawn-pane -k -t "$TMUX_PANE" "bash '$dir/pane.sh' '$dir' respawned"; sleep 30 ;;
    held) until [[ -e "$dir/release" ]]; do sleep 0.02; done; state=idle ;;
  esac
  draw
done
`

// ctlDialogScreens are the screens of kind's folder-trust dialog with the
// cursor on "yes" and on "no", its idle composer, and the keys that move
// between the two.
func ctlDialogScreens(t *testing.T, kind string) map[string]string {
	t.Helper()
	trim := func(path ...string) string { return strings.TrimRight(ctlPromptCapture(t, path...), "\n ") }
	screens := map[string]string{}
	if kind == "agy" {
		yes := trim("agy", "waiting-trust.txt")
		screens["yes"] = yes
		screens["no"] = strings.Replace(yes, "> Yes, I trust this folder\n  No, exit", "  Yes, I trust this folder\n> No, exit", 1)
		screens["idle"] = trim("agy", "idle.txt")
		screens["yes.Down"], screens["no.Up"] = "no", "yes"
	} else {
		no := trim("claude", "waiting-trust-folder.txt")
		screens["no"] = no
		screens["yes"] = strings.Replace(no, " ❯ No, exit\n   Yes, I trust this folder", "   No, exit\n ❯ Yes, I trust this folder", 1)
		screens["idle"] = trim("claude", "idle-no-shell.txt")
		screens["no.Down"], screens["yes.Up"] = "yes", "no"
	}
	if screens["yes"] == screens["no"] {
		t.Fatalf("%s: the capture no longer holds the two option lines", kind)
	}
	screens["yes.Enter"], screens["no.Enter"] = "idle", "exit"
	return screens
}

// ctlDialogSession is one seeded session whose pane is the scripted dialog.
type ctlDialogSession struct {
	env      []string
	slug     string
	dir      string
	settings config.Settings
}

// startCtlDialog seeds a `waiting` (folder trust) session of agent and starts
// its pane on screen start of screens (none when screens is nil).
func startCtlDialog(t *testing.T, agentKind, start string, screens map[string]string) ctlDialogSession {
	t.Helper()
	env, slug := seedCtlWaitSession(t, "asking", agentKind, "idle")
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "default")
	if err != nil {
		t.Fatal(err)
	}
	s := ctlDialogSession{env: env, slug: slug, dir: t.TempDir(), settings: settings}
	s.update(t, store.StatusUpdateInput{Status: "waiting", Reason: "folder trust", Source: "user"})
	if screens == nil {
		return s
	}
	screens = cloneScreens(screens)
	screens["pane.sh"] = ctlDialogScript
	for name, body := range screens {
		if err := os.WriteFile(filepath.Join(s.dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	command := "bash '" + filepath.Join(s.dir, "pane.sh") + "' '" + s.dir + "' '" + start + "'"
	if out, err := s.tmux("-f", "/dev/null", "new-session", "-d", "-x", "200", "-y", "60", "-s", "deck_"+slug, command); err != nil {
		t.Skipf("no usable tmux to hold a live pane: %v: %s", err, out)
	}
	t.Cleanup(func() { _, _ = s.tmux("kill-server") })
	rows := strings.Split(screens[start], "\n")
	last := strings.TrimSpace(rows[len(rows)-1])
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		out, err := s.tmux("capture-pane", "-p", "-t", "deck_"+slug)
		if err == nil && strings.Contains(out, last) {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("the pane never drew %q: %v: %s", last, err, out)
		}
	}
}

func cloneScreens(screens map[string]string) map[string]string {
	clone := map[string]string{}
	for name, body := range screens {
		clone[name] = body
	}
	return clone
}

func (s ctlDialogSession) tmux(args ...string) (string, error) {
	out, err := exec.Command("tmux", append([]string{"-L", os.Getenv("DECK_TMUX_SOCKET")}, args...)...).CombinedOutput() //nolint:gosec // a test's own private tmux socket
	return string(out), err
}

func (s ctlDialogSession) db(t *testing.T, use func(*store.Store) error) {
	t.Helper()
	db, err := store.Open(s.settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := use(db); err != nil {
		t.Fatal(err)
	}
}

func (s ctlDialogSession) update(t *testing.T, input store.StatusUpdateInput) {
	t.Helper()
	input.SessionID, input.At = "id-asking", time.Now().UnixMilli()
	s.db(t, func(db *store.Store) error { return db.UpdateSessionStatus(context.Background(), input) })
}

func (s ctlDialogSession) keys(t *testing.T) []string {
	t.Helper()
	logged, err := os.ReadFile(filepath.Join(s.dir, "keys"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Fields(string(logged))
}

// answered is the ctl.answer events, their audit lines and the row.
func (s ctlDialogSession) answered(t *testing.T) (events []store.Event, lines []string, row store.Session) {
	t.Helper()
	row, all, audit := ctlPromptRecords(t, "asking")
	for _, event := range all {
		if event.Kind == "ctl.answer" {
			events = append(events, event)
		}
	}
	for _, line := range strings.Split(audit, "\n") {
		if strings.Contains(line, `"ctl.answer"`) {
			lines = append(lines, line)
		}
	}
	return events, lines, row
}

// R522: answer moves the cursor with arrow keys to the option whose whole
// label was named and presses Enter there, for claude and agy, both options
// and both starting cursors. It records one ctl.answer event and audit line
// holding only a length and a hash, takes a pane that ends after No as gone,
// and turns an accepted row into starting.
func TestCtlAnswerMovesTheCursorThenPressesEnter(t *testing.T) {
	for _, agentKind := range []string{"claude", "agy"} {
		for _, option := range []string{answerYes, answerNo} {
			for _, start := range []string{"yes", "no"} {
				t.Run(agentKind+"/"+option+"/from "+start, func(t *testing.T) {
					s := startCtlDialog(t, agentKind, start, ctlDialogScreens(t, agentKind))
					code, stdout, stderr := runWithEnv(t, s.env, "-ctl", "answer", "asking", option)
					if code != 0 || stdout != "asking: answered\n" || stderr != "" {
						t.Fatalf("exit=%d stdout=%q stderr=%q keys=%v", code, stdout, stderr, s.keys(t))
					}
					checkCtlAnswerKeys(t, agentKind, start, option, s.keys(t))
					checkCtlAnswerRecord(t, s, option)
				})
			}
		}
	}
}

func checkCtlAnswerKeys(t *testing.T, agentKind, start, option string, got []string) {
	t.Helper()
	target := map[string]string{answerYes: "yes", answerNo: "no"}[option]
	// claude draws No above Yes, agy Yes above No.
	above := map[string]string{"claude": "no", "agy": "yes"}[agentKind]
	want := []string{"Enter"}
	switch {
	case start == target:
	case target == above:
		want = []string{"Up", "Enter"}
	default:
		want = []string{"Down", "Enter"}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("keys = %v, want %v", got, want)
	}
}

func checkCtlAnswerRecord(t *testing.T, s ctlDialogSession, option string) {
	t.Helper()
	events, lines, row := s.answered(t)
	digest, err := json.Marshal(service.DigestMessage(option))
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Payload != string(digest) || events[0].Reason != "" {
		t.Fatalf("ctl.answer events = %+v, want one with payload %s", events, digest)
	}
	if len(lines) != 1 || !strings.Contains(lines[0], `"message":`+string(digest)) || strings.Contains(lines[0], option) {
		t.Fatalf("audit lines = %q, want one with the digest only", lines)
	}
	wantStatus, wantReason := "starting", ""
	if option == answerNo {
		wantStatus, wantReason = "waiting", "folder trust"
	}
	if row.Status != wantStatus || row.StatusReason != wantReason {
		t.Fatalf("row = %q (%q), want %q (%q)", row.Status, row.StatusReason, wantStatus, wantReason)
	}
}

// R522: the option may follow `--`, as may an option-like word, and --json
// prints one object.
func TestCtlAnswerCommandLine(t *testing.T) {
	s := startCtlDialog(t, "claude", "no", ctlDialogScreens(t, "claude"))
	code, stdout, stderr := runWithEnv(t, s.env, "-ctl", "answer", "#id-asking", "--json", "--", answerYes)
	var got ctlAnswerView
	if err := json.Unmarshal([]byte(stdout), &got); err != nil || code != 0 {
		t.Fatalf("exit=%d stdout=%q stderr=%q: %v", code, stdout, stderr, err)
	}
	want := ctlAnswerView{Session: "asking", ID: "id-asking", Option: answerYes, Status: "starting"}
	if got != want || strings.Contains(stdout, "outcome") {
		t.Fatalf("document = %q, want %+v", stdout, want)
	}
	for _, args := range [][]string{{"--wait", "--timeout=2s", "a", "b"}, {"a", "--", "--force"}, {"--json", "--wait", "--timeout", "2s", "--", "a", "-x"}} {
		if _, err := parseCtlAnswerArgs(args); err != nil {
			t.Errorf("parse %q: %v", args, err)
		}
	}
	code, help, _ := runWithEnv(t, s.env, "-ctl", "answer", "--help")
	flat := strings.Join(strings.Fields(help), " ")
	for _, want := range []string{"answer <session> [--wait [--timeout <duration>]] [--json] [--] <option>", "-ctl prompt",
		"accept only a folder your task covers", "no --force", "answer --wait", "exit 2", "exit 4", "exit 5", "exit 1"} {
		if code != 0 || !strings.Contains(flat, want) {
			t.Errorf("answer --help lacks %q:\n%s", want, help)
		}
	}
}

// ctlAnswerRefusal is one `answer` that must press no Enter.
type ctlAnswerRefusal struct {
	agent, status string
	screens       func(map[string]string)
	noPane        bool
	before        func(*testing.T, ctlDialogSession)
	args          []string
	code          int
	stderr        string
}

// ctlFailingCapture puts a tmux on PATH whose capture-pane fails.
func ctlFailingCapture(t *testing.T, _ ctlDialogSession) {
	t.Helper()
	realTmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	shim := "#!/bin/sh\nfor a; do [ \"$a\" = capture-pane ] && { echo 'capture refused' >&2; exit 1; }; done\nexec '" + realTmux + "' \"$@\"\n"
	if err := testexec.WriteFile(filepath.Join(dir, "tmux"), []byte(shim), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// R522: every refusal and every failure before Enter has its exit code, writes
// no ctl.answer record and presses no Enter.
func TestCtlAnswerRefusalsPressNoEnter(t *testing.T) {
	screen := func(name string, capture ...string) func(map[string]string) {
		return func(m map[string]string) {
			m[name] = strings.TrimRight(ctlPromptCapture(t, capture...), "\n ")
		}
	}
	// onDown makes the arrow lead to a changed copy of the "yes" screen.
	onDown := func(old, replacement string) func(map[string]string) {
		return func(m map[string]string) {
			m["changed"] = strings.Replace(m["yes"], old, replacement, 1)
			if m["changed"] == m["yes"] {
				t.Fatalf("the dialog holds no %q", old)
			}
			m["no.Down"] = "changed"
		}
	}
	usage := "answer takes a session"
	offers := `which offers "No, exit" and "Yes, I trust this folder"`
	cases := map[string]ctlAnswerRefusal{
		"missing option":          {args: []string{"asking"}, code: 2, stderr: usage},
		"--force":                 {args: []string{"asking", "--force", answerYes}, code: 2, stderr: "unknown option --force"},
		"--timeout without wait":  {args: []string{"asking", "--timeout", "5s", answerYes}, code: 2, stderr: "--timeout needs --wait"},
		"bad --timeout":           {args: []string{"asking", "--wait", "--timeout=soon", answerYes}, code: 2, stderr: "positive duration"},
		"--timeout without value": {args: []string{"asking", answerYes, "--timeout"}, code: 2, stderr: "needs a duration"},
		"empty --timeout=":        {args: []string{"asking", "--timeout=", answerYes}, code: 2, stderr: "positive duration"},
		"empty --timeout value":   {args: []string{"asking", "--timeout", "", answerYes}, code: 2, stderr: "positive duration"},
		"empty --timeout, wait":   {args: []string{"asking", "--wait", "--timeout=", answerYes}, code: 2, stderr: "positive duration"},
		"zero --timeout":          {args: []string{"asking", "--timeout=0s", answerYes}, code: 2, stderr: "positive duration"},
		"--timeout twice":         {args: []string{"asking", "--wait", "--timeout=5s", "--timeout=", answerYes}, code: 2, stderr: "given twice"},
		"empty option":            {args: []string{"asking", ""}, code: 2, stderr: offers},
		"yes":                     {args: []string{"asking", "yes"}, code: 2, stderr: offers},
		"y":                       {args: []string{"asking", "y"}, code: 2, stderr: offers},
		"1":                       {args: []string{"asking", "1"}, code: 2, stderr: offers},
		"Yes":                     {args: []string{"asking", "Yes"}, code: 2, stderr: offers},
		"label not on screen":     {args: []string{"asking", "Yes, I trust this repository and my home folder"}, code: 2, stderr: offers},
		"no such session":         {args: []string{"absent", answerYes}, code: 3, stderr: "no session"},
		"no dialog":               {screens: screen("no", "claude", "idle-no-shell.txt"), code: 4, stderr: "no folder-trust dialog"},
		"permission dialog":       {screens: screen("no", "claude", "waiting-permission.txt"), code: 4, stderr: "no folder-trust dialog"},
		"another agent kind":      {agent: "codex", code: 4, stderr: "claude and agy only"},
		"stopped session":         {status: "stopped", noPane: true, code: 4, stderr: "is stopped"},
		"no live pane":            {noPane: true, code: 4, stderr: "no live pane"},
		"unreadable pane":         {before: ctlFailingCapture, code: 1, stderr: "capture refused"},
		"cursor does not arrive":  {screens: func(m map[string]string) { delete(m, "no.Down") }, code: 1, stderr: "the cursor did not reach"},
		"dialog changes":          {screens: onDown("Trust this folder?", "Trust this repository?"), code: 1, stderr: "the dialog changed"},
		"another folder path":     {screens: onDown("/work/project", "/work/elsewhere"), code: 1, stderr: "the dialog changed"},
		"replaced pane": {screens: func(m map[string]string) {
			m["no.Down"], m["respawned"] = "respawn", m["yes"]
			m["respawned.Enter"] = "idle"
		}, code: 1, stderr: "identity drifted"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) { checkCtlAnswerRefusal(t, tc) })
	}
}

func checkCtlAnswerRefusal(t *testing.T, tc ctlAnswerRefusal) {
	t.Helper()
	agentKind, args := tc.agent, tc.args
	if agentKind == "" {
		agentKind = "claude"
	}
	if args == nil {
		args = []string{"asking", answerYes}
	}
	screens := ctlDialogScreens(t, "claude")
	if tc.screens != nil {
		tc.screens(screens)
	}
	if tc.noPane {
		screens = nil
	}
	s := startCtlDialog(t, agentKind, "no", screens)
	if tc.status != "" {
		s.update(t, store.StatusUpdateInput{Status: tc.status, Source: "user"})
	}
	if tc.before != nil {
		tc.before(t, s)
	}
	code, stdout, stderr := runWithEnv(t, s.env, append([]string{"-ctl", "answer"}, args...)...)
	if code != tc.code || stdout != "" || !strings.Contains(stderr, tc.stderr) {
		t.Fatalf("exit=%d stdout=%q stderr=%q, want %d and %q", code, stdout, stderr, tc.code, tc.stderr)
	}
	if keys := s.keys(t); slices.Contains(keys, "Enter") {
		t.Fatalf("Enter was sent: %v", keys)
	}
	if events, lines, _ := s.answered(t); len(events) != 0 || len(lines) != 0 {
		t.Fatalf("a refused answer was recorded: %+v %q", events, lines)
	}
}

// ctlSubstituteCaptures puts a tmux on PATH whose n-th capture-pane, counted
// from 1, prints screens[n] in place of the pane, and returns how many
// captures there were. The first is the one that opens the dialog.
func ctlSubstituteCaptures(t *testing.T, screens map[int]string) func() int {
	t.Helper()
	realTmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for n, screen := range screens {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("screen.%d", n)), []byte(screen+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	shim := "#!/bin/sh\ndir='" + dir + "'\n" + `for a; do
  [ "$a" = capture-pane ] || continue
  echo >>"$dir/count"
  n=$(($(wc -l <"$dir/count")))
  [ -e "$dir/screen.$n" ] && exec cat "$dir/screen.$n"
  break
done
` + "exec '" + realTmux + "' \"$@\"\n"
	if err := testexec.WriteFile(filepath.Join(dir, "tmux"), []byte(shim), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() int {
		counted, err := os.ReadFile(filepath.Join(dir, "count"))
		if err != nil {
			t.Fatal(err)
		}
		return len(counted)
	}
}

// R522: one read before Enter that shows another dialog or none ends answer
// with exit 1 and no Enter, although every later read shows the first dialog
// again.
func TestCtlAnswerAbortsOnAnObservedDialogChange(t *testing.T) {
	screens := ctlDialogScreens(t, "claude")
	stale := screens["no"]
	changed := func(old, replacement string) string {
		other := strings.Replace(screens["yes"], old, replacement, 1)
		if other == screens["yes"] {
			t.Fatalf("the dialog holds no %q", old)
		}
		return other
	}
	trim := func(path ...string) string { return strings.TrimRight(ctlPromptCapture(t, path...), "\n ") }
	for name, substitutes := range map[string]map[int]string{
		"an unrelated screen":       {2: "Unrelated screen"},
		"a blank screen":            {2: ""},
		"the idle composer":         {2: screens["idle"]},
		"a permission dialog":       {2: trim("claude", "waiting-permission.txt")},
		"another folder path":       {2: changed("/work/project", "/work/elsewhere")},
		"another title":             {2: changed("Trust this folder?", "Trust this repository?")},
		"no cursor":                 {2: changed(" ❯ Yes", "   Yes")},
		"after the same dialog":     {2: stale, 3: "Unrelated screen"},
		"another path, later again": {2: stale, 3: stale, 4: changed("/work/project", "/work/elsewhere")},
	} {
		t.Run(name, func(t *testing.T) {
			s := startCtlDialog(t, "claude", "no", screens)
			captures := ctlSubstituteCaptures(t, substitutes)
			code, stdout, stderr := runWithEnv(t, s.env, "-ctl", "answer", "asking", answerYes)
			last := 0
			for n := range substitutes {
				last = max(last, n)
			}
			if got := captures(); got != last {
				t.Fatalf("%d captures, want none after the changed one, %d", got, last)
			}
			if code != ctlExitFailure || stdout != "" || !strings.Contains(stderr, "the dialog changed") {
				t.Fatalf("exit=%d stdout=%q stderr=%q, want 1 and a changed dialog", code, stdout, stderr)
			}
			if keys := s.keys(t); slices.Contains(keys, "Enter") {
				t.Fatalf("Enter was sent: %v", keys)
			}
			if events, lines, _ := s.answered(t); len(events) != 0 || len(lines) != 0 {
				t.Fatalf("a refused answer was recorded: %+v %q", events, lines)
			}
		})
	}
}

// R522: while the same dialog stays on the screen with the cursor not yet
// moved, answer reads again and then presses Enter.
func TestCtlAnswerReadsAgainWhileTheSameDialogStays(t *testing.T) {
	screens := ctlDialogScreens(t, "claude")
	s := startCtlDialog(t, "claude", "no", screens)
	captures := ctlSubstituteCaptures(t, map[int]string{2: screens["no"], 3: screens["no"]})
	code, stdout, stderr := runWithEnv(t, s.env, "-ctl", "answer", "asking", answerYes)
	if code != 0 || stdout != "asking: answered\n" || captures() < 4 {
		t.Fatalf("exit=%d stdout=%q stderr=%q after %d captures", code, stdout, stderr, captures())
	}
	checkCtlAnswerKeys(t, "claude", "no", answerYes, s.keys(t))
}

// R522: a live pane that still shows the dialog 5 seconds after Enter is exit
// 1; the answer is recorded all the same and the row is left as it was.
func TestCtlAnswerDialogThatStaysIsAFailure(t *testing.T) {
	screens := ctlDialogScreens(t, "claude")
	delete(screens, "yes.Enter")
	s := startCtlDialog(t, "claude", "yes", screens)
	began := time.Now()
	code, stdout, stderr := runWithEnv(t, s.env, "-ctl", "answer", "asking", answerYes)
	if code != ctlExitFailure || stdout != "" || !strings.Contains(stderr, "still on the screen") || time.Since(began) < 5*time.Second {
		t.Fatalf("exit=%d stdout=%q stderr=%q after %s", code, stdout, stderr, time.Since(began))
	}
	events, lines, row := s.answered(t)
	if len(events) != 1 || len(lines) != 1 || row.Status != "waiting" {
		t.Fatalf("events=%d lines=%d row=%q, want the answer recorded and the row waiting", len(events), len(lines), row.Status)
	}
}

// R522: the 5 seconds after Enter bound a read that is still running when they
// pass: answer does not wait for it, exits 1 and has recorded the answer.
func TestCtlAnswerDeadlineCutsAStalledRead(t *testing.T) {
	screens := ctlDialogScreens(t, "claude")
	delete(screens, "yes.Enter")
	s := startCtlDialog(t, "claude", "yes", screens)
	realTmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	stalled := filepath.Join(dir, "stalled")
	shim := "#!/bin/sh\nfor a; do\n  if [ \"$a\" = capture-pane ] && grep -qx Enter '" + filepath.Join(s.dir, "keys") +
		"' 2>/dev/null; then\n    [ -e '" + stalled + "' ] || : >'" + stalled + "'\n    sleep 4\n    break\n  fi\ndone\n" +
		"exec '" + realTmux + "' \"$@\"\n"
	if err := testexec.WriteFile(filepath.Join(dir, "tmux"), []byte(shim), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	code, stdout, stderr := runWithEnv(t, s.env, "-ctl", "answer", "asking", answerYes)
	ended := time.Now()
	began, err := os.Stat(stalled)
	if err != nil {
		t.Fatalf("no read after Enter stalled: %v", err)
	}
	if elapsed := ended.Sub(began.ModTime()); code != ctlExitFailure || stdout != "" || elapsed > 7*time.Second {
		t.Fatalf("exit=%d stdout=%q stderr=%q %s after the stalled read began, want 1 within 5s", code, stdout, stderr, elapsed)
	}
	events, lines, row := s.answered(t)
	if len(events) != 1 || len(lines) != 1 || row.Status != "waiting" {
		t.Fatalf("events=%d lines=%d row=%q, want the answer recorded and the row waiting", len(events), len(lines), row.Status)
	}
}

// R522: a status a hook wrote between Enter and the dialog going is kept.
func TestCtlAnswerKeepsAHookStatusThatLandedFirst(t *testing.T) {
	screens := ctlDialogScreens(t, "claude")
	screens["yes.Enter"] = "held"
	s := startCtlDialog(t, "claude", "yes", screens)
	done := make(chan error, 1)
	go func() {
		for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if keys, err := os.ReadFile(filepath.Join(s.dir, "keys")); err == nil && strings.Contains(string(keys), "Enter") {
				break
			}
		}
		db, err := store.Open(s.settings.Paths)
		if err == nil {
			err = db.UpdateSessionStatus(context.Background(), store.StatusUpdateInput{
				SessionID: "id-asking", Status: "running", Source: "hook", At: time.Now().UnixMilli()})
			_ = db.Close()
		}
		if writeErr := os.WriteFile(filepath.Join(s.dir, "release"), nil, 0o600); err == nil {
			err = writeErr
		}
		done <- err
	}()
	code, _, stderr := runWithEnv(t, s.env, "-ctl", "answer", "asking", answerYes)
	if err := <-done; err != nil || code != 0 {
		t.Fatalf("exit=%d stderr=%q: %v", code, stderr, err)
	}
	if _, _, row := s.answered(t); row.Status != "running" || row.StatusSource != "hook" {
		t.Fatalf("row = %q from %q, want the hook's running", row.Status, row.StatusSource)
	}
}

// ctlAnswerWait seeds the dialog with a short probe cadence and the events of
// a session's past: "ctl.new" (with a message), "ctl.new-bare", "launch.ready"
// or "stop", in order.
func ctlAnswerWait(t *testing.T, screens map[string]string, past ...string) ctlDialogSession {
	t.Helper()
	t.Setenv("DECK_RECONCILE_MS", "100")
	s := startCtlDialog(t, "claude", "no", screens)
	if err := os.WriteFile(s.settings.Paths.ConfigFile, []byte("stale_after = 1\ncapture_min_interval = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.db(t, func(db *store.Store) error {
		for i, kind := range past {
			payload := ""
			if kind == "ctl.new" {
				payload = `{"bytes":2,"sha256":"000000000000"}`
			}
			kind = strings.TrimSuffix(kind, "-bare")
			if err := db.RecordSessionEventPayload(context.Background(), "id-asking", kind, "", payload, int64(i+1)); err != nil {
				return err
			}
		}
		return nil
	})
	return s
}

// R522: answer --wait waits as `-ctl wait` does, ending on the idle composer
// with no further turn, unless the first message of the session's creation
// is still to run: then only its turn ends the wait, and --timeout is exit 5.
func TestCtlAnswerWaitUsesTheFirstTurnRuleOnlyWhileTheMessageIsPending(t *testing.T) {
	for name, tc := range map[string]struct {
		past    []string
		timeout string
		code    int
		outcome string
	}{
		"the first turn has ended":    {past: []string{"ctl.new", "stop"}, timeout: "30s", outcome: "idle"},
		"No then a resume":            {past: []string{"ctl.new", "launch.ready"}, timeout: "30s", outcome: "idle"},
		"created with no message":     {past: []string{"ctl.new-bare"}, timeout: "30s", outcome: "idle"},
		"the first message still due": {past: []string{"launch.ready", "ctl.new"}, timeout: "4s", code: ctlExitTimeout, outcome: "timeout"},
	} {
		t.Run(name, func(t *testing.T) {
			s := ctlAnswerWait(t, ctlDialogScreens(t, "claude"), tc.past...)
			code, stdout, stderr := runWithEnv(t, s.env, "-ctl", "answer", "asking", "--wait", "--timeout", tc.timeout, "--json", answerYes)
			var got ctlAnswerView
			if err := json.Unmarshal([]byte(stdout), &got); err != nil {
				t.Fatalf("exit=%d stdout=%q stderr=%q: %v", code, stdout, stderr, err)
			}
			if code != tc.code || got.Outcome != tc.outcome || got.Option != answerYes || got.Session != "asking" || got.ID != "id-asking" {
				t.Fatalf("exit=%d document=%+v stderr=%q, want %d %s", code, got, stderr, tc.code, tc.outcome)
			}
		})
	}
}

// R522: after No the dialog answered does not end the wait, though its pane
// is still there for a moment with the row not yet reconciled: the wait ends
// when the pane does, with exit 7, and prints wait's line.
func TestCtlAnswerWaitAfterNoEndsWhenThePaneDoes(t *testing.T) {
	screens := ctlDialogScreens(t, "claude")
	screens["no.Enter"] = "closing"
	s := ctlAnswerWait(t, screens)
	code, stdout, stderr := runWithEnv(t, s.env, "-ctl", "answer", "asking", "--wait", "--timeout", "30s", answerNo)
	if code != ctlExitStopped || stdout != "asking: stopped\n" || !strings.Contains(stderr, "is stopped") {
		t.Fatalf("exit=%d stdout=%q stderr=%q, want 7", code, stdout, stderr)
	}
}

// R530: on agy's permission dialog whose header has gone from the pane, the
// trust dialog quoted above it is no folder-trust dialog: answer is exit 4 and
// sends no key. The header is its first line alone, or everything above the
// numbered options.
func TestCtlAnswerQuotedTrustWordingSendsNoKey(t *testing.T) {
	permission := ctlPromptCapture(t, "agy", "waiting-permission.txt")
	wording, _, found := strings.Cut(ctlPromptCapture(t, "agy", "waiting-trust.txt"), "  ↑/↓ Navigate")
	if !found {
		t.Fatal("the trust capture no longer holds its key hint")
	}
	for name, tc := range map[string]struct{ header, above string }{
		"line cut":   {"Requesting permission for:\n", "Run this command?"},
		"header cut": {"Requesting permission for:\n   touch zz.txt\n\nRun this command?\n", "> 1. Yes, run command"},
	} {
		t.Run(name, func(t *testing.T) {
			cut := strings.Replace(permission, tc.header, "", 1)
			quoted := strings.Replace(cut, tc.above, wording+tc.above, 1)
			if cut == permission || quoted == cut {
				t.Fatal("the permission capture no longer holds the lines this test edits")
			}
			s := startCtlDialog(t, "agy", "quoted", map[string]string{"quoted": strings.TrimRight(quoted, "\n ")})
			code, stdout, stderr := runWithEnv(t, s.env, "-ctl", "answer", "asking", answerYes)
			if keys := s.keys(t); code != 4 || stdout != "" || len(keys) != 0 {
				t.Fatalf("exit=%d stdout=%q stderr=%q keys=%v, want exit 4 and no key", code, stdout, stderr, keys)
			}
		})
	}
}
