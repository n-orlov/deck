package service

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/notify"
	"github.com/n-orlov/deck/internal/store"
)

// EventHookDispatcher is the one place a deck process turns a recorded
// status change into at most one spawn of the configured event hook (SPEC
// §10.4). Whichever process wrote the event calls it, after the event row is
// committed, so a failing or slow script can never lose the event.
type EventHookDispatcher struct {
	Store *store.Store
	// Policy mirrors event_hook, event_hook_default and event_hook_events.
	Policy notify.Policy
	// Timeout is event_hook_timeout, the bound of an attached spawn.
	Timeout time.Duration
	// Deck identifies this process in the payload.
	Deck notify.Deck
	// BaseEnv is the environment the script inherits (os.Environ()).
	BaseEnv []string
	// ConfigEnv mirrors config.toml's [env] table, whose values the script
	// must never see (SPEC §10.1).
	ConfigEnv map[string]string
	// Spawn runs an attached spawn; nil is notify.Spawn. It is the seam a
	// test uses to look at the store at the instant of the spawn.
	Spawn func(context.Context, notify.Request) (notify.Result, error)
	// Audit, when set, receives one "event_hook" line per invocation (SPEC
	// §13.1): the offered kind, the exit status and the script's duration.
	Audit *audit.Logger
}

// offerHook is the one call every service-side event write makes after its
// event row is committed (SPEC §10.4): the TUI's probe verdict, the reconcile
// pass's process death and the user's kill. A Service with no EventHook source
// (`deck new`, a `deck _hook` with no script configured, a test) is inert. The
// outcome is dropped on purpose: whatever the script does, the operation that
// recorded the event has already succeeded and stays succeeded. The attached
// spawn is bounded by the dispatcher's Timeout and its result is stored
// against the event by Dispatch. Inside a budgeted pass (ReconcileWithin) the
// offer is queued and dispatched once the pass returns, so a script never
// spends the pass's budget and the pass never cuts a script short.
func (s Service) offerHook(ctx context.Context, ev HookEvent) {
	if s.EventHook == nil || s.NoEvents {
		return
	}
	if queue, ok := ctx.Value(deferredHooksKey{}).(*deferredHooks); ok {
		queue.add(ev)
		return
	}
	d := s.EventHook()
	d.Store, d.Audit = s.Store, s.Audit
	_ = d.Dispatch(ctx, ev, false)
}

// deferredHooks holds the offers a budgeted pass recorded, in order.
type deferredHooks struct {
	mu     sync.Mutex
	events []HookEvent
}

type deferredHooksKey struct{}

func (q *deferredHooks) add(ev HookEvent) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.events = append(q.events, ev)
}

// withDeferredHooks returns ctx carrying a fresh queue for offerHook.
func withDeferredHooks(ctx context.Context) (context.Context, *deferredHooks) {
	queue := &deferredHooks{}
	return context.WithValue(ctx, deferredHooksKey{}, queue), queue
}

// dispatchDeferred offers every queued event, outside the pass's budget. The
// offers run concurrently, each under its own dispatcher Timeout, so the whole
// batch costs one event_hook_timeout however many deaths the pass recorded: a
// pass that finds ten sessions dead with slow or failing scripts holds the
// caller (`deck _hook` on the agent's critical path) for one bound, not ten.
// Every offer still claims its own pair and records its own result against its
// own event row; none is dropped for the sake of time.
func (s Service) dispatchDeferred(ctx context.Context, queue *deferredHooks) {
	queue.mu.Lock()
	events := queue.events
	queue.events = nil
	queue.mu.Unlock()
	var wg sync.WaitGroup
	for _, ev := range events {
		wg.Add(1)
		go func(ev HookEvent) {
			defer wg.Done()
			s.offerHook(ctx, ev)
		}(ev)
	}
	wg.Wait()
}

// HookEvent is one recorded change to offer the hook.
type HookEvent struct {
	SessionID string
	// StoredKind is the events.kind the writer stored (session_start, stop,
	// session_end, probe.<status>, ...); notify.OfferedKind maps it.
	StoredKind string
	// Reason is the event's status reason.
	Reason string
	// Message is the last assistant message or crash summary; the spawner
	// redacts and caps it.
	Message string
	At      time.Time
	// AppliedStatus, when set, is the status the change set. An event whose
	// status write lost to a higher-precedence source (a killed or stopped
	// row) leaves the row on another status and offers nothing.
	AppliedStatus string
	// EventSeq is the seq of the event row the writer committed for this
	// change (store.StatusUpdateInput.EventSeq). The result of an attached
	// spawn is recorded against it; zero records nothing.
	EventSeq int64
}

// HookOutcome says what Dispatch did. Skip is notify.SkipNone exactly when a
// spawn was attempted; Result is set for an attached spawn that started and
// Err for one that could not (a missing or non-executable script, or a store
// failure), which the caller may record but must never turn into a failure of
// the agent-facing operation.
type HookOutcome struct {
	Skip     notify.Skip
	Spawned  bool
	Detached bool
	Result   notify.Result
	Err      error
}

// Dispatch offers ev to the event hook. detached starts the script and
// returns without waiting, with no timeout and no recorded result: the
// session-end path never holds the agent's exit (SPEC §10.3). Otherwise it
// waits up to the dispatcher's Timeout and returns the recordable Result.
func (d EventHookDispatcher) Dispatch(ctx context.Context, ev HookEvent, detached bool) HookOutcome {
	run, outcome := d.Prepare(ctx, ev, detached)
	if run == nil {
		return outcome
	}
	return run()
}

// Prepare is Dispatch's first half: everything up to the spawn. It reads the
// committed row, decides, and persists the claimed pair in hook_fired, so the
// claim is durable and ordered the moment Prepare returns. A nil run means
// nothing spawns and the outcome says why. Otherwise run performs the spawn
// (waiting up to the Timeout for an attached one), records the result against
// the event and returns the outcome; it is called exactly once and may be
// called on another goroutine, which is how `deck _hook` overlaps the hook's
// own script with its liveness pass instead of paying two serial timeouts.
func (d EventHookDispatcher) Prepare(ctx context.Context, ev HookEvent, detached bool) (run func() HookOutcome, outcome HookOutcome) {
	kind, skip := d.offered(ev)
	if skip != notify.SkipNone {
		return nil, HookOutcome{Skip: skip}
	}
	session, err := d.Store.GetSession(ctx, ev.SessionID)
	if err != nil {
		return nil, HookOutcome{Err: err}
	}
	if ev.AppliedStatus != "" && session.Status != ev.AppliedStatus {
		return nil, HookOutcome{Skip: notify.SkipNotApplied}
	}
	// Read before the pair is claimed: without the caller's env nothing may
	// spawn, and a spawn that did not happen must not be deduped away.
	callerEnv, err := d.callerEnv(ctx)
	if err != nil {
		return nil, HookOutcome{Err: err}
	}
	decision, state, err := d.claim(ctx, ev.SessionID, kind, ev.Reason)
	if err != nil || !decision.Spawn {
		return nil, HookOutcome{Skip: decision.Skip, Err: err}
	}
	req := d.request(session, state, ev, kind)
	req.CallerEnv = callerEnv
	if detached {
		return func() HookOutcome {
			err := notify.Start(req)
			logErr := d.log(ev.SessionID, hookInvocation(kind, true, notify.Result{ExitCode: -1}, err))
			return HookOutcome{Spawned: err == nil, Detached: true, Err: errors.Join(err, logErr)}
		}, HookOutcome{}
	}
	spawn := d.Spawn
	if spawn == nil {
		spawn = notify.Spawn
	}
	return func() HookOutcome {
		res, err := spawn(ctx, req)
		logErr := d.log(ev.SessionID, hookInvocation(kind, false, res, err))
		return HookOutcome{Spawned: err == nil, Result: res, Err: errors.Join(err, d.record(ctx, ev, kind, res, err), logErr)}
	}, HookOutcome{}
}

// callerEnv is the stored env of the session whose pane this process runs in,
// which DECK_SESSION_ID in the inherited environment names: that environment
// carries the values, and the event may be another session's (SPEC §10.1).
// Outside a pane, or for an id this store has no row for, there is none.
func (d EventHookDispatcher) callerEnv(ctx context.Context) (map[string]string, error) {
	var id string
	for _, entry := range d.BaseEnv {
		if value, ok := strings.CutPrefix(entry, "DECK_SESSION_ID="); ok {
			id = value
		}
	}
	if id == "" {
		return nil, nil
	}
	caller, err := d.Store.GetSession(ctx, id)
	if errors.Is(err, store.ErrSessionNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the env of the session in this pane: %w", err)
	}
	return caller.Env, nil
}

// hookInvocation is the structured-log view of one spawn: its result, or the
// text of the error that kept the script from starting (exit status -1).
func hookInvocation(kind string, detached bool, res notify.Result, spawnErr error) audit.EventHookInvocation {
	inv := audit.EventHookInvocation{Kind: kind, Detached: detached, ExitCode: res.ExitCode, TimedOut: res.TimedOut, Duration: res.Duration}
	if spawnErr != nil {
		inv.ExitCode, inv.Error = -1, spawnErr.Error()
	}
	return inv
}

// log appends the invocation to the structured log; a dispatcher with no
// logger (a test, a bare dispatcher) logs nothing. A failed append is returned
// with the outcome and, like every hook failure, never fails the event.
func (d EventHookDispatcher) log(sessionID string, inv audit.EventHookInvocation) error {
	if d.Audit == nil {
		return nil
	}
	return d.Audit.EventHook(sessionID, inv)
}

// record stores an attached spawn's outcome against the event row the writer
// committed before the spawn (SPEC §10.3): the exit status and the capped,
// scrubbed output tail, a timeout as a flag, or the text of the error that
// kept the script from starting. An event with no row (EventSeq zero) records
// nothing. A failed write is returned to the caller as the outcome's error;
// it never undoes the event, which is already durable.
func (d EventHookDispatcher) record(ctx context.Context, ev HookEvent, kind string, res notify.Result, spawnErr error) error {
	if ev.EventSeq == 0 {
		return nil
	}
	rec := store.EventHookResult{Kind: kind, ExitCode: res.ExitCode, TimedOut: res.TimedOut, Output: res.Output}
	if spawnErr != nil {
		rec.ExitCode = -1
		rec.Error = spawnErr.Error()
	}
	return d.Store.RecordEventHookResult(ctx, ev.EventSeq, rec)
}

// offered maps the stored kind to the offered one before any store read:
// a change that offers nothing, or a feature with no script, costs nothing.
func (d EventHookDispatcher) offered(ev HookEvent) (string, notify.Skip) {
	kind, ok := notify.OfferedKind(ev.StoredKind, ev.Reason)
	switch {
	case !ok:
		return "", notify.SkipNotOffer
	case len(d.Policy.Command) == 0 || d.Policy.Command[0] == "":
		return "", notify.SkipInert
	}
	return kind, notify.SkipNone
}

// claim decides whether ev spawns and, when it does, persists the pair in
// hook_fired before returning, so a second process reading the row sees it
// (SPEC §10.4). The policy decision reads the row once; the claim itself is
// one atomic add of exactly this pair, so a concurrent claim of a different
// pair never costs this event its spawn and a pair is deduped only when it was
// actually claimed in this epoch. Exactly one caller wins any given pair.
func (d EventHookDispatcher) claim(ctx context.Context, sessionID, kind, reason string) (notify.Decision, store.EventHookState, error) {
	state, err := d.Store.EventHookState(ctx, sessionID)
	if err != nil {
		return notify.Decision{}, state, err
	}
	decision := notify.Dispatch(d.Policy, hookSession{state}, kind, reason)
	if !decision.Spawn {
		return decision, state, nil
	}
	if kind == notify.KindRenamed {
		return decision, state, nil
	}
	won, err := d.Store.ClaimHookPair(ctx, sessionID, kind, reason)
	if err != nil {
		return decision, state, err
	}
	if !won {
		return notify.Decision{Skip: notify.SkipDeduped}, state, nil
	}
	return decision, state, nil
}

// request builds the spawner's input from the committed row.
func (d EventHookDispatcher) request(session store.Session, state store.EventHookState, ev HookEvent, kind string) notify.Request {
	return notify.Request{
		Command: d.Policy.Command,
		Session: notify.Session{
			ID: session.ID, Name: session.Name, Slug: session.Slug, CWD: session.CWD,
			Agent: session.Agent, Group: session.GroupName, PermissionProfile: session.PermissionProfile,
			ConversationID: session.ConversationID, LaunchKind: hookLaunchKind(session),
			Status: session.Status, Reason: session.StatusReason,
			Important: state.Important, Sensitive: state.Sensitive,
		},
		Event:      notify.Event{Kind: kind, Reason: ev.Reason, Message: ev.Message, At: ev.At},
		Deck:       d.Deck,
		BaseEnv:    d.BaseEnv,
		SessionEnv: session.Env,
		ConfigEnv:  d.ConfigEnv,
		Timeout:    d.Timeout,
	}
}

// hookLaunchKind is DECK_SESSION_LAUNCH_KIND for an event: a row whose current
// launch took a lease came from a relaunch (Resume takes one, CreateAgent and
// CreateShell never do), so it is "resume"; anything else is the first launch.
func hookLaunchKind(session store.Session) string {
	if session.LaunchGeneration != "" {
		return LaunchKindResume
	}
	return LaunchKindCreate
}

// hookSession adapts the store's read to notify.SessionSource.
type hookSession struct{ state store.EventHookState }

func (h hookSession) EventHookEnabled() *bool   { return h.state.Enabled }
func (h hookSession) EventHookEvents() []string { return h.state.Events }
func (h hookSession) HookFired() []notify.Fired { return notify.DecodeFired(h.state.Fired) }

// LiveEventHook is the running TUI's view of the four event-hook settings
// (SPEC §6.5) and of [env], whose values a script must never see: the Service that records probe, process-death and kill events
// reads it per event, and the TUI sets it whenever a settings save or a config
// reload changes a key, so the next event already follows the new value. It is
// safe for concurrent use: reconcile runs off the UI goroutine.
type LiveEventHook struct {
	mu    sync.Mutex
	d     EventHookDispatcher
	adopt bool
}

// NewLiveEventHook starts from the settings deck launched with. deck and
// baseEnv are the process facts a dispatch carries (host/version, os.Environ()).
func NewLiveEventHook(settings config.Settings, deck notify.Deck, baseEnv []string) *LiveEventHook {
	live := &LiveEventHook{d: EventHookDispatcher{Deck: deck, BaseEnv: baseEnv}}
	live.Set(settings)
	return live
}

// Set takes the event-hook keys of the running settings.
func (l *LiveEventHook) Set(settings config.Settings) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.d.Policy = notify.PolicyFromSettings(settings)
	l.d.Timeout = settings.EventHookTimeout
	l.d.ConfigEnv = maps.Clone(settings.Env)
	l.adopt = settings.AdoptHarnessNames
}

// AdoptNames is the Service.AdoptNames source: the running adopt_harness_names
// (SPEC §11.4), which a settings save or config reload keeps current.
func (l *LiveEventHook) AdoptNames() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.adopt
}

// Dispatcher is the Service.EventHook source: the current settings as a
// dispatcher (its Store is the service's).
func (l *LiveEventHook) Dispatcher() EventHookDispatcher {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.d
}
