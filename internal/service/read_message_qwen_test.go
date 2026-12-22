package service

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

const qwenReadID = "3f8b1c2a-9d4e-4f6a-8b7c-1a2b3c4d5e6f"

// writeQwenReply saves a one-reply transcript of qwenReadID under root for the
// working directory /work/my_app.v2.
func writeQwenReply(t *testing.T, root, reply string) {
	t.Helper()
	dir := filepath.Join(root, "projects", "-work-my-app-v2", "chats")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"assistant","message":{"role":"model","parts":[{"text":"` + reply + `"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, qwenReadID+".jsonl"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The transcript root is QWEN_RUNTIME_DIR, else QWEN_HOME, else ~/.qwen, each
// taken from the session's env, then config [env], then the session's tmux
// server.
func TestLastAssistantMessageFindsQwensRootThroughTheSessionsLayers(t *testing.T) {
	socket := "priv_qwen_read_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if out, err := exec.Command("tmux", "-L", socket, "-f", "/dev/null", "new-session", "-d", "-s", "holder", "sleep 60").CombinedOutput(); err != nil {
		t.Fatalf("start a private tmux server: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	server := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("tmux", append([]string{"-L", socket, "set-environment", "-g"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("set-environment %v: %v: %s", args, err, out)
		}
	}
	home := t.TempDir()
	server("HOME", home)
	server("-u", "QWEN_HOME")
	server("-u", "QWEN_RUNTIME_DIR")

	registry := agent.NewRegistry()
	registry.Register(agent.NewQwen())
	svc := Service{Agents: registry, TMux: tmux.Client{Socket: socket}}
	session := store.Session{Agent: "qwen", CWD: "/work/my_app.v2", ConversationID: qwenReadID}
	read := func(want string) {
		t.Helper()
		got, err := svc.LastAssistantMessage(context.Background(), session)
		if err != nil || got != want {
			t.Fatalf("LastAssistantMessage = (%q, %v), want %q", got, err, want)
		}
	}

	if _, err := svc.LastAssistantMessage(context.Background(), session); !errors.Is(err, agent.ErrNoTranscript) {
		t.Fatalf("no transcript: error = %v, want ErrNoTranscript", err)
	}
	writeQwenReply(t, filepath.Join(home, ".qwen"), "under home")
	read("under home")

	serverHome, configHome, sessionHome, runtimeDir := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	writeQwenReply(t, serverHome, "server QWEN_HOME")
	writeQwenReply(t, configHome, "config QWEN_HOME")
	writeQwenReply(t, sessionHome, "session QWEN_HOME")
	writeQwenReply(t, runtimeDir, "runtime dir")

	server("QWEN_HOME", serverHome)
	read("server QWEN_HOME")
	svc.ConfigEnv = map[string]string{"QWEN_HOME": configHome}
	read("config QWEN_HOME")
	session.Env = map[string]string{"QWEN_HOME": sessionHome}
	read("session QWEN_HOME")
	server("QWEN_RUNTIME_DIR", runtimeDir)
	read("runtime dir")
}
