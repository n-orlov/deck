package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

// R547: a launch whose new-session fails records no env value.
func TestAFailedNewSessionRecordsNoEnvValue(t *testing.T) {
	const marker = "launch-env-marker"
	service, db, logger, _ := newAgentTestService(t, map[string]string{"FROM_CONFIG": marker + "-config"}, "env-error-create")
	service.Shell = "/bin/sh"
	service.TMux.Binary = failingTmux(t, "new-session")
	session, err := service.CreateShell(context.Background(), ShellCreateInput{
		Name: "leaky", CWD: t.TempDir(), Env: map[string]string{"FROM_SESSION": marker},
	})
	row, getErr := db.GetSession(context.Background(), session.ID)
	if getErr != nil {
		t.Fatal(getErr)
	}
	if row.Status != "error" || !strings.Contains(row.StatusReason, "new-session") {
		t.Fatalf("row = %q %q, want an error that names new-session", row.Status, row.StatusReason)
	}
	requireNoEnvValue(t, "new-session", marker, err, row.StatusReason, logger.Path())
	// The values deck sets itself are quoted back too, and masked too.
	_, said, _ := strings.Cut(row.StatusReason, " new-session: ")
	for key, value := range map[string]string{"DECK_SESSION_ID": row.ID, "DECK_SESSION_NAME": row.Name, "DECK_SESSION_CWD": row.CWD} {
		if !strings.Contains(said, key+"=") || strings.Contains(said, value) {
			t.Errorf("tmux's message in the status reason = %q, want %s without its value", said, key)
		}
	}
}

// R547: an env edit whose set-environment fails records no env value.
func TestAFailedSetEnvironmentRecordsNoEnvValue(t *testing.T) {
	const marker = "edit-env-marker"
	service, db, logger, _ := newAgentTestService(t, nil, "env-error-set")
	service.Shell = "/bin/sh"
	session, err := service.CreateShell(context.Background(), ShellCreateInput{Name: "edited", CWD: t.TempDir()})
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
