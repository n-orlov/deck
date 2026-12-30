package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/n-orlov/deck/internal/store"
)

// Restart implements SPEC §6.2/§6.3's `R`: kill the selected session's live
// tmux pane if one exists, then relaunch it exactly through the same
// Resume path a stopped session's own `r` uses -- the SAME conversation id
// (never a fresh one, unless resume_state is itself "fresh-once"/"pinned",
// which apply identically to a plain resume), the session's current
// persisted permission profile and launch_args, and, since Resume always
// re-reads the row from the store, whatever environment is currently
// persisted, including an edit made through the `e` editor while the old
// pane was still running. It is the only path that ever applies a pending
// env edit to an already-running process, and the only path that clears
// env_dirty (the `env↻` badge) back to false; a plain `r` resume of an
// already-stopped row never clears it, since that value was never applied
// to a live process in the first place.
//
// A row already "stopped" has no live pane to kill and is refused here
// (the caller should use Resume/`r` instead) so Restart never masquerades
// as a first launch. An archived row is refused too, but by Resume's own
// up-front guard rather than a second copy of it here (SPEC.md:718, #8:
// "`R` routes through resume, so one guard covers both").
//
// Restart is also the only path that ever applies a pending launch-input
// edit (task 020's pre_launch/post_destroy/launch_args/login_shell) to a
// freshly relaunched pane, since Resume always re-reads the row from the
// store before building that pane's command line -- so a successful
// restart clears launch_dirty (the `launch↻` badge) right alongside
// env_dirty. InjectEnv (inject.go) never relaunches a pane at all, so it
// clears env_dirty alone and never touches launch_dirty.
func (s Service) Restart(ctx context.Context, sessionID string) (store.Session, ResumeOutcome, error) {
	session, outcome, err := s.loadRestartableSession(ctx, sessionID)
	if err != nil {
		return session, outcome, err
	}
	session, checked, outcome, err := s.stopDecided(ctx, session)
	if err != nil {
		return session, outcome, err
	}
	if err := s.Audit.Transition(session.ID, "restart"); err != nil {
		return session, ResumeStartingElsewhere, fmt.Errorf("audit restart stop for session %q: %w", session.Name, err)
	}

	resumed, outcome, err := s.resume(ctx, sessionID, checked)
	if err != nil || outcome != ResumeStarted {
		return resumed, outcome, err
	}
	if err := s.clearDirtyAfterRestart(ctx, sessionID, session); err != nil {
		return resumed, outcome, err
	}
	resumed.EnvDirty = false
	resumed.LaunchDirty = false
	return resumed, outcome, nil
}

// stopDecided settles the relaunch decision (R543), then ends the session's
// tmux pane and stops its row, and returns the row and the decision. A lost
// conversation with no yes leaves the pane running and the row as it is. A row
// that changes after the decision is decided again, up to the kill itself.
func (s Service) stopDecided(ctx context.Context, session store.Session) (store.Session, *RelaunchDecision, ResumeOutcome, error) {
	for try := 0; try < relaunchDecisionTries; try++ {
		live, err := s.TMux.Exists(ctx, session.Slug)
		if err != nil {
			return session, nil, ResumeStartingElsewhere, fmt.Errorf("check live pane for session %q: %w", session.Name, err)
		}
		current, checked, err := s.decideRestart(ctx, session)
		if err != nil {
			return current, nil, ResumeNotLeasable, err
		}
		stopped, err := s.stopForRestart(ctx, current, live)
		if err != nil || stopped {
			return current, checked, ResumeStartingElsewhere, err
		}
	}
	return session, nil, ResumeStartingElsewhere, errKeepsChanging(session)
}

// decideRestart settles the relaunch decision of a restart while the pane is
// still up, and returns the row it holds for. An archived row, and a row of an
// unknown agent, is left to Resume's own refusal.
func (s Service) decideRestart(ctx context.Context, session store.Session) (store.Session, *RelaunchDecision, error) {
	adapter, ok := s.Agents.Lookup(session.Agent)
	if !ok || session.ArchivedAt != 0 {
		current, err := s.Store.GetSession(ctx, session.ID)
		if err != nil {
			return session, nil, fmt.Errorf("get session %q: %w", session.ID, err)
		}
		return current, checkedDecision(ctx), nil
	}
	current, decision, err := s.settleRelaunch(ctx, session.ID, adapter, checkedDecision(ctx))
	if err != nil {
		return current, nil, err
	}
	return current, &decision, nil
}

// loadRestartableSession is Restart's up-front half: the dependency and id
// guards, the row lookup, and the slug / already-stopped refusals.
func (s Service) loadRestartableSession(ctx context.Context, sessionID string) (store.Session, ResumeOutcome, error) {
	if s.Store == nil || s.Audit == nil || s.Clock == nil || s.Agents == nil {
		return store.Session{}, ResumeStartingElsewhere, errors.New("restart requires store, audit logger, clock, and adapter registry")
	}
	if sessionID == "" {
		return store.Session{}, ResumeStartingElsewhere, errors.New("session id is required")
	}
	session, err := s.Store.GetSession(ctx, sessionID)
	if err != nil {
		return store.Session{}, ResumeStartingElsewhere, fmt.Errorf("get session %q: %w", sessionID, err)
	}
	if session.Slug == "" {
		return session, ResumeStartingElsewhere, errors.New("restart requires a durable session slug")
	}
	if session.Status == "stopped" {
		return session, ResumeNotLeasable, fmt.Errorf("cannot restart session %q: it is already stopped (resume it instead)", session.Name)
	}
	return session, ResumeStartingElsewhere, nil
}

// stopForRestart kills the session's pane, when it is live, and flips the
// durable row to stopped exactly as an explicit user kill does
// (killed_by_user=1), so the launch lease inside Resume can be taken (it
// requires status=='stopped') and its own CAS update clears killed_by_user
// again -- the same terminal-guard release an explicit `r` resume already
// relies on. Both happen in one store transaction, and only while the row
// still is session: false means it has changed and nothing was done.
func (s Service) stopForRestart(ctx context.Context, session store.Session, live bool) (bool, error) {
	stopped, err := s.Store.StopForRestart(ctx, session, store.StatusUpdateInput{
		SessionID:    session.ID,
		Status:       "stopped",
		Reason:       "restarted by user",
		Source:       "user",
		At:           s.Clock.Now().UnixMilli(),
		EventKind:    "restart",
		KilledByUser: true,
	}, func() error {
		if !live {
			return nil
		}
		if err := s.TMux.Kill(ctx, session.Slug); err != nil {
			return fmt.Errorf("kill tmux session %q for restart: %w", session.Name, err)
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("stop session %q for restart: %w", session.Name, err)
	}
	return stopped, nil
}

// clearDirtyAfterRestart clears env_dirty then launch_dirty with one shared
// timestamp read, since the relaunched pane applied both edits.
func (s Service) clearDirtyAfterRestart(ctx context.Context, sessionID string, session store.Session) error {
	now := s.Clock.Now().UnixMilli()
	if err := s.Store.ClearEnvDirty(ctx, sessionID, now); err != nil {
		return fmt.Errorf("clear env_dirty after restarting session %q: %w", session.Name, err)
	}
	if err := s.Store.ClearLaunchDirty(ctx, sessionID, now); err != nil {
		return fmt.Errorf("clear launch_dirty after restarting session %q: %w", session.Name, err)
	}
	return nil
}
