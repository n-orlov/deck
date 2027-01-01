package main

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

func init() {
	registerCtlVerb(ctlVerb{
		name:         "read",
		valueOptions: []string{"--lines"},
		summary:      "print a session's last assistant message, or its pane's text",
		usage: `usage: deck [<profile>] -ctl read <session> [--pane [--lines <n>] [--ansi]] [--json]
Prints the last assistant message of the session's conversation, taken from the
agent's own transcript through its adapter. A session whose transcript cannot be
located, or holds no assistant message yet, is exit 1 with the reason, never an
empty success. --pane prints the text of the session's pane instead: the visible
screen, or with --lines <n> the last n rows of its content, scrollback included.
--ansi keeps the pane's colour and style (SGR) sequences in that text, in --json
too, and no other escape sequence.
A shell session has no transcript, so its read is always the pane. --json prints
one JSON object {"session","source","text"}, source being "transcript" or "pane".
  exit 3  no such session
  exit 2  --lines or --ansi without --pane on an agent session, or n not a
          positive number
  exit 1  no transcript, no assistant message yet, an agent whose adapter
          cannot read a transcript, or no live pane to capture`,
		run: runCtlRead,
	})
}

// ctlReadView is the document `read --json` prints.
type ctlReadView struct {
	Session string `json:"session"`
	Source  string `json:"source"`
	Text    string `json:"text"`
}

// ctlReadWanted is what read's options ask for.
type ctlReadWanted struct {
	pane, ansi, json bool
	lines            int
}

func runCtlRead(inv ctlInvocation) int {
	var wanted ctlReadWanted
	var ok bool
	wanted.ansi = slices.Contains(inv.args, "--ansi")
	wanted.pane, wanted.lines, inv, ok = parseCtlReadPane(inv)
	if !ok {
		return ctlExitUsage
	}
	var positional []string
	wanted.json, positional, ok = ctlParseArgs(inv)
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
	return readCtlSession(inv, settings, session, wanted)
}

// readCtlSession prints the session's pane (always, for a shell session) or its
// last transcript message.
func readCtlSession(inv ctlInvocation, settings config.Settings, session store.Session, wanted ctlReadWanted) int {
	source, read := "transcript", func() (string, error) { return readCtlTranscript(settings, session) }
	if wanted.pane || ctlReadsPane(session) {
		source, read = "pane", func() (string, error) { return readCtlPane(settings, session, wanted.lines) }
		if wanted.ansi {
			read = func() (string, error) { return readCtlStyledPane(settings, session, wanted.lines) }
		}
	} else if option := ctlPaneOnlyOption(wanted); option != "" {
		return ctlFail(inv, ctlExitUsage, "%s needs --pane", option)
	}
	text, err := read()
	if err != nil {
		return ctlFail(inv, ctlExitFailure, "session %q: %s", session.Name, ctlReadReason(err))
	}
	if wanted.ansi && !wanted.json {
		// Already cut down to text and SGR, which printCtlRead would strip.
		sayln(inv.stdout, text)
		return 0
	}
	return printCtlRead(inv, session, source, text, wanted.json)
}

// ctlPaneOnlyOption names the option given that means something only for a
// read of the pane, or is "".
func ctlPaneOnlyOption(wanted ctlReadWanted) string {
	switch {
	case wanted.lines > 0:
		return "--lines"
	case wanted.ansi:
		return "--ansi"
	}
	return ""
}

// ctlReadsPane says a plain read of the session is its pane: a shell has no
// transcript.
func ctlReadsPane(session store.Session) bool {
	return session.Agent == "shell"
}

// readCtlDefault reads what a plain `read` of the session prints: its pane for
// a shell, its last transcript message for any other agent.
func readCtlDefault(settings config.Settings, session store.Session) (string, error) {
	if ctlReadsPane(session) {
		return readCtlPane(settings, session, 0)
	}
	return readCtlTranscript(settings, session)
}

// parseCtlReadPane takes --pane, --lines <n> (or --lines=<n>) and --ansi, which
// runCtlRead looks for itself, out of the arguments and returns the invocation
// holding the rest. ok is false once a usage error has been reported.
func parseCtlReadPane(inv ctlInvocation) (pane bool, lines int, rest ctlInvocation, ok bool) {
	var kept []string
	inv.args = slices.DeleteFunc(slices.Clone(inv.args), func(arg string) bool { return arg == "--ansi" })
	for i := 0; i < len(inv.args); i++ {
		arg := inv.args[i]
		value, isLines := strings.CutPrefix(arg, "--lines=")
		switch {
		case arg == "--pane":
			pane = true
		case arg == "--lines" && i+1 < len(inv.args):
			i++
			value, isLines = inv.args[i], true
		case arg == "--lines":
			ctlFail(inv, ctlExitUsage, "--lines needs a number of rows")
			return false, 0, inv, false
		case !isLines:
			kept = append(kept, arg)
		}
		if !isLines {
			continue
		}
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 {
			ctlFail(inv, ctlExitUsage, "--lines takes a positive number of rows, got %q", value)
			return false, 0, inv, false
		}
		lines = n
	}
	inv.args = kept
	return pane, lines, inv, true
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
func printCtlRead(inv ctlInvocation, session store.Session, source, text string, asJSON bool) int {
	if !asJSON {
		sayln(inv.stdout, agent.StripTerminalText(text))
		return 0
	}
	if err := writeCtlJSON(inv.stdout, ctlReadView{Session: session.Name, Source: source, Text: text}); err != nil {
		return ctlFail(inv, ctlExitFailure, "%v", err)
	}
	return 0
}

// readCtlTranscript reads the session's last assistant message through the
// service, which touches no row, event or log.
func readCtlTranscript(settings config.Settings, session store.Session) (string, error) {
	reads := service.Service{
		TMux:      tmux.ClientFor(settings.Socket, settings.TmuxMouse),
		ConfigEnv: settings.Env,
		Agents:    newAgentRegistry(),
	}
	return reads.LastAssistantMessage(context.Background(), session)
}

// readCtlPane reads the session's pane through the service.
func readCtlPane(settings config.Settings, session store.Session, lines int) (string, error) {
	reads := service.Service{TMux: tmux.ClientFor(settings.Socket, settings.TmuxMouse)}
	return reads.ReadPane(context.Background(), session, lines)
}

// readCtlStyledPane is readCtlPane with the pane's SGR sequences kept.
func readCtlStyledPane(settings config.Settings, session store.Session, lines int) (string, error) {
	reads := service.Service{TMux: tmux.ClientFor(settings.Socket, settings.TmuxMouse)}
	return reads.ReadStyledPane(context.Background(), session, lines)
}

// ctlReadReason words why a read gave nothing.
func ctlReadReason(err error) string {
	switch {
	case errors.Is(err, agent.ErrNoTranscript):
		return "no transcript could be found for its conversation"
	case errors.Is(err, service.ErrNoLivePane):
		return "it has no live pane to read"
	case errors.Is(err, agent.ErrNoAssistantMessage):
		return "its transcript holds no assistant message yet"
	}
	return err.Error()
}
