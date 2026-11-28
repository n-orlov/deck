package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
)

// ErrMultilineUntyped refuses a multi-line initial message for an adapter that
// types its message and does not read a bracketed paste: each newline would
// submit a line of its own (SPEC §3.4).
var ErrMultilineUntyped = errors.New("this agent's input does not read a bracketed paste, so a multi-line message cannot be typed into it")

// checkInitialMessage refuses an initial message the adapter cannot take,
// before any row or pane exists.
func checkInitialMessage(caps agent.Caps, message string) error {
	if message == "" || caps.InitialMessage != agent.InitialMessageTyped {
		return nil
	}
	if !caps.BracketedPaste && strings.ContainsAny(message, "\r\n") {
		return ErrMultilineUntyped
	}
	return nil
}

// initialMessageSplice is where an argv adapter puts an initial message in its
// launch argv: the elements it inserts, and whether they close the argv.
type initialMessageSplice struct {
	at      int
	segment []string
	message string
	// atEnd: the segment ends the argv (claude's and codex's `-- <message>`,
	// pi's positional), so whatever is appended later must come before it.
	atEnd bool
}

// spliceInitialMessage asks the adapter for the launch argv with and without
// the message and reads the inserted elements off the difference, so the
// service never needs to know any CLI's message syntax. It returns the zero
// splice (no message) when the adapter does not take one on its argv.
func spliceInitialMessage(adapter agent.Adapter, caps agent.Caps, input agent.LaunchInput, base []string, message string) (initialMessageSplice, error) {
	if message == "" || caps.InitialMessage != agent.InitialMessageArgv {
		return initialMessageSplice{}, nil
	}
	input.InitialMessage = message
	with, err := adapter.Launch(input)
	if err != nil {
		return initialMessageSplice{}, err
	}
	prefix, suffix := commonAffixes(base, with)
	return initialMessageSplice{
		at: prefix, segment: with[prefix : len(with)-suffix], message: message, atEnd: suffix == 0,
	}, nil
}

// apply inserts the message into argv, an argv built from the base launch plus
// whatever instrumentation was appended since. With redact, the message text is
// replaced by a placeholder that records only its length.
func (sp initialMessageSplice) apply(argv []string, redact bool) []string {
	if len(sp.segment) == 0 {
		return argv
	}
	segment := sp.segment
	if redact {
		segment = make([]string, len(sp.segment))
		placeholder := fmt.Sprintf("<initial message: %d bytes>", len(sp.message))
		for i, element := range sp.segment {
			segment[i] = strings.ReplaceAll(element, sp.message, placeholder)
		}
	}
	at := sp.at
	if sp.atEnd {
		at = len(argv)
	}
	out := append([]string{}, argv[:at]...)
	out = append(out, segment...)
	return append(out, argv[at:]...)
}

// DeliverTypedMessage types message into a session whose adapter declares typed
// delivery, as one line followed by one submit keystroke. The caller waits for
// the session to be ready first. It refuses a session whose adapter takes its
// message on the argv, and a multi-line message the adapter cannot paste.
func (s Service) DeliverTypedMessage(ctx context.Context, session store.Session, message string) error {
	adapter, ok := s.Agents.Lookup(session.Agent)
	if !ok {
		return fmt.Errorf("no adapter for agent kind %q", session.Agent)
	}
	caps := adapter.Capabilities()
	if caps.InitialMessage != agent.InitialMessageTyped {
		return fmt.Errorf("%s takes its initial message on its launch command line, not by typing", session.Agent)
	}
	if err := checkInitialMessage(caps, message); err != nil {
		return err
	}
	return s.TMux.SendKeys(ctx, session.Slug, message)
}

// commonAffixes is the lengths of the longest common prefix of base and with,
// and of the longest common suffix of what follows that prefix in each.
func commonAffixes(base, with []string) (prefix, suffix int) {
	for prefix < len(base) && prefix < len(with) && base[prefix] == with[prefix] {
		prefix++
	}
	for suffix < len(base)-prefix && suffix < len(with)-prefix && base[len(base)-1-suffix] == with[len(with)-1-suffix] {
		suffix++
	}
	return prefix, suffix
}

// ErrMultilineSend refuses a multi-line message to `send`: this build types a
// message as one line and one submit keystroke only.
var ErrMultilineSend = errors.New("a multi-line message cannot be sent: send types one line")

// CheckTypedMessage refuses a message `send` cannot type into an agent with
// these capabilities, before anything is waited for or typed: a multi-line one
// is refused with ErrMultilineUntyped when the input does not read a bracketed
// paste.
func CheckTypedMessage(caps agent.Caps, message string) error {
	if !strings.ContainsAny(message, "\r\n") {
		return nil
	}
	if !caps.BracketedPaste {
		return ErrMultilineUntyped
	}
	return ErrMultilineSend
}

// TypeMessage types message into a live session's pane as one line followed by
// one submit keystroke, whatever its adapter's initial-message delivery. The
// caller has checked the session's state (SPEC §3.4, the `send` state rules).
func (s Service) TypeMessage(ctx context.Context, session store.Session, message string) error {
	adapter, ok := s.Agents.Lookup(session.Agent)
	if !ok {
		return fmt.Errorf("no adapter for agent kind %q", session.Agent)
	}
	if err := CheckTypedMessage(adapter.Capabilities(), message); err != nil {
		return err
	}
	return s.TMux.SendKeys(ctx, session.Slug, message)
}
