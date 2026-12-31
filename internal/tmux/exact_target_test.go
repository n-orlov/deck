// exact_target_test.go pins R570 (GH #246): the functions that name a session
// by deck_<slug> reach that session and never one whose name only starts so.
package tmux

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

// exactTargetFixture is a private server holding one session, deck_work-2.
func exactTargetFixture(t *testing.T) Client {
	t.Helper()
	socket := fmt.Sprintf("priv-exact-target-%d-%d", os.Getpid(), time.Now().UnixNano())
	client := Client{Socket: socket, Timeout: 10 * time.Second}
	t.Cleanup(func() { _ = client.command(context.Background(), "kill-server").Run() })
	if _, err := client.Create(context.Background(), Launch{Slug: "work-2", CWD: t.TempDir(), Command: []string{"/bin/sh", "-c", "sleep 300"}}); err != nil {
		t.Fatal(err)
	}
	return client
}

// attachOnPTY runs the attach command of slug on a terminal of its own, as a
// client that finds its session would otherwise stop at "not a terminal". It
// returns once the client has exited or the server lists it as attached.
func attachOnPTY(t *testing.T, client Client, slug string) (attached bool, output string, exit error) {
	t.Helper()
	cmd, err := client.AttachCommand(context.Background(), slug)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Env = append(cmd.Env, "TERM=xterm-256color")
	terminal, err := pty.Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = terminal.Close() }()
	var screen bytes.Buffer
	copied := make(chan struct{})
	go func() { _, _ = io.Copy(&screen, terminal); close(copied) }()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case exit = <-done:
			<-copied
			return attached, screen.String(), exit
		case <-deadline:
			_ = cmd.Process.Kill()
			t.Fatalf("attach %q neither exited nor attached", slug)
		case <-time.After(20 * time.Millisecond):
		}
		if attached {
			continue
		}
		clients, err := client.run(context.Background(), "list-clients", "-F", "#{session_name}")
		if err == nil && strings.TrimSpace(string(clients)) != "" {
			attached = true
			if _, err := client.run(context.Background(), "detach-client", "-s", "="+strings.TrimSpace(string(clients))); err != nil {
				t.Fatalf("detach: %v", err)
			}
		}
	}
}

func sessionEnvironment(t *testing.T, client Client, name string) string {
	t.Helper()
	output, err := client.run(context.Background(), "show-environment", "-t", "="+name)
	if err != nil {
		t.Fatalf("show-environment %s: %v", name, err)
	}
	return string(output)
}

func TestSessionTargetsNeverReachALongerName(t *testing.T) {
	client := exactTargetFixture(t)
	ctx := context.Background()

	if exists, err := client.Exists(ctx, "work"); err != nil || exists {
		t.Errorf("Exists(work) = %v, %v; want false, nil", exists, err)
	}
	if live, err := client.HasLivePane(ctx, "work"); err != nil || live {
		t.Errorf("HasLivePane(work) = %v, %v; want false, nil", live, err)
	}
	if err := client.SetEnvironment(ctx, "work", "DECK_EXACT", "leak"); err == nil || !IsTargetAbsent(err) {
		t.Errorf("SetEnvironment(work) = %v, want an absent target", err)
	}
	if environment := sessionEnvironment(t, client, "deck_work-2"); strings.Contains(environment, "DECK_EXACT") {
		t.Errorf("SetEnvironment(work) wrote into deck_work-2:\n%s", environment)
	}
	if attached, output, err := attachOnPTY(t, client, "work"); attached || err == nil || !strings.Contains(output, "can't find session") {
		t.Errorf("attach work: attached = %v, exit = %v, output = %q; want it to fail to find the session", attached, err, output)
	}
	if err := client.Kill(ctx, "work"); err != nil {
		t.Errorf("Kill(work) = %v, want nil", err)
	}
	if _, err := client.run(ctx, "has-session", "-t", "=deck_work-2"); err != nil {
		t.Errorf("Kill(work) did not leave deck_work-2 alive: %v", err)
	}
}

func TestSessionTargetsReachTheSessionOfThatName(t *testing.T) {
	client := exactTargetFixture(t)
	ctx := context.Background()

	if exists, err := client.Exists(ctx, "work-2"); err != nil || !exists {
		t.Errorf("Exists(work-2) = %v, %v; want true, nil", exists, err)
	}
	if live, err := client.HasLivePane(ctx, "work-2"); err != nil || !live {
		t.Errorf("HasLivePane(work-2) = %v, %v; want true, nil", live, err)
	}
	if err := client.SetEnvironment(ctx, "work-2", "DECK_EXACT", "own"); err != nil {
		t.Errorf("SetEnvironment(work-2) = %v", err)
	}
	if environment := sessionEnvironment(t, client, "deck_work-2"); !strings.Contains(environment, "DECK_EXACT=own\n") {
		t.Errorf("SetEnvironment(work-2) did not write:\n%s", environment)
	}
	if attached, output, err := attachOnPTY(t, client, "work-2"); !attached || err != nil {
		t.Errorf("attach work-2: attached = %v, exit = %v, output = %q", attached, err, output)
	}
	if err := client.Kill(ctx, "work-2"); err != nil {
		t.Errorf("Kill(work-2) = %v", err)
	}
	if exists, err := client.Exists(ctx, "work-2"); err != nil || exists {
		t.Errorf("Exists(work-2) after Kill = %v, %v; want false, nil", exists, err)
	}
}
