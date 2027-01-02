package main

import (
	"context"
	"errors"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

func init() {
	registerCtlVerb(ctlVerb{
		name:    "prompt",
		summary: "print the dialog a session's pane shows (--json)",
		usage: `usage: deck [<profile>] -ctl prompt <session> [--json]
Prints the visible screen of the session's pane, as read --pane does, when the
pane shows a dialog: the pane probe reads it as waiting. It works for every
agent kind. prompt reads only: it presses no key and writes nothing.
--json prints one JSON object with the keys session, id, reason, text, options
and selected. For a folder-trust dialog of claude (the "Trust this ...?"
wording) or agy, options holds the option labels in screen order and selected
the label under the cursor; for any other dialog they are [] and "".
  exit 0  the pane shows a dialog
  exit 4  it shows none, or the session has no live pane
  exit 3  no such session
  exit 2  a missing or extra <session>, or an unknown option
  exit 1  the pane could not be read` + ctlAddressUsage,
		run: runCtlPrompt,
	})
}

// ctlPromptView is the document `prompt --json` prints.
type ctlPromptView struct {
	Session  string   `json:"session"`
	ID       string   `json:"id"`
	Reason   string   `json:"reason"`
	Text     string   `json:"text"`
	Options  []string `json:"options"`
	Selected string   `json:"selected"`
}

func runCtlPrompt(inv ctlInvocation) int {
	asJSON, positional, ok := ctlParseArgs(inv)
	if !ok {
		return ctlExitUsage
	}
	if len(positional) != 1 {
		return ctlFail(inv, ctlExitUsage, "prompt takes exactly one session (a name or #<id>), got %d arguments", len(positional))
	}
	target, code := resolveCtlSession(inv, positional[0])
	if code != 0 {
		return code
	}
	inv, session := target.inv, target.session
	view, code := readCtlPrompt(inv, target.settings, session)
	if code != 0 {
		return code
	}
	if !asJSON {
		return printCtlRead(inv, session, "pane", view.Text, false)
	}
	if err := writeCtlJSON(inv.stdout, view); err != nil {
		return ctlFail(inv, ctlExitFailure, "%v", err)
	}
	return 0
}

// readCtlPrompt reads the dialog on the session's pane; a code other than 0
// says why there is none to print and was already reported.
func readCtlPrompt(inv ctlInvocation, settings config.Settings, session store.Session) (ctlPromptView, int) {
	view := ctlPromptView{Session: session.Name, ID: session.ID, Options: []string{}}
	adapter, ok := newAgentRegistry().Lookup(session.Agent)
	if !ok {
		return view, ctlFail(inv, ctlExitFailure, "session %q: unknown agent kind %q", session.Name, session.Agent)
	}
	reads := service.Service{TMux: tmux.ClientFor(settings.Socket, settings.TmuxMouse)}
	text, err := reads.ReadDialogScreen(context.Background(), session)
	if errors.Is(err, service.ErrNoLivePane) {
		return view, ctlFail(inv, ctlExitRefused, "session %q shows no dialog: %v", session.Name, err)
	}
	if err != nil {
		return view, ctlFail(inv, ctlExitFailure, "session %q: %s", session.Name, ctlReadReason(err))
	}
	status, reason := adapter.Probe(text)
	if status != "waiting" {
		return view, ctlFail(inv, ctlExitRefused, "session %q shows no dialog on its pane", session.Name)
	}
	view.Reason, view.Text = reason, text
	if dialog, ok := agent.ReadTrustDialog(adapter, text); ok {
		view.Options, view.Selected = dialog.Options, dialog.Options[dialog.Selected]
	}
	return view, 0
}
