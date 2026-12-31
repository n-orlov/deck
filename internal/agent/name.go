package agent

import "time"

// NameLaunch says how an adapter hands deck's session name to its agent when
// it starts one (SPEC §8). The zero value is NameLaunchNone.
type NameLaunch string

const (
	// NameLaunchNone means the agent takes no name at launch.
	NameLaunchNone NameLaunch = "none"
	// NameLaunchFlag means a launch flag carries the name, on every launch and resume.
	NameLaunchFlag NameLaunch = "flag"
	// NameLaunchFlagNewSessionOnly means a launch flag carries the name for a new
	// conversation only, never for a resume.
	NameLaunchFlagNewSessionOnly NameLaunch = "flag_new_session_only"
	// NameLaunchSendKeysAfterReady means the name is typed into the running agent
	// once it is ready.
	NameLaunchSendKeysAfterReady NameLaunch = "sendkeys_after_ready"
	// NameLaunchExtension means an injected extension sets the name.
	NameLaunchExtension NameLaunch = "extension"
)

// NamePush says how a deck rename reaches a running agent. The zero value is
// NamePushNone.
type NamePush string

const (
	// NamePushNone means a running agent cannot be renamed from deck.
	NamePushNone NamePush = "none"
	// NamePushSendKeys means the adapter's PushName keystroke plan renames it.
	NamePushSendKeys NamePush = "sendkeys"
	// NamePushExtension means an injected extension renames it.
	NamePushExtension NamePush = "extension"
)

// Name observation sources an adapter may list in NameCaps.ObserveName.
const (
	ObserveHook       = "hook"
	ObservePaneTitle  = "pane_title"
	ObserveTranscript = "transcript"
	ObserveSQLite     = "sqlite"
	ObserveYAML       = "yaml"
	ObserveExtension  = "extension"
)

// NameCaps declares how an agent takes, generates, accepts and reports a
// session name. It is queried, never assumed: ReadName is asked only of an
// adapter whose ObserveName is non-empty, PushName only of one whose
// PushRename is NamePushSendKeys.
type NameCaps struct {
	// LaunchName says how the name reaches the agent at launch.
	LaunchName NameLaunch
	// AutoTitle reports whether the agent generates its own title.
	AutoTitle bool
	// PushRename says how a deck rename reaches a running agent.
	PushRename NamePush
	// ObserveName lists the sources the agent's current name can be read
	// from (the Observe* constants).
	ObserveName []string
}

// ClaimsRead reports whether the adapter declares any source ReadName can use.
func (c NameCaps) ClaimsRead() bool { return len(c.ObserveName) > 0 }

// ClaimsPush reports whether the adapter declares a keystroke-plan rename.
func (c NameCaps) ClaimsPush() bool { return c.PushRename == NamePushSendKeys }

// NameProbeInput identifies the conversation whose current harness name
// ReadName is asked for. It is independent of internal/store, like
// TranscriptInput.
type NameProbeInput struct {
	// Home is the resolved $HOME to search under.
	Home string
	// CWD is the session's working directory.
	CWD string
	// ConversationID is the conversation whose name is read. Always known:
	// deck never asks about a conversation it has not bound.
	ConversationID string
	// Env carries the resolved session environment values the adapter's
	// Caps.TranscriptEnvKeys named, as in TranscriptInput.Env.
	Env map[string]string
	// TranscriptPath is the transcript file the agent's own hook named
	// (Claude's transcript_path), or empty when no hook supplied one. An
	// adapter treats it as untrusted.
	TranscriptPath string
	// Answered, when not nil, is set by ReadName when the agent's own store
	// was read, whether or not it holds a name a person chose. A source that
	// could not be read, and a pane title, leave it unset.
	Answered *bool
	// Record, when not nil, is set by the ReadName of a TitleRecorder to the
	// record a chosen name came from.
	Record *TitleRecord
	// PaneTitle reads the agent's pane title (tmux #{pane_title}) when
	// called, or is nil when no pane is available. It is a func so the read
	// happens only for an adapter that falls back to it.
	PaneTitle func() string
}

// TitleRecord identifies one title record of an agent's own store: the file it
// is in, its byte offset there and a checksum of its title.
type TitleRecord struct {
	File   string
	Offset int64
	Sum    uint32
	// End is where a record that a second one of the same rename can follow
	// ends, the white space after it left out, or 0 for any other record.
	End int64
	// After is where the record before this one ended, for one that may be
	// such a second one: the read started at it, so the record before it was
	// not seen. It is 0 otherwise.
	After int64
}

// TitleRecorder is the optional interface of an adapter whose chosen names are
// records deck can tell apart, so a record read again is not a new observation
// (SPEC §8).
type TitleRecorder interface {
	RecordsTitles()
}

// FirstTitler is the optional interface of an adapter whose agent does not say
// whether it or a person set a name, and names a thread itself once. The first
// name of a conversation deck did not name is then a generated one (SPEC §8.2).
type FirstTitler interface {
	FirstTitleIsGenerated()
}

// NamePushInput carries the name a PushName keystroke plan renames to.
type NamePushInput struct {
	// Name is the already-sanitised new name; never blank.
	Name string
}

// NameReader is the optional interface of an adapter whose NameCaps claim an
// observation source. ReadName returns the agent's best current name for the
// conversation; explicit reports that the agent says a human chose it (as
// opposed to an auto-title); ok=false means no name could be read.
type NameReader interface {
	ReadName(in NameProbeInput) (name string, explicit bool, ok bool)
}

// NamePusher is the optional interface of an adapter whose PushRename is
// NamePushSendKeys. PushName returns the keystroke plan, one send-keys call
// per element, that renames the running agent; ok=false declines.
type NamePusher interface {
	PushName(in NamePushInput) (keys []string, ok bool)
}

// ReadName is the dispatcher every caller goes through: it asks a.ReadName
// only when a's caps claim an observation source, so an adapter that
// implements the method without claiming it is never called.
func ReadName(a Adapter, in NameProbeInput) (name string, explicit bool, ok bool) {
	reader, isReader := a.(NameReader)
	if !isReader || !a.Capabilities().Name.ClaimsRead() {
		return "", false, false
	}
	return reader.ReadName(in)
}

// PushName is ReadName's counterpart for the keystroke plan: it asks a.PushName
// only when a's caps declare PushRename=sendkeys.
func PushName(a Adapter, in NamePushInput) (keys []string, ok bool) {
	pusher, isPusher := a.(NamePusher)
	if !isPusher || !a.Capabilities().Name.ClaimsPush() {
		return nil, false
	}
	return pusher.PushName(in)
}

// DialogDetector is the optional interface of an adapter that can tell, from
// the text of its pane, that one of the harness's own dialogs (a permission
// prompt, a trust screen, a picker) has the keyboard focus. A deck rename is
// never pushed into a focused dialog, because the dialog swallows or
// misreads the keystrokes (SPEC §8 "Pushing a rename").
type DialogDetector interface {
	DialogFocused(screen string) bool
}

// DialogFocused is the dispatcher for DialogDetector: an adapter that does not
// implement it reports no dialog.
func DialogFocused(a Adapter, screen string) bool {
	detector, ok := a.(DialogDetector)
	return ok && detector.DialogFocused(screen)
}

// IsDialogDetector reports whether a can be asked about a focused dialog, so a
// caller reads the pane only when the answer can matter.
func IsDialogDetector(a Adapter) bool {
	_, ok := a.(DialogDetector)
	return ok
}

// PushPacer is the optional interface of an adapter whose rename needs a pause
// between the typed text and the final key: the harness's input handler treats
// text and an Enter arriving together as a paste, so the Enter would be typed
// into the line instead of submitting it. PushGap is that pause.
type PushPacer interface {
	PushGap() time.Duration
}

// PushGap is the dispatcher for PushPacer: zero means the whole plan is sent
// at once.
func PushGap(a Adapter) time.Duration {
	pacer, ok := a.(PushPacer)
	if !ok {
		return 0
	}
	return pacer.PushGap()
}

// ComposerClearer is the optional interface of an adapter whose rename plan
// does not itself begin by clearing the input line. ClearComposer is the keys
// that do; they are sent only over a command deck typed itself.
type ComposerClearer interface {
	ClearComposer() []string
}

// ClearComposer is the dispatcher for ComposerClearer: nil means that the plan
// clears the line.
func ClearComposer(a Adapter) []string {
	clearer, ok := a.(ComposerClearer)
	if !ok {
		return nil
	}
	return clearer.ClearComposer()
}

// PromptGate is the optional interface of an adapter that can tell, from the
// text of its pane, that the input prompt is empty and ready to take typed
// text. A rename is sent into such an adapter only when it reports ready, so a
// startup screen, a modal or a half-typed prompt is never typed into.
type PromptGate interface {
	PromptReady(screen string) bool
}

// IsPromptGate reports whether a gates a rename on its prompt being ready.
func IsPromptGate(a Adapter) bool {
	_, ok := a.(PromptGate)
	return ok
}

// PromptReady is the dispatcher for PromptGate: gated is false for an adapter
// that does not implement it, and ready is then meaningless.
func PromptReady(a Adapter, screen string) (ready, gated bool) {
	gate, ok := a.(PromptGate)
	if !ok {
		return false, false
	}
	return gate.PromptReady(screen), true
}
