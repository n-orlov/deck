// Package service coordinates durable deck state with tmux operations.
package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

// ShellCreateInput contains the user supplied fields for a plain shell session.
type ShellCreateInput struct {
	Name string
	// NameSource is who chose Name (R248): "user" or "derived"; empty is "user".
	NameSource string
	CWD        string
	Env        map[string]string
	// PreLaunch is this shell session's own launch hook (SPEC §6.4), the
	// per-session counterpart of Service.GlobalPreLaunch: one shell line run
	// in the pane, after the global hook and before the shell itself, joined
	// so a non-zero exit refuses the launch (§9.1's fail-closed rule). It is
	// persisted verbatim into store.CreateSessionInput.PreLaunch, so the same
	// hook runs again on every later r/R through Resume's own composition.
	// Empty is the common, valid case of nothing configured.
	PreLaunch string
	// PostDestroy is this shell session's own teardown hook (SPEC §9.2,
	// R107), persisted verbatim into store.CreateSessionInput.PostDestroy.
	// Empty is the common, valid case of nothing configured. Running the
	// hook itself is not this field's scope -- that is wired by the callers
	// task 013 adds.
	PostDestroy string
	// GroupID is SPEC §11's manual group this session is created into
	// (R130), verbatim onto store.CreateSessionInput.GroupID -- nil is the
	// structural default group, exactly as it is there. The create modal's
	// Group field (internal/tui) is the only populated caller today.
	GroupID *int64
	// EventHookEnabled and EventHookEvents are the session's own event-hook
	// controls (SPEC §10.2, R233a): nil inherits the global value.
	EventHookEnabled *bool
	EventHookEvents  []string
}

// Service performs operations which must keep the SQLite store and private
// tmux server coherent. All dependencies are explicit so callers can give each
// client its own store connection and audit writer.
type Service struct {
	Store *store.Store
	TMux  tmux.Client
	Audit *audit.Logger
	Clock *config.Clock
	IDs   *config.IDGenerator

	// EventHook supplies the event-hook dispatcher (policy, timeout, deck
	// facts, environment) the service-side event writers offer their events
	// to (SPEC §10.4). It is called per event, so a live settings change
	// applies to the next event; its Store field is ignored (the service's
	// own is used). nil is the common case of a Service that never
	// dispatches: `deck new` and the post-hook liveness pass.
	EventHook func() EventHookDispatcher

	// NoEvents makes the reconcile a read-only caller's: it still writes the
	// verdicts it reaches to the session row, but appends no events row,
	// writes no audit transition line or permission-profile reason, and
	// offers no event hook. `-ctl wait`'s scoped pass (SPEC §3.4) is the one
	// caller that sets it.
	NoEvents bool

	// ProbeIdleNow makes the reconcile probe an idle agent row on any pass
	// that may sample, rather than at the sparse idle cadence (R314). Only
	// `new --wait`'s scoped pass sets it, once it has found its turn's reply
	// written and needs the pane's view of whether that turn has settled
	// (SPEC §3.4); the capture spacing still bounds it.
	ProbeIdleNow bool

	// OnProbe, when set, is told every pane probe's own verdict ("" when no
	// rule matched), whether or not it won the row, and the millisecond the
	// probe sampled at: the moment its capture was issued (recordProbeSampled).
	// Only the scoped pass sets it (SessionWatch.Verdict, VerdictAt).
	OnProbe func(status string, sampledAt int64)

	// OnSample, when set, makes every pass that may sample capture the pane of
	// a live agent row, whatever its status, and is told what was read. Only
	// `send --wait-turn` sets it (SessionWatch.OnSample).
	OnSample func(PaneSample)

	// Typing, set only by a running deck's reconcile wiring, makes the pass's
	// keyboard attempts outside the pass. nil makes them inside it.
	Typing *PaneTyping

	// Output is the R304 output clock the TUI's probing reconcile feeds
	// sessions.last_output_at from. nil (every other caller) writes nothing.
	Output *OutputClock

	// Agents looks up an adapter by its declared kind (e.g. "claude", "pi")
	// for CreateAgent and, later, Resume. Only CreateShell tolerates it
	// being nil; agent creation requires it.
	Agents *agent.Registry
	// NamePane is the pane access a rename push uses (the screen read for a
	// focused dialog and the keystroke plan send). nil is the real tmux client.
	NamePane PanePort
	// Pause waits for d between the typed text and the final key of a paced
	// rename (agent.PushGap). nil waits on a real timer; a test injects a
	// recorder so the gap is asserted without wall time.
	Pause func(ctx context.Context, d time.Duration) error
	// AdoptNames reports the global adopt_harness_names (SPEC §11.4), read per
	// adoption and per push so a live settings change applies to the next one.
	// nil means on, the default. A session's own override beats it.
	AdoptNames func() bool
	// VariablePane, when set, takes the place of TMux for keeping the
	// DECK_SESSION_* variables current.
	VariablePane sessionVariableSetter
	// ConfigEnv mirrors config.toml's [env] table (SPEC §6.3): the layer
	// between captured_path and the session's own env in PATH resolution
	// order. A nil map is the common, valid case of no configured overrides.
	ConfigEnv map[string]string
	// GlobalPreLaunch mirrors config.toml's top-level pre_launch key (task
	// 004, phase3j): the global launch hook, a shell command run in every
	// session's pane before that session's own launch argv, in addition to
	// (never instead of) that session's own pre_launch (store.Session/
	// CreateAgentInput's own field of that name). Empty is the common, valid
	// case of nothing configured. buildPaneCommand (internal/service/agent.go)
	// composes this with a session's own pre_launch, global first, joined by
	// shell `&&`.
	GlobalPreLaunch string
	// GlobalPostDestroy mirrors config.toml's top-level post_destroy key
	// (task 012, phase3j): the global teardown hook, a shell command run once
	// a session's pane is gone, in addition to (never instead of) that
	// session's own post_destroy (store.Session/CreateAgentInput's own field
	// of that name). Empty is the common, valid case of nothing configured.
	// Running this hook is not this task's own scope -- that is wired by a
	// later task.
	GlobalPostDestroy string
	// DeckExecutable and DeckHome are deck-owned launch facts supplied to
	// adapters for hook instrumentation. They are never persisted as user
	// launch arguments or session environment.
	DeckExecutable string
	DeckHome       string
	// DataRoot is the data root every profile nests under
	// (config.Settings.DataRoot): the value a pane's DECK_HOME carries
	// (SPEC §6.1), so _hook resolving DECK_PROFILE beneath it reaches this
	// profile's own database. DeckHome stays this profile's own root
	// (captures, history). Empty -- a fixture that never set it -- falls
	// back to DeckHome, which is the same value for the default profile.
	DataRoot string
	// Profile is the resolved profile name (SPEC §3.4, config.Settings'
	// own same-named field) this Service instance is running under --
	// DefaultProfile ("default") for the flat, unnamed layout, or the
	// positional/DECK_PROFILE name that won config.ResolveProfileName's
	// precedence otherwise. sessionContextEnv exports it as DECK_PROFILE
	// next to DECK_HOME (SPEC §6.1) on every launch, default included; an
	// unset (zero-value) Profile is treated the same as DefaultProfile
	// there, so a caller that never sets this field (e.g. an existing
	// test fixture) still sees the documented default rather than an
	// empty pane variable.
	Profile string

	// Shell overrides the user's $SHELL. It is primarily useful to embedded
	// callers; an empty value selects $SHELL, falling back to /bin/sh.
	Shell string

	// RecentCwdLimit is SPEC §6.5's [ui] recent_cwd_limit (default 5): how
	// many entries survive in the §11.7 directory history after a session's
	// cwd is promoted. It is caller-supplied, never assumed, so a zero value
	// means exactly what store.PromoteRecentCwd documents: keep nothing.
	RecentCwdLimit int

	// LeaseReleaser overrides the narrow store seam Resume uses to release a
	// launch lease once its attempt concludes (R75, issue #11); see
	// LaunchLeaseReleaser. Left nil -- true for every production caller and
	// every existing test, none of which set it -- Resume falls back to
	// Store itself, which already satisfies the interface. A test substitutes
	// a different implementation here to exercise the release-failure
	// fallback without touching any other store operation.
	LeaseReleaser LaunchLeaseReleaser
}

// promoteRecentCwd moves cwd to the front of the §11.7 directory history on
// session creation, resolving it to an absolute path first (store.
// PromoteRecentCwd requires one). Recent-directory history is explicitly
// not load-bearing (SPEC §4): a failure here must never turn a created
// session into a failed one, so it is swallowed rather than propagated.
func (s Service) promoteRecentCwd(ctx context.Context, cwd string) {
	if s.Store == nil || cwd == "" {
		return
	}
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return
	}
	_ = s.Store.PromoteRecentCwd(ctx, abs, s.RecentCwdLimit)
}

// resolveUserShell returns the absolute path of the shell a pane with no
// declared executable runs: Service.Shell when an embedded caller set one,
// else $SHELL, else /bin/sh.
//
// This is the ONE definition of that resolution (R111's no-two-copies rule).
// The `shell` adapter declares no executable (SPEC §5) and so produces no
// argv[0] of its own, which means every launcher -- CreateShell here,
// CreateAgent, and Resume -- asks this function instead, and a shell pane
// created can never disagree with the same shell pane resumed about which
// shell binary it is.
func (s Service) resolveUserShell() (string, error) {
	shell := s.Shell
	if shell == "" {
		shell = os.Getenv("SHELL")
	}
	if shell == "" {
		shell = "/bin/sh"
	}
	if !filepath.IsAbs(shell) {
		return "", fmt.Errorf("user shell %q must be an absolute path", shell)
	}
	return shell, nil
}

// paneArgv returns the argv a pane must exec for an adapter whose Launch or
// Resume produced argv: unchanged for an adapter that declares its own
// executable ("claude", "pi"), and with the empty leading executable slot
// filled by the resolved user shell for one that declares none (`shell`,
// SPEC §5). Every launch path goes through this, so "who supplies the shell
// binary" has exactly one answer for create and resume alike, and no copy of
// that resolution can drift from the adapter's declaration (R111).
func (s Service) paneArgv(caps agent.Caps, argv []string) ([]string, error) {
	if caps.Executable != "" {
		return argv, nil
	}
	shell, err := s.resolveUserShell()
	if err != nil {
		return nil, err
	}
	if len(argv) == 0 {
		return []string{shell}, nil
	}
	return append([]string{shell}, argv[1:]...), nil
}

// shellCreatePlan is what CreateShell resolves before it touches the store:
// the new session id, the user's shell, the captured PATH and the creation
// timestamp.
type shellCreatePlan struct {
	id           string
	shell        string
	capturedPath string
	now          int64
}

// CreateShell creates the durable row before starting its one-pane private
// tmux session. A failed tmux launch is represented as an error row plus a
// transition event, rather than leaving a misleading "starting" row behind.
func (s Service) CreateShell(ctx context.Context, input ShellCreateInput) (store.Session, error) {
	// Every create stores the sanitised name (SPEC §3.2, R458), whichever
	// caller built the input.
	input.Name = agent.StoredName(input.Name)
	plan, err := s.planShellCreate(input)
	if err != nil {
		return store.Session{}, err
	}
	session, err := s.insertShellRow(ctx, input, plan)
	if err != nil {
		return session, err
	}
	paneCommand, launchEnv, err := s.buildShellLaunch(session, input, plan)
	if err != nil {
		return s.launchFailed(ctx, session, err)
	}
	if err := s.startShellPane(ctx, session, paneCommand, launchEnv); err != nil {
		return s.launchFailed(ctx, session, err)
	}
	session.StatusSource = "tmux"
	return session, nil
}

// planShellCreate validates the create input and resolves everything that can
// refuse a shell create before the durable row exists.
func (s Service) planShellCreate(input ShellCreateInput) (shellCreatePlan, error) {
	if err := s.checkShellCreate(input); err != nil {
		return shellCreatePlan{}, err
	}
	id, err := s.IDs.UUID()
	if err != nil {
		return shellCreatePlan{}, fmt.Errorf("generate shell session id: %w", err)
	}
	shell, err := s.resolveUserShell()
	if err != nil {
		return shellCreatePlan{}, err
	}
	capturedPath := os.Getenv("PATH")
	if capturedPath == "" {
		return shellCreatePlan{}, errors.New("PATH is required to create a shell session")
	}
	return shellCreatePlan{id: id, shell: shell, capturedPath: capturedPath, now: s.Clock.Now().UnixMilli()}, nil
}

// checkShellCreate rejects a create whose collaborators or required input
// fields are missing.
func (s Service) checkShellCreate(input ShellCreateInput) error {
	if s.Store == nil || s.Audit == nil || s.Clock == nil || s.IDs == nil {
		return errors.New("shell creation requires store, audit logger, clock, and id generator")
	}
	if input.Name == "" || input.CWD == "" {
		return errors.New("shell session name and working directory are required")
	}
	return nil
}

// insertShellRow writes the durable "starting" row and its first audit
// transition. Once the row exists, a failure still returns it so the caller can
// report the created session.
func (s Service) insertShellRow(ctx context.Context, input ShellCreateInput, plan shellCreatePlan) (store.Session, error) {
	// SPEC §9.2 (R77): if this name (or its slug) is held only by a
	// tombstoned row, CreateSession reaps that row inside its own
	// transaction. Note the holders now, remove their files only after that
	// commit -- a create that is refused must leave them untouched.
	reapedHolders, err := s.tombstonedNameHolders(ctx, input.Name)
	if err != nil {
		return store.Session{}, err
	}
	session, err := s.Store.CreateSession(ctx, store.CreateSessionInput{
		ID: plan.id, Name: input.Name, CWD: filepath.Clean(input.CWD), Agent: "shell", CapturedPath: plan.capturedPath,
		Status: "starting", StatusSource: "user", StatusAt: plan.now, CreatedAt: plan.now, NameSource: input.NameSource,
		PreLaunch: input.PreLaunch, PostDestroy: input.PostDestroy, GroupID: input.GroupID,
		EventHookEnabled: input.EventHookEnabled, EventHookEvents: input.EventHookEvents,
	})
	if err != nil {
		return store.Session{}, fmt.Errorf("create durable shell session: %w", err)
	}
	if err := s.reapedHolderFiles(ctx, reapedHolders); err != nil {
		return session, fmt.Errorf("clean up the session reaped by reusing name %q: %w", input.Name, err)
	}
	s.promoteRecentCwd(ctx, session.CWD)
	if err := s.Audit.Transition(session.ID, "starting"); err != nil {
		return session, fmt.Errorf("audit starting shell session %q: %w", session.Name, err)
	}
	return session, nil
}

// buildShellLaunch assembles the pane command and environment for a shell
// session. Its errors are already wrapped for launchFailed.
func (s Service) buildShellLaunch(session store.Session, input ShellCreateInput, plan shellCreatePlan) ([]string, map[string]string, error) {
	// Route the shell adapter through the same applyInstrumentation call
	// every other launch path uses (CreateAgent, Resume), even though
	// Shell.Instrument always returns nil (SPEC §8.1: shell has no agent
	// hook source) -- this keeps CreateShell on the identical
	// applyInstrumentation-then-session-context sequence rather than a
	// second, drifting copy of it. s.Agents is nil-tolerant (only agent
	// creation requires it), so this falls back to constructing the
	// adapter directly when no registry was supplied.
	shellAdapter, ok := agent.Adapter(nil), false
	if s.Agents != nil {
		shellAdapter, ok = s.Agents.Lookup("shell")
	}
	if !ok {
		shellAdapter = agent.NewShell()
	}
	launchInput := agent.LaunchInput{
		CWD: session.CWD, DeckExecutable: s.DeckExecutable, DeckSessionID: session.ID, DeckHome: s.DeckHome,
	}
	// SPEC §6.1/§6.3: resolveLaunchEnv is the single definition of the
	// PATH-resolution layers (captured_path, then config.toml's [env],
	// then the session's own env, highest priority) -- CreateAgent and
	// Resume both build launchEnv through it and CreateShell now does too,
	// rather than a second, drifting copy that only ever saw input.Env.
	launchEnv := s.resolveLaunchEnv(plan.capturedPath, input.Env)
	argv := []string{plan.shell}
	argv, launchEnv, err := applyInstrumentation(shellAdapter, launchInput, argv, launchEnv)
	if err != nil {
		return nil, nil, fmt.Errorf("instrument shell session %q: %w", session.Name, err)
	}
	// SPEC §6.1 (R104): deck's own session context is merged last, above
	// the instrumentation adapter's own -- last here too, even though
	// Shell's own instrumentation never adds anything, so a shell pane
	// carries the same nine variables a claude pane does.
	for key, value := range s.sessionContextEnv(session, LaunchKindCreate) {
		launchEnv[key] = value
	}
	// SPEC §6.5: the global pre_launch composes with this session's own --
	// both run, global first, joined so the global hook's failure
	// short-circuits the session hook and the shell (§9.1's fail-closed
	// launch) -- through the same buildPaneCommand CreateAgent and Resume
	// use, rather than handing tmux the bare shell argv unwrapped. The
	// session hook passed here is the same string persisted in the row's
	// pre_launch column above, so the hook a shell create ran is exactly the
	// one its later r/R re-runs through Resume. login_shell is not a
	// ShellCreateInput field (a shell session's argv already is the user's
	// shell), so this path never asks for the -lc wrapper.
	paneCommand, err := buildPaneCommand(s.GlobalPreLaunch, input.PreLaunch, false, argv)
	if err != nil {
		return nil, nil, fmt.Errorf("build pane command for shell session %q: %w", session.Name, err)
	}
	return paneCommand, launchEnv, nil
}

// startShellPane starts the tmux pane, writes its launch audit record and
// marks the row launch-ready. Its errors are already wrapped for launchFailed.
func (s Service) startShellPane(ctx context.Context, session store.Session, paneCommand []string, launchEnv map[string]string) error {
	if _, err := s.TMux.Create(ctx, tmux.Launch{Slug: session.Slug, CWD: session.CWD, Command: paneCommand, Env: launchEnv}); err != nil {
		return launchRefused(err)
	}
	if err := s.Audit.Launch(session.ID, paneCommand, launchEnv); err != nil {
		// The pane is not a successful deck launch if its required audit record
		// cannot be written, so remove it and leave an observable durable error.
		_ = s.TMux.Kill(ctx, session.Slug)
		return fmt.Errorf("audit shell launch %q: %w", session.Name, err)
	}
	// A user-sourced starting row is still being launched and must not be
	// mistaken for a disappeared pane by another live deck client. Once tmux
	// and its launch audit are both complete, mark that same visible state as
	// tmux-observed so reconciliation may safely own its liveness.
	if err := s.Store.UpdateSessionStatus(ctx, store.StatusUpdateInput{
		SessionID: session.ID, Status: "starting", Reason: "", Source: "tmux",
		At: s.Clock.Now().UnixMilli(), EventKind: "launch.ready",
	}); err != nil {
		return fmt.Errorf("record ready shell session %q: %w", session.Name, err)
	}
	if err := s.Audit.Transition(session.ID, "launch.ready"); err != nil {
		return fmt.Errorf("audit ready shell session %q: %w", session.Name, err)
	}
	return nil
}

// launchRefused is the failure cause of a pane tmux did not start. It names
// neither the session nor its kind: both are env values the launch carried, so
// they stay out of the error and the status reason (SPEC §6.4).
func launchRefused(err error) error {
	return fmt.Errorf("launch session: %w", err)
}

func (s Service) launchFailed(ctx context.Context, session store.Session, cause error) (store.Session, error) {
	if s.Clock == nil {
		return session, fmt.Errorf("%w (cannot record launch failure without clock)", cause)
	}
	if err := s.Store.UpdateSessionStatus(ctx, store.StatusUpdateInput{
		SessionID: session.ID, Status: "error", Reason: cause.Error(), Source: "tmux", At: s.Clock.Now().UnixMilli(), EventKind: "launch.failed",
	}); err != nil {
		return session, fmt.Errorf("%w (also record launch failure: %w)", cause, err)
	}
	if err := s.Audit.Transition(session.ID, "launch.failed"); err != nil {
		return session, fmt.Errorf("%w (also audit launch failure: %w)", cause, err)
	}
	return session, cause
}
