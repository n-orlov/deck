package service

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/testexec"
)

// waitArgvDump returns the arguments the stub claude was started with, one per
// line of its dump, and removes the dump for the next start.
func waitArgvDump(t *testing.T, dump string) []string {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		content, err := os.ReadFile(dump)
		if err == nil {
			if err := os.Remove(dump); err != nil {
				t.Fatal(err)
			}
			return strings.Split(strings.TrimSuffix(string(content), "\n"), "\n")
		}
		if time.Now().After(deadline) {
			t.Fatalf("the stub claude never reported its arguments: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// R553: `r` on a stopped row whose working directory holds a ".", a "_" or a
// space finds the transcript in the folder Claude keeps it in, and resumes the
// conversation.
func TestResumeStoppedRowFindsTranscriptOfPunctuatedCWD(t *testing.T) {
	for i, name := range []string{"my.app", "my_app", "my app"} {
		t.Run(name, func(t *testing.T) {
			home := isolateAgentHome(t)
			cwd := filepath.Join(t.TempDir(), name)
			if err := os.Mkdir(cwd, 0o700); err != nil {
				t.Fatal(err)
			}
			binDir := t.TempDir()
			dump := filepath.Join(t.TempDir(), "argv")
			stub := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + dump + ".tmp'\nmv '" + dump + ".tmp' '" + dump + "'\nexec sleep 60\n"
			if err := testexec.WriteFile(filepath.Join(binDir, "claude"), []byte(stub), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			service, db, _, _ := newAgentTestService(t, nil, []string{"folder-dot", "folder-underscore", "folder-space"}[i])
			ctx := context.Background()

			created, err := service.CreateAgent(ctx, AgentCreateInput{Name: "folder", CWD: cwd, Agent: "claude", PermissionProfile: "safe"})
			if err != nil {
				t.Fatalf("create agent: %v", err)
			}
			waitArgvDump(t, dump)
			if err := service.TMux.Kill(ctx, created.Slug); err != nil {
				t.Fatalf("kill: %v", err)
			}
			stopSession(t, db, created.ID)
			if err := db.MarkConversationUsed(ctx, created.ID, created.ConversationID); err != nil {
				t.Fatal(err)
			}
			folder := regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(cwd, "-")
			dir := filepath.Join(home, ".claude", "projects", folder)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, created.ConversationID+".jsonl"), []byte("{}\n"), 0o600); err != nil {
				t.Fatal(err)
			}

			_, outcome, err := service.Resume(ctx, created.ID)
			if err != nil || outcome != ResumeStarted {
				t.Fatalf("resume = (%v, %v), want ResumeStarted and no error", outcome, err)
			}
			argv := waitArgvDump(t, dump)
			if !slices.Contains(argv, "--resume") || !slices.Contains(argv, created.ConversationID) || slices.Contains(argv, "--session-id") {
				t.Fatalf("argv = %q, want --resume %s", argv, created.ConversationID)
			}
		})
	}
}
