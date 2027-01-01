package main

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
)

// breakEvents makes every later read and write of the event log fail.
func breakEvents(t *testing.T) {
	t.Helper()
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "default")
	if err != nil {
		t.Error(err)
		return
	}
	db, err := sql.Open("sqlite", settings.Paths.StateDB)
	if err != nil {
		t.Error(err)
		return
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec("ALTER TABLE events RENAME TO events_gone"); err != nil {
		t.Error(err)
	}
}

// R559: what the skill says of a send with no JSON object. When deck itself
// fails after the message was typed, exit 1 comes with an empty stdout, and
// stderr says that the message was sent.
func TestSendThatFailsAfterTypingIsExit1WithNoObject(t *testing.T) {
	for name, fail := range map[string]func(t *testing.T){
		"audit record": func(t *testing.T) { ctlSendBeforeRecord = func() { breakEvents(t) } },
		"wait for the turn": func(t *testing.T) {
			broken := false
			ctlTurnLooked = func(*service.PaneSample) {
				if !broken {
					broken = true
					breakEvents(t)
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newTurnRig(t, "claude", "idle", sendEmpty)
			fail(t)
			code := r.send("--json", "--timeout", "30s")
			if code != 1 || r.stdout.Len() > 0 || !strings.Contains(r.stderr.String(), "was sent") {
				t.Errorf("exit %d stdout %q stderr %q, want 1, nothing and a line that says the message was sent", code, r.stdout.String(), r.stderr.String())
			}
		})
	}
}
