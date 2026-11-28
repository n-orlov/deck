package main

import (
	"context"
	"errors"
	"os"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

func init() {
	registerCtlVerb(ctlVerb{
		name:    "read",
		summary: "print a session's last assistant message from its agent's transcript",
		usage: `usage: deck [<profile>] -ctl read <session> [--json]
Prints the last assistant message of the session's conversation, taken from the
agent's own transcript through its adapter (claude so far). A session whose
transcript cannot be located, or holds no assistant message yet, is exit 1 with
the reason, never an empty success. --json prints one JSON object
{"session","source":"transcript","text"}.
  exit 3  no such session
  exit 1  no transcript, no assistant message yet, or an agent whose adapter
          cannot read a transcript`,
		run: runCtlRead,
	})
}

// ctlReadView is the document `read --json` prints.
type ctlReadView struct {
	Session string `json:"session"`
	Source  string `json:"source"`
	Text    string `json:"text"`
}

func runCtlRead(inv ctlInvocation) int {
	asJSON, positional, ok := ctlParseArgs(inv)
	if !ok {
		return ctlExitUsage
	}
	if len(positional) != 1 {
		return ctlFail(inv, ctlExitUsage, "read takes exactly one session (a name or #<id>), got %d arguments", len(positional))
	}
	settings, session, code := findCtlReadSession(inv, positional[0])
	if code != 0 {
		return code
	}
	text, err := readCtlTranscript(settings, session)
	if err != nil {
		return ctlFail(inv, ctlExitFailure, "session %q: %s", session.Name, ctlReadReason(err))
	}
	return printCtlRead(inv, session, text, asJSON)
}

// findCtlReadSession loads the profile's settings and resolves ref to a
// session; a code other than 0 says it was already reported.
func findCtlReadSession(inv ctlInvocation, ref string) (config.Settings, store.Session, int) {
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, inv.profile)
	if err != nil {
		return settings, store.Session{}, ctlFail(inv, ctlExitFailure, "configuration: %v", err)
	}
	db, code := openCtlStore(inv)
	if db == nil {
		return settings, store.Session{}, code
	}
	defer func() { _ = db.Close() }()
	session, found, err := findCtlSession(context.Background(), db, ref)
	if err != nil {
		return settings, session, ctlFail(inv, ctlExitFailure, "%v", err)
	}
	if !found {
		return settings, session, ctlFail(inv, ctlExitNotFound, "no session %q", ref)
	}
	return settings, session, 0
}

// printCtlRead writes the message, or its JSON document.
func printCtlRead(inv ctlInvocation, session store.Session, text string, asJSON bool) int {
	if !asJSON {
		sayln(inv.stdout, text)
		return 0
	}
	if err := writeCtlJSON(inv.stdout, ctlReadView{Session: session.Name, Source: "transcript", Text: text}); err != nil {
		return ctlFail(inv, ctlExitFailure, "%v", err)
	}
	return 0
}

// readCtlTranscript reads the session's last assistant message through the
// service, which touches no row, event or log.
func readCtlTranscript(settings config.Settings, session store.Session) (string, error) {
	reads := service.Service{
		TMux:      tmux.Client{Socket: settings.Socket, Mouse: settings.TmuxMouse},
		ConfigEnv: settings.Env,
		Agents:    newAgentRegistry(),
	}
	return reads.LastAssistantMessage(context.Background(), session)
}

// ctlReadReason words why a read gave nothing.
func ctlReadReason(err error) string {
	switch {
	case errors.Is(err, agent.ErrNoTranscript):
		return "no transcript could be found for its conversation"
	case errors.Is(err, agent.ErrNoAssistantMessage):
		return "its transcript holds no assistant message yet"
	}
	return err.Error()
}
