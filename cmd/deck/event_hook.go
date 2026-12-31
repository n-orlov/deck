package main

import (
	"context"
	"os"

	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/hookrecv"
	"github.com/n-orlov/deck/internal/notify"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

// dispatchHookEvent offers the event a `deck _hook` run just committed to the
// configured event hook (SPEC §10.4). It claims the event's pair strictly after
// the status update and its event row are durable, so a missing, failing or
// slow script can never lose the event, and it never fails the hook: whatever
// the dispatch does, `deck _hook`'s exit code and agent-facing output are what
// they were without an event hook. A session-end payload is dispatched
// detached (SPEC §10.3): the script is started and left running, with no
// timeout and no recorded result, so the agent's exit is never held.
//
// An attached script runs on its own goroutine so the caller's post-hook
// liveness pass, and the death offers that pass records, overlap it instead of
// following it: the whole `_hook` is held for one event_hook_timeout plus the
// reconcile budget, not two serial timeouts. The returned wait blocks until
// the script has finished and its result is recorded; the caller must call it
// before it closes the store. It is never nil.
func dispatchHookEvent(ctx context.Context, db *store.Store, logger *audit.Logger, settings config.Settings, result hookrecv.Result) (wait func()) {
	wait = func() {}
	if !hookResultOffersEvent(result) {
		return wait
	}
	dispatcher := hookDispatcher(settings)
	if len(dispatcher.Policy.Command) == 0 {
		return wait
	}
	dispatcher.Store, dispatcher.Audit = db, logger
	detached := result.Kind == "session_end"
	run, _ := dispatcher.Prepare(ctx, service.HookEvent{
		SessionID:     result.SessionID,
		StoredKind:    result.Kind,
		Reason:        result.Reason,
		Message:       result.Message,
		At:            settings.Clock.Now(),
		AppliedStatus: result.Status,
		EventSeq:      result.EventSeq,
	}, detached)
	if run == nil {
		return wait
	}
	if detached {
		run()
		return wait
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		run()
	}()
	return func() { <-done }
}

// hookResultOffersEvent is false for a hook that recorded no change of the
// session: an orphan, a launch the row has moved past, an identity mismatch
// or a non-status Copilot event, and a SessionEnd that only ended a
// conversation inside a pane that lives on.
func hookResultOffersEvent(result hookrecv.Result) bool {
	return !result.Orphan && !result.Superseded && !result.InSession &&
		result.Status != "" && result.SessionID != ""
}

// hookDispatcher is the event-hook dispatcher of one `deck _hook` run: the
// settings it started with (their [env] included, for its values to be
// scrubbed), this host and build, and its own environment. Its
// Store is set by the caller (the Service sets its own).
func hookDispatcher(settings config.Settings) service.EventHookDispatcher {
	host, _ := os.Hostname()
	return service.EventHookDispatcher{
		Policy:  notify.PolicyFromSettings(settings),
		Timeout: settings.EventHookTimeout,
		Deck:    notify.Deck{Host: host, Version: buildVersion()},
		BaseEnv: os.Environ(), ConfigEnv: settings.Env,
	}
}

// hookEventHookSource is the post-hook liveness pass's Service.EventHook: a
// process death that pass records (SPEC §7, "the next `_hook` invocation")
// is offered to the event hook like the TUI's reconcile offers it. With no
// script configured it is nil, so the pass stays inert and reads nothing.
func hookEventHookSource(settings config.Settings) func() service.EventHookDispatcher {
	dispatcher := hookDispatcher(settings)
	if len(dispatcher.Policy.Command) == 0 {
		return nil
	}
	return func() service.EventHookDispatcher { return dispatcher }
}

// hookNameHint is a hook's name hint as the service takes it.
func hookNameHint(hint hookrecv.AdoptHint) service.NameHint {
	return service.NameHint{TranscriptPath: hint.TranscriptPath, SessionTitle: hint.SessionTitle, NoName: hint.NoName, Before: &hint.Before}
}

// hookAdopter is the name adoption a trigger hook (Stop, UserPromptSubmit,
// agentStop, session_info_changed) runs after its status write (SPEC §8). It
// reads the harness's name for the row and never fails or delays the hook for
// more than that one read: an error is dropped. It is nil, so nothing is
// adopted, when config.toml is broken (SPEC §6.5): a session's own setting
// does not outrank that.
func hookAdopter(db *store.Store, logger *audit.Logger, settings config.Settings) (func(context.Context, string, hookrecv.AdoptHint), hookrecv.FollowFunc) {
	if settings.BrokenConfig != "" {
		return nil, nil
	}
	sessions := service.Service{
		Store: db, TMux: tmux.HookClientFor(settings.Socket), Audit: logger, Clock: settings.Clock,
		Agents: newAgentRegistry(), ConfigEnv: settings.Env, EventHook: hookEventHookSource(settings),
		AdoptNames: func() bool { return settings.AdoptHarnessNames },
	}
	adopt := func(ctx context.Context, sessionID string, hint hookrecv.AdoptHint) {
		_, _ = sessions.AdoptNameWith(ctx, sessionID, hookNameHint(hint))
	}
	follow := func(ctx context.Context, sessionID, conversationID string, hint hookrecv.AdoptHint) (bool, error) {
		return sessions.FollowConversationNamed(ctx, sessionID, conversationID, hookNameHint(hint))
	}
	return adopt, follow
}
