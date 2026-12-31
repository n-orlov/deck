package tmux

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

// tmux 3.8 prints an empty #{pane_pid} for a retained dead pane (dead=1,
// pid empty, status 3); it is accepted for a dead pane, and only for one.

func TestParsePaneFactsAcceptsNoPIDOnlyForADeadPane(t *testing.T) {
	pane, err := parsePaneFacts("deck_a", "%1||1|3||80|24|1700000000")
	if err != nil {
		t.Fatalf("parsePaneFacts of a dead pane with no pid: %v", err)
	}
	if !pane.Dead || pane.PID != 0 || pane.DeadStatus == nil || *pane.DeadStatus != 3 {
		t.Fatalf("parsePaneFacts = %+v, want a dead pane with exit status 3 and no pid", pane)
	}
	for _, line := range []string{
		"%1||0|||80|24|1700000000",   // live, no pid
		"%1|x|1|3||80|24|1700000000", // dead, not a number
	} {
		if pane, err := parsePaneFacts("deck_a", line); err == nil {
			t.Errorf("parsePaneFacts(%q) = %+v, want an error", line, pane)
		}
	}
}

func TestListKeepsEverySessionBesideADeadPaneWithNoPID(t *testing.T) {
	client := fakeTmuxClient(t, `printf '%s\n' 'deck_dead|%1||1|3||80|24|1' 'deck_live|%2|4242|0|||80|24|1'`)
	sessions, err := client.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(sessions) != 2 || !sessions[0].Panes[0].Dead || sessions[1].Panes[0].PID != 4242 {
		t.Fatalf("List = %+v, want the dead session and the live one", sessions)
	}
}

// identityTmux is a stand-in tmux whose display-message prints the identity
// line last written by setIdentity; every other command is recorded.
func identityTmux(t *testing.T) (client Client, setIdentity func(line string)) {
	t.Helper()
	client = fakeTmuxClient(t, `for arg in "$@"; do
	case "$arg" in
	display-message) cat "$0.identity"; exit 0 ;;
	esac
done
printf '%s\n' "$*" >> "$0.sent"`)
	return client, func(line string) {
		if err := os.WriteFile(client.Binary+".identity", []byte(line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDispatchIdentityAcceptsNoPIDOnlyForADeadPane(t *testing.T) {
	client, setIdentity := identityTmux(t)
	ctx := context.Background()

	setIdentity("/tmp/sock|100|%1||deck_a|1")
	identity, dead, err := client.resolveIdentity(ctx, "%1")
	if err != nil || !dead || identity.PanePID != 0 {
		t.Fatalf("resolveIdentity of a dead pane with no pid = %+v, dead %v, err %v", identity, dead, err)
	}
	if _, err := NewDispatcher(ctx, client, "%1"); !errors.Is(err, ErrPaneDead) {
		t.Fatalf("NewDispatcher on a dead pane with no pid: err = %v, want ErrPaneDead", err)
	}

	setIdentity("/tmp/sock|100|%1||deck_a|0")
	_, err = client.CaptureIdentity(ctx, "%1")
	if err == nil || errors.Is(err, ErrPaneDead) || !strings.Contains(err.Error(), "pane_pid") {
		t.Fatalf("CaptureIdentity of a live pane with no pid: err = %v, want a pane_pid parse error", err)
	}
}

func TestDispatcherRefusesAPaneThatDiedAndLostItsPID(t *testing.T) {
	client, setIdentity := identityTmux(t)
	ctx := context.Background()

	setIdentity("/tmp/sock|100|%1|4242|deck_a|0")
	dispatcher, err := NewDispatcher(ctx, client, "%1")
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}
	setIdentity("/tmp/sock|100|%1||deck_a|1")
	if err := dispatcher.Send(ctx, "send-keys", "Enter"); !errors.Is(err, ErrPaneDead) {
		t.Fatalf("Send to a dead pane with no pid: err = %v, want ErrPaneDead", err)
	}
	if sent, err := os.ReadFile(client.Binary + ".sent"); err == nil {
		t.Fatalf("a refused dispatch ran: %q", sent)
	}
}
