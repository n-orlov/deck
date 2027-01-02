// Package agent defines session-agent adapters and their registry.
//
// An adapter declares, up front, what it can honestly do: which permission
// profiles it supports, whether it accepts a caller-assigned conversation
// id, and whether it can be resumed at all (SPEC §8). internal/tui and
// internal/service consume adapters only through this interface and the
// Registry lookup below, so adding a new agent kind never requires a change
// under internal/tui.
package agent

import (
	"fmt"
	"sort"
)

// Caps declares what an adapter can honestly do. It is queried, never
// assumed: a caller must not ask an adapter for a profile or an
// assigned-id behaviour it did not declare here.
type Caps struct {
	// Profiles lists the permission profiles this adapter supports, using
	// the SPEC §5 names ("safe", "plan", "edits", "yolo"). An adapter that
	// has no notion of permission profiles at all (e.g. shell) reports a
	// nil/empty slice.
	Profiles []string
	// AssignsConversationID reports whether the adapter accepts a
	// caller-assigned conversation id (deck mints one and passes it in),
	// as opposed to minting its own or having none at all.
	AssignsConversationID bool
	// Resumable reports whether Resume is meaningful for this adapter at
	// all. A shell has no conversation to resume.
	Resumable bool
	// FreshRelaunchWhenLocked reports that FreshRelauncher.RelaunchFresh
	// also applies to a row locked to its conversation (SPEC §9.1): the
	// relaunch keeps the locked id either way, so starting it again under
	// that id is what the lock asks for. false (the zero value, which
	// claude declares) means a locked row is always resumed.
	FreshRelaunchWhenLocked bool
	// HasTranscript declares whether this adapter has any transcript
	// convention at all. false (shell) means TranscriptPaths must always
	// decline outright: there is no notion of a transcript to locate, as
	// opposed to true (claude, pi) where TranscriptPaths may still decline
	// per-call because none could actually be located (missing HOME,
	// missing project directory, no matching file) -- see
	// docs/reports/phase3-findings.md's provenance section for the exact,
	// non-inferred convention each declares.
	HasTranscript bool
	// Executable is the executable name this adapter's Launch/Resume argv
	// starts with (argv[0]) -- "claude", "pi" -- declared once here so it
	// cannot drift from what those methods actually put in argv (SPEC
	// R111). An adapter with no executable to probe (shell) declares the
	// empty string, which callers must treat as "always available": there
	// is nothing to look up on PATH.
	Executable string
	// TranscriptEnvKeys names the session environment keys (SPEC §6.1's
	// layering: server env -> config [env] -> session env, exactly what
	// the `e` env editor shows) this adapter's own TranscriptPaths
	// convention needs resolved on its behalf. The caller (internal/tui)
	// never knows what these keys mean or why an adapter wants them --
	// it resolves each one through the session's own layering and hands
	// the results in via TranscriptInput.Env, keyed by the same name. An
	// adapter with no such need (pi, shell) declares nil/empty:
	// TranscriptInput.Env is never populated for it and it never consults
	// the field. This is what lets internal/tui stay agent-neutral --
	// adding a new adapter with its own transcript-location env need
	// never requires a change under internal/tui.
	TranscriptEnvKeys []string
	// RowBadge is an optional short word the session list's second line
	// shows for a session of this kind (SPEC §11.3). Empty -- the zero
	// value, and what claude, codex, pi and shell declare -- renders
	// nothing, so those kinds' rows are byte-identical to before; copilot
	// declares "copilot" (R220).
	RowBadge string
	// Name declares how this adapter's agent takes and reports a session
	// name (SPEC §8, R249). The zero value claims nothing: no launch name,
	// no auto-title, no push, no observation.
	Name NameCaps
	// InitialMessage declares how this adapter takes the message a session is
	// created with (SPEC §8, R433): InitialMessageArgv puts it on the launch
	// command line, InitialMessageTyped has deck type it once the pane is
	// ready. Every kind declares one.
	InitialMessage InitialMessage
	// BracketedPaste reports whether the agent's input line reads a bracketed
	// paste as one insertion, so deck may wrap typed multi-line text in it.
	// An adapter that does not declare it is typed single-line text only.
	BracketedPaste bool
	// WaitingFromPane declares an agent with no hook that says it is waiting
	// (R498): every probing pass samples a starting or running row of this
	// kind, and a waiting verdict is applied even over a hook's still-fresh
	// running. No other verdict is treated differently.
	WaitingFromPane bool
	// ProbeBeforeSend declares an agent whose pane `-ctl send` probes once,
	// while it holds the pane and straight before typing: a waiting verdict
	// refuses the send, whatever status the row holds. Any other kind is judged
	// by its dialog detector and composer reader.
	ProbeBeforeSend bool
}

// InitialMessage is how an adapter takes the message a session is created with.
type InitialMessage string

// The two ways an adapter takes an initial message.
const (
	// InitialMessageArgv: the message rides on the launch argv, for that
	// launch only (LaunchInput.InitialMessage); Resume never carries one.
	InitialMessageArgv InitialMessage = "argv"
	// InitialMessageTyped: the launch argv carries no message; deck types it.
	InitialMessageTyped InitialMessage = "typed"
)

// SupportsProfile reports whether p is one of the profiles Caps declares.
func (c Caps) SupportsProfile(p string) bool {
	for _, have := range c.Profiles {
		if have == p {
			return true
		}
	}
	return false
}

// ResolveProfile resolves a requested permission profile against what this
// adapter honestly declares. If requested is supported, it is returned
// unchanged with degraded=false. If it is not supported, ResolveProfile
// falls back to "safe" (the most restrictive profile) and reports
// degraded=true along with a human-readable reason a caller can surface to
// the user (SPEC §5) rather than silently pretending the requested profile
// was honoured.
func (c Caps) ResolveProfile(kind, requested string) (resolved string, degraded bool, reason string) {
	if c.SupportsProfile(requested) {
		return requested, false, ""
	}
	return "safe", true, fmt.Sprintf("%s does not support permission profile %q; falling back to safe", kind, requested)
}

// LaunchInput carries what an adapter needs to build a launch argv. It is
// deliberately independent of internal/store so this package has no
// dependency on the persistence layer; internal/service adapts a stored
// session into this shape.
type LaunchInput struct {
	// CWD is the session's working directory.
	CWD string
	// ConversationID is the id deck assigned before launch, when the
	// adapter's Caps.AssignsConversationID is true. Empty otherwise.
	ConversationID string
	// Profile is the requested permission profile (SPEC §5 name), already
	// resolved/degraded by the caller if the adapter does not support it.
	Profile string
	// ExtraArgs are additional launch_args from the session row, appended
	// verbatim after the adapter's own argv.
	ExtraArgs []string
	// DeckExecutable is the absolute path to the running deck binary. Hook
	// commands embed this path rather than relying on the pane's PATH.
	DeckExecutable string
	// DeckSessionID is deck's row identity, which may differ from the agent's
	// conversation id. It is the fallback identity supplied to hook processes.
	DeckSessionID string
	// LaunchGeneration is the per-launch discriminator minted by the launch
	// lease this launch holds (store.LaunchLeaseResult.LaunchGeneration,
	// issue #11 R74). Empty when the launch took no lease, in which case no
	// generation is exported at all rather than an empty one: an absent
	// variable is honestly "this launch has no token", while
	// DECK_LAUNCH_GENERATION="" would look like a token that failed to match.
	LaunchGeneration string
	// DeckHome is the resolved data root whose state database receives hooks.
	DeckHome string
	// Name is the session name an adapter passes to its agent at launch, when
	// its Caps.Name.LaunchName says it can. Empty means pass no name: deck
	// fills it only from a row whose name_source is 'user', so a derived or
	// harness name (or a blank one) never reaches the agent and never
	// suppresses the agent's own auto-title (R250).
	Name string
	// InitialMessage is the message this one launch starts the conversation
	// with, honoured only when Caps.InitialMessage is InitialMessageArgv. It
	// is never persisted and has no counterpart in ResumeInput: a resume
	// never sends it again. Empty means no message.
	InitialMessage string
}

// LaunchGenerationEnv names the pane environment variable carrying the
// per-launch generation token (issue #11, R74). It is exported so the launcher
// that writes it and the hook entrypoint that reads it back cannot drift apart:
// a typo on either side would silently look like "this hook has no token".
const LaunchGenerationEnv = "DECK_LAUNCH_GENERATION"

// ResumeInput carries what an adapter needs to build a resume argv.
type ResumeInput struct {
	CWD            string
	ConversationID string
	Profile        string
	ExtraArgs      []string
	// Name is the session name to pass on a resume, with LaunchInput.Name's
	// meaning: empty means pass no name.
	Name string
}

// TranscriptInput carries what an adapter needs to locate its own
// transcript file for a conversation. It is deliberately independent of
// internal/store, mirroring LaunchInput/ResumeInput.
type TranscriptInput struct {
	// Done, when non-nil, is closed by the caller to stop a transcript read in
	// progress: LastAssistantMessage then returns ErrTranscriptReadStopped
	// promptly, between the windows, chunks and lines it works through.
	Done <-chan struct{}
	// Home is the resolved $HOME to search under. An adapter whose
	// Capabilities().HasTranscript is false ignores this entirely.
	Home string
	// CWD is the session's working directory, used by adapters whose
	// convention keys the transcript location by cwd.
	CWD string
	// ConversationID is the conversation id to locate.
	ConversationID string
	// Env carries the resolved values of exactly the session environment
	// keys this adapter's own Capabilities().TranscriptEnvKeys named,
	// keyed by the same key name, resolved by the caller from the
	// session's own §6.1 env layering (server env -> config [env] ->
	// session env) -- never from this process's own ambient environment,
	// which could belong to a different session's override entirely. An
	// adapter that declares no TranscriptEnvKeys (pi, shell) never
	// consults this field and the caller never populates it for that
	// adapter. A key with no override at any layer is simply absent (or
	// maps to the empty string); each adapter's own TranscriptPaths
	// documents what it does in that case.
	Env map[string]string
}

// FreshRelauncher is an optional interface of an adapter whose agent writes no
// transcript until its first message, so a conversation that never received
// one cannot be resumed (R207). RelaunchFresh reports whether a relaunch of
// the conversation in must use Launch on the same conversation id instead of
// Resume; an agent that mints its own id answers true for a row that has none,
// which Launch then starts plainly (R486). An adapter that does not implement it is always resumed.
type FreshRelauncher interface {
	RelaunchFresh(in TranscriptInput) bool
}

// RelaunchTranscriptFinder is an optional interface of an adapter whose agent
// can lose a conversation deck has seen a message in (R542). It is the other
// answer of the lookup RelaunchFresh makes: whether an entry that can be the
// transcript exists. A location that lookup does not search (the agent's
// config is relocated, the home directory is unknown) and a failed lookup
// answer false to both.
type RelaunchTranscriptFinder interface {
	FreshRelauncher
	RelaunchTranscriptExists(in TranscriptInput) bool
}

// ConversationHolder is implemented by an adapter whose agent can be told to
// keep its conversations somewhere TranscriptPaths does not look.
// HoldsConversation reports whether the agent, started with in's environment,
// has a transcript of the conversation (R572).
type ConversationHolder interface {
	HoldsConversation(in TranscriptInput) bool
}

// MintsOwnConversationID reports a resumable agent that mints its own
// conversation id (codex): a row of it holds none until the agent reports one,
// and a row left with none when its process has ended never had a conversation,
// so it is relaunched plainly (R486).
func (c Caps) MintsOwnConversationID() bool {
	return c.Resumable && !c.AssignsConversationID
}

// EnvDefaulter is an optional interface of an adapter whose every launch sets
// variables unless the session's own environment already sets them (agy's
// self-update switch).
type EnvDefaulter interface {
	DefaultEnv() map[string]string
}

// ProfileAuditor is an optional interface of an adapter whose agent can run
// with a more permissive profile than deck launched it with (Copilot's own
// settings can turn on Allow All). AuditProfile compares the profile deck
// launched with and the sampled pane; a non-empty reason says the live profile
// is more permissive than launched, in words fit for the detail pane's
// `degraded:` line. An adapter that does not implement it is never audited.
type ProfileAuditor interface {
	AuditProfile(profile, pane string) (reason string)
}

// Adapter is implemented by each supported agent kind. It declares its
// capabilities and turns launch/resume requests into argv — it never runs
// anything itself; internal/service is responsible for the pane.
type Adapter interface {
	// Kind is the stable, lowercase identifier used in config and the
	// store (e.g. "claude", "pi", "shell").
	Kind() string
	// Capabilities declares what this adapter honestly supports.
	Capabilities() Caps
	// Launch returns the argv to start a fresh conversation.
	Launch(in LaunchInput) (argv []string, err error)
	// Resume returns the argv to resume an existing conversation. Callers
	// must not call this when Capabilities().Resumable is false.
	Resume(in ResumeInput) (argv []string, err error)
	// Instrument returns per-process argv and environment additions. It is a
	// pure function: adapters never write settings files or mutate user env.
	Instrument(in LaunchInput) (argv []string, env map[string]string)
	// Probe classifies captured pane text into a sampled status verdict. An
	// empty status means the adapter cannot justify a verdict from these bytes.
	Probe(pane string) (status, reason string)
	// TranscriptPaths attempts to locate this adapter's own transcript file
	// for the given conversation, following exactly the convention recorded
	// in docs/reports/phase3-findings.md's provenance section -- it is a
	// declared capability, never an inferred path. ok=false is an explicit
	// "cannot locate" result, returned both when Capabilities().HasTranscript
	// is false (the adapter has no notion of a transcript at all) and when
	// it does but none could actually be located this time (missing Home,
	// missing project directory, no matching file) -- never an error, and
	// never a guess: a caller (kill/delete/reap) must still succeed with no
	// transcript found.
	TranscriptPaths(in TranscriptInput) (path string, ok bool)
}

// Registry looks adapters up by kind. The zero value is not usable; use
// NewRegistry.
type Registry struct {
	adapters map[string]Adapter
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{adapters: make(map[string]Adapter)}
}

// Register adds (or replaces) the adapter under its own Kind().
func (r *Registry) Register(a Adapter) {
	r.adapters[a.Kind()] = a
}

// Lookup returns the adapter registered for kind, and whether it was found.
func (r *Registry) Lookup(kind string) (Adapter, bool) {
	a, ok := r.adapters[kind]
	return a, ok
}

// Require is Lookup that reports a missing kind with the one diagnostic every
// surface that names an agent kind shares -- the create service, resume, the
// `deck new` command line and the config file's agent key -- so an unknown
// kind reads identically wherever it was written.
func (r *Registry) Require(kind string) (Adapter, error) {
	a, ok := r.adapters[kind]
	if !ok {
		return nil, UnknownKindError(kind)
	}
	return a, nil
}

// UnknownKindError is the error for an agent kind no adapter is registered
// under.
func UnknownKindError(kind string) error {
	return fmt.Errorf("unknown agent kind %q", kind)
}

// Kinds returns a stable, sorted list of every registered kind.
func (r *Registry) Kinds() []string {
	kinds := make([]string, 0, len(r.adapters))
	for k := range r.adapters {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	return kinds
}
