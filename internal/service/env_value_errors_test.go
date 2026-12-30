package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
)

// failingTmux is a tmux that refuses one subcommand, quoting its arguments
// back, and hands every other command to the real tmux.
func failingTmux(t *testing.T, subcommand string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tmux")
	body := "#!/bin/sh\nif [ \"$3\" = " + subcommand + " ]; then echo \"refused here: $*\" >&2; exit 1; fi\nexec tmux \"$@\"\n"
	if err := testexec.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func requireNoEnvValue(t *testing.T, subcommand, marker string, err error, reason, logPath string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), " "+subcommand+": refused here: ") {
		t.Fatalf("error = %v, want the %s subcommand and tmux's message", err, subcommand)
	}
	log, readErr := os.ReadFile(logPath)
	if readErr != nil {
		t.Fatal(readErr)
	}
	for place, text := range map[string]string{"error": err.Error(), "status reason": reason, "log": string(log)} {
		if strings.Contains(text, marker) {
			t.Errorf("the %s holds the env value: %q", place, text)
		}
	}
}

// R547: a launch whose new-session fails records no env value: not the
// user's, and none of the ones deck sets itself, in the whole of the error and
// of the status reason.
func TestAFailedNewSessionRecordsNoEnvValue(t *testing.T) {
	const marker = "launch-env-marker"
	create := func(agentName string) func(*testing.T, Service, *store.Store, string) (store.Session, error) {
		return func(t *testing.T, service Service, _ *store.Store, cwd string) (store.Session, error) {
			service.TMux.Binary = failingTmux(t, "new-session")
			if agentName == "shell" {
				return service.CreateShell(context.Background(), ShellCreateInput{
					Name: "leaky", CWD: cwd, Env: map[string]string{"FROM_SESSION": marker}})
			}
			return service.CreateAgent(context.Background(), AgentCreateInput{
				Name: "leaky", CWD: cwd, Agent: agentName, PermissionProfile: "edits", Env: map[string]string{"FROM_SESSION": marker}})
		}
	}
	for _, tc := range []struct {
		name, kind string
		launch     func(*testing.T, Service, *store.Store, string) (store.Session, error)
	}{
		{"shell", LaunchKindCreate, create("shell")},
		{"agent", LaunchKindCreate, create("claude")},
		{"resume", LaunchKindResume, func(t *testing.T, service Service, db *store.Store, cwd string) (store.Session, error) {
			session, err := db.CreateSession(context.Background(), store.CreateSessionInput{
				ID: "leaky-row", Name: "leaky", CWD: cwd, Agent: "claude", ConversationID: "leaky-conversation",
				PermissionProfile: "edits", CapturedPath: os.Getenv("PATH"), Env: map[string]string{"FROM_SESSION": marker},
				Status: "stopped", StatusSource: "user", StatusAt: 1, CreatedAt: 1,
			})
			if err != nil {
				t.Fatal(err)
			}
			service.TMux.Binary = failingTmux(t, "new-session")
			session, _, err = service.Resume(context.Background(), session.ID)
			return session, err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubExecutableOnPath(t, "claude")
			service, db, logger, _ := newAgentTestService(t, map[string]string{"FROM_CONFIG": marker + "-config"}, "env-error-"+tc.name)
			service.Shell = "/bin/sh"
			session, err := tc.launch(t, service, db, t.TempDir())
			row, getErr := db.GetSession(context.Background(), session.ID)
			if getErr != nil {
				t.Fatal(getErr)
			}
			if row.Status != "error" {
				t.Fatalf("status = %q, want error", row.Status)
			}
			requireNoEnvValue(t, "new-session", marker, err, row.StatusReason, logger.Path())
			for key, value := range service.sessionContextEnv(row, tc.kind) {
				for place, text := range map[string]string{"error": err.Error(), "status reason": row.StatusReason} {
					if !strings.Contains(text, " "+key+"=") {
						t.Errorf("the %s does not hold tmux's message with %s: %q", place, key, text)
					}
					if value != "" && strings.Contains(text, value) {
						t.Errorf("the %s holds the value %q of %s: %q", place, value, key, text)
					}
				}
			}
		})
	}
}

// R547: an env edit whose set-environment fails records no env value, also
// when the value repeats the session's name.
func TestAFailedSetEnvironmentRecordsNoEnvValue(t *testing.T) {
	const marker = "edit-env-marker"
	service, db, logger, _ := newAgentTestService(t, nil, "env-error-set")
	service.Shell = "/bin/sh"
	session, err := service.CreateShell(context.Background(), ShellCreateInput{Name: marker, CWD: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	service.TMux.Binary = failingTmux(t, "set-environment")
	_, err = service.SetSessionEnv(context.Background(), session.ID, "EDITED", marker)
	row, getErr := db.GetSession(context.Background(), session.ID)
	if getErr != nil {
		t.Fatal(getErr)
	}
	requireNoEnvValue(t, "set-environment", marker, err, row.StatusReason, logger.Path())
}
