package service

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
)

// ProfileMover moves stopped sessions from the profile of Source to the
// profile of Target (R572, R573, SPEC §9.3). Each Service carries its own
// profile's store, tmux socket, audit log and config environment. It runs no
// teardown hook, offers no event hook and never touches a transcript.
type ProfileMover struct {
	Source, Target Service
}

// ProfileMove is what Move did to one session.
type ProfileMove struct {
	// Moved reports that the session is now the target's: it is set beside an
	// error too, when only something after that point failed.
	Moved bool
	// ConversationLeft reports that a relaunch in the source profile would
	// have found the conversation and one in the target starts without it.
	ConversationLeft bool
}

// Check reports, changing nothing, why session cannot move: its row, a
// live pane of it, or what the target profile holds. A target without a Store
// is a profile that has no database yet and so holds nothing.
func (m ProfileMover) Check(ctx context.Context, session store.Session) error {
	if err := store.CheckMovable(session); err != nil {
		return err
	}
	if err := m.checkPane(ctx, session); err != nil {
		return err
	}
	if m.Target.Store == nil {
		return nil
	}
	return m.Target.Store.CheckMoveTarget(ctx, session, m.Source.Profile)
}

// checkPane refuses a session whose pane is live. It uses no store, so it also
// serves as the check made under the source's write lock.
func (m ProfileMover) checkPane(ctx context.Context, session store.Session) error {
	live, err := m.Source.TMux.HasLivePane(ctx, session.Slug)
	if err != nil {
		return fmt.Errorf("check for a live pane of session %q: %w", session.Name, err)
	}
	if live {
		return store.RefuseMove("session %q has a live pane: stop it first", session.Name)
	}
	return nil
}

// Finish finishes the moves from the source profile to the target that were
// cut short after their session had already moved (R573).
func (m ProfileMover) Finish(ctx context.Context) ([]store.FinishedMove, error) {
	return m.Source.Store.FinishMoves(ctx, m.Target.Store, m.Source.Profile, m.Target.Profile)
}

// Move moves session, then closes a dead pane the source profile's tmux server
// still holds for it and writes the audit line of each profile. group settles
// the group of the row in the target.
func (m ProfileMover) Move(ctx context.Context, session store.Session, group func(context.Context, store.Session) (*int64, error)) (ProfileMove, error) {
	left, err := m.recordConversation(ctx, session)
	if err != nil {
		return ProfileMove{}, err
	}
	result, err := m.Source.Store.MoveSession(ctx, m.Target.Store, store.MoveInput{
		SessionID: session.ID, From: m.Source.Profile, To: m.Target.Profile,
		At: m.Source.Clock.Now().UnixMilli(), Check: m.checkPane, Group: group,
	})
	if !result.Committed {
		return ProfileMove{}, err
	}
	return ProfileMove{Moved: true, ConversationLeft: left},
		errors.Join(err, m.closeDeadPane(ctx, result.Session), m.auditMove(result.Session.ID))
}

// recordConversation looks for the session's transcript in the source profile,
// as a relaunch there does (R542) and where a pane of it would keep one, and
// marks the conversation used when it is there, for every agent, so that the
// target's rules for a blank start hold. It reports whether a pane of the
// target profile would not have the transcript a pane of the source has.
func (m ProfileMover) recordConversation(ctx context.Context, session store.Session) (bool, error) {
	adapter, ok := m.Source.Agents.Lookup(session.Agent)
	conversationID, freshOnce := baseResumeConversation(session)
	if !ok || freshOnce || conversationID == "" {
		return false, nil
	}
	if _, err := m.Source.markTranscriptFound(ctx, session, adapter, conversationID); err != nil {
		return false, err
	}
	if !m.Source.holdsConversation(session, adapter, conversationID) {
		return false, nil
	}
	if err := m.Source.Store.MarkConversationUsed(ctx, session.ID, conversationID); err != nil {
		return false, fmt.Errorf("record the used conversation of session %q: %w", session.Name, err)
	}
	return !m.Target.holdsConversation(session, adapter, conversationID), nil
}

// holdsConversation reports whether an agent launched for session in this
// profile would have the transcript of conversationID. An agent that keeps its
// conversations by working directory names the folder after the directory it
// runs in, which a linked cwd resolves to, so both spellings are looked for.
func (s Service) holdsConversation(session store.Session, adapter agent.Adapter, conversationID string) bool {
	runsIn := physicalDir(session.CWD)
	input := s.paneTranscriptInput(session, adapter.Capabilities(), conversationID, runsIn)
	if transcriptHeld(adapter, input) {
		return true
	}
	input.CWD = runsIn
	return runsIn != session.CWD && transcriptHeld(adapter, input)
}

func transcriptHeld(adapter agent.Adapter, input agent.TranscriptInput) bool {
	if holder, ok := adapter.(agent.ConversationHolder); ok {
		return holder.HoldsConversation(input)
	}
	_, found := adapter.TranscriptPaths(input)
	return found
}

// paneTranscriptInput is transcriptInput as a pane of session in this profile
// sees it, which runs in the directory runsIn: Home and the transcript keys are
// the pane's (paneVariable), and a relative directory is read from runsIn. That
// one is not cleaned, because agents differ in how they read a ".." behind a
// link.
func (s Service) paneTranscriptInput(session store.Session, caps agent.Caps, conversationID, runsIn string) agent.TranscriptInput {
	input := agent.TranscriptInput{CWD: session.CWD, ConversationID: conversationID, Env: map[string]string{}}
	absolute := func(dir string) string {
		if dir == "" || filepath.IsAbs(dir) {
			return dir
		}
		return runsIn + string(filepath.Separator) + dir
	}
	input.Home = absolute(s.paneHome(session))
	for _, key := range caps.TranscriptEnvKeys {
		input.Env[key] = absolute(s.paneVariable(session, key)) // each names a directory
	}
	return input
}

// closeDeadPane closes the tmux session a moved session still holds for an
// ended process. One with a live pane belongs to a session that has since
// taken the name, and stays.
func (m ProfileMover) closeDeadPane(ctx context.Context, session store.Session) error {
	live, err := m.Source.TMux.HasLivePane(ctx, session.Slug)
	if err == nil && !live {
		err = m.Source.TMux.Kill(ctx, session.Slug)
	}
	if err != nil {
		return fmt.Errorf("close the dead pane of session %q: %w", session.Name, err)
	}
	return nil
}

// auditMove writes the ctl.move audit line of both profiles. The events were
// written with the rows.
func (m ProfileMover) auditMove(sessionID string) error {
	var failed []error
	for _, side := range []Service{m.Source, m.Target} {
		if err := side.Audit.Ctl(sessionID, "move", nil); err != nil {
			failed = append(failed, fmt.Errorf("audit the move in profile %q: %w", side.Profile, err))
		}
	}
	return errors.Join(failed...)
}
