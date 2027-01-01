package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
)

// codexPane is a recorder for the pane: the screen it shows, with what was
// typed on its composer's line, and an ordered log of every send and every
// pause, so the gap between the text and Enter is asserted from the order and
// the injected pause, never from wall time.
type codexPane struct {
	t      *testing.T
	screen string
	log    []string
	err    error
	typed  string
	// width is the pane's width, 0 when the pane does not say.
	width int
	// onTyped runs once, right after text reaches the composer.
	onTyped func()
	// onSend runs once, right before the first keys reach the pane.
	onSend func()
	mu     sync.Mutex
	inputClock
}

// codexEmptyComposer is Codex's composer line as a pane captured with its
// styles shows it: the placeholder is faint.
const codexEmptyComposer = "\x1b[1m›\x1b[0m \x1b[2mAsk Codex to do anything\x1b[0m"

// codexStyled gives a plain capture's composer line its styles.
func codexStyled(screen string) string {
	at := strings.LastIndex(screen, "› Ask Codex to do anything")
	if at < 0 {
		return screen
	}
	return screen[:at] + codexEmptyComposer + screen[at+len("› Ask Codex to do anything"):]
}

func (p *codexPane) Screen(context.Context, string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.typed == "" {
		return p.screen, nil
	}
	return strings.Replace(p.screen, codexEmptyComposer, "› "+p.typed, 1), nil
}

func (p *codexPane) Width() int { return p.width }

func (p *codexPane) SendPlan(_ context.Context, _ string, plan []string) error {
	p.mu.Lock()
	p.log = append(p.log, "send:"+strings.Join(plan, "|"))
	if p.err != nil {
		p.mu.Unlock()
		return p.err
	}
	if before := p.onSend; before != nil {
		p.onSend = nil
		before()
	}
	p.typed = typeKeys(p.typed, plan)
	hook := p.onTyped
	if p.typed == "" {
		hook = nil
	} else {
		p.onTyped = nil
	}
	p.mu.Unlock()
	if hook != nil {
		hook()
	}
	return nil
}

func (p *codexPane) pause(_ context.Context, d time.Duration) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.log = append(p.log, "pause:"+d.String())
	return nil
}

func codexFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "agent", "testdata", "probes", "codex", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return codexStyled(string(raw))
}

func newCodexRig(t *testing.T, screen string) (Service, *store.Store, *codexPane) {
	t.Helper()
	svc, db, _, _ := newAgentTestService(t, nil, "codex-rename")
	pane := &codexPane{t: t, screen: screen}
	svc.NamePane, svc.Pause = pane, pane.pause
	return svc, db, pane
}

func codexRow(t *testing.T, db *store.Store, id, status, nameSource string) store.Session {
	t.Helper()
	session, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: id, Name: "fix login " + id, CWD: t.TempDir(), Agent: "codex", CapturedPath: "/bin",
		Status: status, StatusSource: "probe", StatusAt: 1, CreatedAt: 1, NameSource: nameSource,
	})
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func eventReasons(t *testing.T, db *store.Store, id, kind string) []string {
	t.Helper()
	rows, err := db.DB().Query(`SELECT reason FROM events WHERE session_id = ? AND kind = ? ORDER BY seq`, id, kind)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var reason string
		if err := rows.Scan(&reason); err != nil {
			t.Fatal(err)
		}
		out = append(out, reason)
	}
	return out
}

func codexWant(id string) []string {
	return []string{"send:/rename fix login " + id, "pause:700ms", "send:Enter"}
}

// TestCodexRenameLaunchSendsAfterReady: a fresh user row is typed into only
// once the probe reports the composer ready; the text, the injected 700 ms
// pause and Enter go out in that order.
func TestCodexRenameLaunchSendsAfterReady(t *testing.T) {
	svc, db, pane := newCodexRig(t, codexFixture(t, "starting"))
	session := codexRow(t, db, "c1", "starting", "user")
	svc.applyLaunchName(context.Background(), session)
	if !reflect.DeepEqual(pane.log, codexWant("c1")) {
		t.Fatalf("log = %v, want %v", pane.log, codexWant("c1"))
	}
	if got := eventReasons(t, db, "c1", EventHarnessNameSent); !reflect.DeepEqual(got, []string{"fix login c1"}) {
		t.Errorf("marker = %v", got)
	}
	svc.applyLaunchName(context.Background(), session)
	if len(pane.log) != len(codexWant("c1")) {
		t.Errorf("the name was typed twice: %v", pane.log)
	}
}

// TestCodexRenameLaunchWaitsForReady: while the screen is not ready nothing is
// sent and nothing is recorded, so a later tick still applies the name. There
// is no startup sleep: readiness is the screen on this tick.
func TestCodexRenameLaunchWaitsForReady(t *testing.T) {
	svc, db, pane := newCodexRig(t, "")
	session := codexRow(t, db, "c2", "starting", "user")
	svc.applyLaunchName(context.Background(), session)
	if len(pane.log) != 0 || len(eventReasons(t, db, "c2", EventHarnessNameSent)) != 0 {
		t.Fatalf("typed into a blank screen: %v", pane.log)
	}
	pane.screen = codexFixture(t, "starting")
	svc.applyLaunchName(context.Background(), session)
	if !reflect.DeepEqual(pane.log, codexWant("c2")) {
		t.Errorf("log = %v, want %v", pane.log, codexWant("c2"))
	}
}

// TestCodexRenameNoSendWhileModalUp: an update or trust modal swallows the
// keys, so nothing is sent on the launch path or the push path. The update
// modal has the composer's place, whatever stands above it (R555).
func TestCodexRenameNoSendWhileModalUp(t *testing.T) {
	update := codexFixture(t, "starting") + "\n✨ Update available! 0.154.0 -> 0.156.1\n\n› 1. Update now\n  2. Skip\n  3. Skip until next version\n\n  Press enter to continue\n"
	trust := "Do you trust the contents of this directory?\n 1. Yes, continue\n 2. No, quit\n"
	for name, screen := range map[string]string{"update": update, "trust": trust} {
		t.Run(name, func(t *testing.T) {
			svc, db, pane := newCodexRig(t, screen)
			session := codexRow(t, db, "m-"+name, "starting", "user")
			svc.applyLaunchName(context.Background(), session)
			idle := codexRow(t, db, "mi-"+name, "idle", "user")
			result := svc.pushRename(context.Background(), idle)
			if len(pane.log) != 0 || result.Sent {
				t.Fatalf("sent into a modal: log %v, result %+v", pane.log, result)
			}
			if got := eventReasons(t, db, idle.ID, EventHarnessRenameRefused); len(got) != 1 || !strings.Contains(got[0], "dialog") {
				t.Errorf("refusals = %v", got)
			}
		})
	}
}

// TestCodexRenameFailureKeepsDecksName: a send of which nothing reached the
// pane is not counted and records no failure: the name stays due, a later tick
// tries again, and the row keeps its name.
func TestCodexRenameFailureKeepsDecksName(t *testing.T) {
	svc, db, pane := newCodexRig(t, codexFixture(t, "starting"))
	pane.err = errors.New("tmux gone")
	session := codexRow(t, db, "c3", "starting", "user")
	svc.applyLaunchName(context.Background(), session)
	session = mustGet(t, db, "c3")
	if session.PushDueName != "fix login c3" || session.PushSends != 0 || session.PendingHarnessName != "" {
		t.Fatalf("due = %q after %d sends, pending %q", session.PushDueName, session.PushSends, session.PendingHarnessName)
	}
	svc.applyLaunchName(context.Background(), session)
	if got := eventReasons(t, db, "c3", EventHarnessRenameFailed); len(got) != 0 {
		t.Errorf("failed events = %v", got)
	}
	if len(pane.log) != 2 {
		t.Errorf("not tried again after a failed send: %v", pane.log)
	}
	if got, _ := db.GetSession(context.Background(), "c3"); got.Name != "fix login c3" || got.NameSource != "user" {
		t.Errorf("row = %q/%q", got.Name, got.NameSource)
	}
}

// TestCodexRenameLaunchSkipsRowsItDoesNotOwn: a derived row, a row past its
// first prompt and a running turn are never typed into by the launch path.
func TestCodexRenameLaunchSkipsRowsItDoesNotOwn(t *testing.T) {
	svc, db, pane := newCodexRig(t, codexFixture(t, "starting"))
	for id, row := range map[string]store.Session{
		"d": codexRow(t, db, "d", "starting", "derived"),
		"i": codexRow(t, db, "i", "idle", "user"),
	} {
		svc.applyLaunchName(context.Background(), row)
		if len(pane.log) != 0 {
			t.Fatalf("%s: sent %v", id, pane.log)
		}
	}
	running := codexRow(t, db, "r", "running", "user")
	pane.screen = codexFixture(t, "running")
	if result := svc.pushRename(context.Background(), running); result.Sent || len(pane.log) != 0 {
		t.Errorf("pushed into a working turn: %+v %v", result, pane.log)
	}
}

// TestCodexRenamePushWhenIdle: a rename of a live user row pushes the same
// paced plan.
func TestCodexRenamePushWhenIdle(t *testing.T) {
	svc, db, pane := newCodexRig(t, codexFixture(t, "idle"))
	session := codexRow(t, db, "p1", "idle", "user")
	if result := svc.pushRename(context.Background(), session); !result.Sent {
		t.Fatalf("not sent: %+v", result)
	}
	if !reflect.DeepEqual(pane.log, codexWant("p1")) {
		t.Errorf("log = %v, want %v", pane.log, codexWant("p1"))
	}
	if _, ok := svc.Agents.Lookup("codex"); !ok || !agent.IsPromptGate(agent.NewCodex()) {
		t.Fatal("codex is not a prompt gate")
	}
}

// TestCodexRenameLaunchTickInsideTheGapDoesNotRetype: the reconcile tick keeps
// running while the 700 ms gap between the text and Enter is held, and a tick
// inside the gap must not type the name into the same input line again (the
// pane would receive "/rename x/rename x" and one Enter).
func TestCodexRenameLaunchTickInsideTheGapDoesNotRetype(t *testing.T) {
	svc, db, pane := newCodexRig(t, codexFixture(t, "starting"))
	session := codexRow(t, db, "c5", "starting", "user")
	svc.Pause = func(ctx context.Context, d time.Duration) error {
		svc.applyLaunchName(ctx, session) // the next tick, mid-gap
		return pane.pause(ctx, d)
	}
	svc.applyLaunchName(context.Background(), session)
	if !reflect.DeepEqual(pane.log, codexWant("c5")) {
		t.Fatalf("log = %v, want the name typed once: %v", pane.log, codexWant("c5"))
	}
}

// TestCodexRenamePushGateRefusesNonLiveStatuses is R252 for Codex: an ordinary
// rename push is sent only for idle or running rows. Starting, waiting and
// error are refused with an event and a visible reason, even when the screen
// would pass the readiness probe; only the startup naming path (R257) takes a
// starting row.
func TestCodexRenamePushGateRefusesNonLiveStatuses(t *testing.T) {
	for _, status := range []string{"starting", "waiting", "error"} {
		for _, screen := range []string{"starting", "idle"} {
			t.Run(status+"/"+screen, func(t *testing.T) {
				svc, db, pane := newCodexRig(t, codexFixture(t, screen))
				session := codexRow(t, db, "g-"+status+screen, status, "user")
				result := svc.pushRename(context.Background(), session)
				if result.Sent || len(pane.log) != 0 {
					t.Fatalf("pushed into a %s row: %+v %v", status, result, pane.log)
				}
				if !strings.Contains(result.Note, "status is "+status) {
					t.Errorf("note %q does not name the status", result.Note)
				}
				got := eventReasons(t, db, session.ID, EventHarnessRenameRefused)
				if len(got) != 1 || !strings.Contains(got[0], "status is "+status) {
					t.Errorf("refusals = %v", got)
				}
			})
		}
	}
}

// TestCodexRenameStartupNamingStillTakesStartingRow keeps the two paths
// apart: the same starting row that an ordinary push refuses is typed into by
// the readiness-gated startup naming, and a RenameAndPush of a starting row
// types nothing.
func TestCodexRenameStartupNamingStillTakesStartingRow(t *testing.T) {
	svc, db, pane := newCodexRig(t, codexFixture(t, "starting"))
	session := codexRow(t, db, "s1", "starting", "user")
	if _, result, err := svc.RenameAndPush(context.Background(), session.ID, "renamed"); err != nil || result.Sent || len(pane.log) != 0 {
		t.Fatalf("ordinary rename push into a starting row: %+v %v err=%v", result, pane.log, err)
	}
	renamed, _ := db.GetSession(context.Background(), session.ID)
	svc.applyLaunchName(context.Background(), renamed)
	want := []string{"send:/rename renamed", "pause:700ms", "send:Enter"}
	if !reflect.DeepEqual(pane.log, want) {
		t.Fatalf("startup naming log = %v, want %v", pane.log, want)
	}
}
