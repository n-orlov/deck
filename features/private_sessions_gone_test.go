package features

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestWaitForPrivateSessionsGone pins the batch form of "the private tmux
// session ... does not exist" against a real tmux server on a private socket:
// it passes only once every named session is absent, and a session whose name
// merely shares a prefix with a named one does not count.
func TestWaitForPrivateSessionsGone(t *testing.T) {
	socket := fmt.Sprintf("deck_test_gone_%d", time.Now().UnixNano())
	tmux := func(args ...string) {
		t.Helper()
		if output, err := exec.Command("tmux", append([]string{"-L", socket}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("tmux %s: %v: %s", strings.Join(args, " "), err, output)
		}
	}
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	ctx := context.Background()

	if err := waitForPrivateSessionsGone(ctx, socket, time.Second, "a", "b"); err != nil {
		t.Fatalf("no server running: %v", err)
	}

	tmux("new-session", "-d", "-s", "bystander", "sleep 60")
	tmux("new-session", "-d", "-s", "a-longer", "sleep 60")
	if err := waitForPrivateSessionsGone(ctx, socket, time.Second, "a", "b"); err != nil {
		t.Fatalf("only unrelated sessions exist: %v", err)
	}

	tmux("new-session", "-d", "-s", "b", "sleep 60")
	err := waitForPrivateSessionsGone(ctx, socket, 100*time.Millisecond, "a", "b")
	if err == nil || !strings.Contains(err.Error(), `"b"`) {
		t.Fatalf("session b exists: err = %v, want one naming b", err)
	}

	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = exec.Command("tmux", "-L", socket, "kill-session", "-t", "b").Run()
	}()
	if err := waitForPrivateSessionsGone(ctx, socket, 3*time.Second, "a", "b"); err != nil {
		t.Fatalf("b killed while waiting: %v", err)
	}
}
