package service

import (
	"context"
	"fmt"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

// Event kinds a rename push writes (SPEC §8 "Pushing a rename").
const (
	// EventHarnessRenameRefused records a push deck declined to send, with the reason.
	EventHarnessRenameRefused = "harness_rename_refused"
	// EventHarnessRenameFailed records a push that was sent or attempted and not confirmed.
	EventHarnessRenameFailed = "harness_rename_failed"
)

// pushConfirmTimeout is how long a pushed name may stay pending before the
// push is declared failed.
const pushConfirmTimeout = 30 * time.Second

// PanePort is the pane access a rename push needs: the visible screen (to
// look for a focused dialog) and the keystroke plan send. nil on Service
// means the real tmux client.
type PanePort interface {
	Screen(ctx context.Context, slug string) (string, error)
	SendPlan(ctx context.Context, slug string, plan []string) error
}

// panePinner is a PanePort that can hold on to the pane a slug names now, so
// that one attempt reads and types one pane only.
type panePinner interface {
	Pin(ctx context.Context, slug string) (PanePort, error)
}

type tmuxPanePort struct{ s Service }

func (p tmuxPanePort) Pin(ctx context.Context, slug string) (PanePort, error) {
	pane, ok, err := p.s.TMux.PreviewPane(ctx, slug)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("session %q has no live pane", slug)
	}
	return pinnedPane{p.s, pane.ID, pane.Width}, nil
}

// pinnedPane is one tmux pane, whatever its session is called.
type pinnedPane struct {
	s     Service
	id    string
	width int
}

// Width is the pane's width in columns when it was pinned.
func (p pinnedPane) Width() int { return p.width }

// ID is the pane's tmux id.
func (p pinnedPane) ID() string { return p.id }

// paneID is the id of the pane a port is pinned to, "" when it does not say.
func paneID(port PanePort) string {
	if pinned, ok := port.(interface{ ID() string }); ok {
		return pinned.ID()
	}
	return ""
}

// LastInput is what is known of a person's input to the pane, and the present
// Unix second, read after it.
func (p pinnedPane) LastInput(ctx context.Context) (input tmux.PaneInput, now int64, err error) {
	input, err = p.s.TMux.PaneLastInput(ctx, p.id)
	return input, time.Now().Unix(), err
}

// inputReader is a PanePort that knows when a person last typed into its pane.
type inputReader interface {
	LastInput(ctx context.Context) (input tmux.PaneInput, now int64, err error)
}

// lastInput reads a port's last input. now is 0 for a port that cannot tell or
// a failed read: a command typed or found then is never provably deck's own.
func lastInput(ctx context.Context, port PanePort) (input tmux.PaneInput, now int64) {
	reader, ok := port.(inputReader)
	if !ok {
		return tmux.PaneInput{}, 0
	}
	input, now, err := reader.LastInput(ctx)
	if err != nil {
		return tmux.PaneInput{}, 0
	}
	return input, now
}

// paneWidth is the width of the pane a port reads, 0 when it does not say.
func paneWidth(port PanePort) int {
	if sized, ok := port.(interface{ Width() int }); ok {
		return sized.Width()
	}
	return 0
}

func (p pinnedPane) Screen(ctx context.Context, _ string) (string, error) {
	screen, err := p.s.TMux.CapturePane(ctx, p.id, tmux.CaptureOptions{StartLine: "0", EndLine: "-", IncludeEscapeSequences: true})
	return string(screen), err
}

func (p pinnedPane) SendPlan(ctx context.Context, _ string, plan []string) error {
	return p.s.TMux.SendKeyPlanToPane(ctx, p.id, plan)
}

func (p tmuxPanePort) Screen(ctx context.Context, slug string) (string, error) {
	capture, err := p.s.TMux.CapturePreview(ctx, slug)
	if err != nil || !capture.Live {
		return "", err
	}
	return string(capture.Bytes), nil
}

func (p tmuxPanePort) SendPlan(ctx context.Context, slug string, plan []string) error {
	return p.s.TMux.SendKeyPlan(ctx, slug, plan)
}

func (s Service) panePort() PanePort {
	if s.NamePane != nil {
		return s.NamePane
	}
	return tmuxPanePort{s}
}

// PushResult is what a rename push did, for the caller to surface. Note is
// the footer note: empty when there is nothing to say.
type PushResult struct {
	// Sent reports whether the keystroke plan was sent to the running agent.
	Sent bool
	// Note names the reason a push was refused or failed, or says it was sent.
	Note string
}

// RenameAndPush is Rename followed by the push of the new name into a running
// harness whose adapter declares PushRename=sendkeys. The rename itself
// always stands; a refused or failed push is reported in the result and never
// as an error.
func (s Service) RenameAndPush(ctx context.Context, sessionID, newName string) (store.Session, PushResult, error) {
	newName = s.harnessRenameName(ctx, sessionID, newName)
	session, err := s.Rename(ctx, sessionID, newName)
	if err != nil {
		return session, PushResult{}, err
	}
	result := s.pushRename(ctx, session)
	updated, err := s.Store.GetSession(ctx, sessionID)
	if err != nil {
		return session, result, nil
	}
	return updated, result, nil
}

// harnessRenameName resolves a deck rename that is destined for a harness (a
// non-shell row whose adapter takes a pushed name, with adoption on, running or
// not: a stopped row takes it at its next launch) the way an adopted title is
// resolved: a name or slug another row holds gets the first free -2, -3, ...
// suffix instead of a refusal (SPEC §8). The slug, and so the tmux identity,
// is never touched. Any other row keeps Rename's own refusal, and a blank or
// unknown row is left for Rename to refuse.
func (s Service) harnessRenameName(ctx context.Context, sessionID, newName string) string {
	trimmed := agent.StoredName(newName)
	if s.Store == nil || trimmed == "" || sessionID == "" {
		return newName
	}
	session, err := s.Store.GetSession(ctx, sessionID)
	if err != nil {
		return newName
	}
	if _, ok := s.pushAdapter(session); !ok || !s.adoptionOn(session) {
		return newName
	}
	unique, err := s.uniqueAdoptedName(ctx, sessionID, trimmed)
	if err != nil {
		return newName
	}
	return unique
}

// pushStatusRefusals names why a status other than idle or running cannot
// take a push.
var pushStatusRefusals = map[string]string{
	"waiting":  "the harness is waiting for an answer, so a keystroke would land in its prompt",
	"starting": "the harness is still starting, so it would swallow the keystrokes",
	"error":    "the harness is in an error state",
}

// pushRename decides and performs the push for a just-renamed row. A shell and
// an adapter whose caps do not claim PushRename=sendkeys send nothing and say
// nothing. A push that is kept until it lands (keepsDue) is due from here on,
// a stopped row included; any other stopped row takes the name at its next
// launch.
func (s Service) pushRename(ctx context.Context, session store.Session) PushResult {
	adapter, ok := s.pushAdapter(session)
	if !ok || !s.adoptionOn(session) {
		return PushResult{}
	}
	kept := keepsDue(adapter)
	if session.Status == "stopped" && !kept {
		return PushResult{}
	}
	pushed, ok := agent.SanitisePushName(session.Agent, session.Name)
	if !ok {
		return s.refusePush(ctx, session, "the name is empty once cleaned for "+session.Agent)
	}
	if kept {
		return s.pushKept(ctx, adapter, session, pushed)
	}
	if result, done := s.pushThroughControl(ctx, adapter, session, pushed); done {
		return result
	}
	if reason := s.pushRefusal(ctx, adapter, session); reason != "" {
		return s.refusePush(ctx, session, reason)
	}
	return s.sendRename(ctx, adapter, session, pushed)
}

// sendRename builds the adapter's keystroke plan for the already-sanitised
// name and sends it. A send that fails records harness_rename_failed and
// leaves deck's name alone.
func (s Service) sendRename(ctx context.Context, adapter agent.Adapter, session store.Session, pushed string) PushResult {
	keys, ok := agent.PushName(adapter, agent.NamePushInput{Name: pushed})
	if !ok {
		return s.refusePush(ctx, session, "the "+session.Agent+" adapter declined to build a rename")
	}
	// A pushed name is a sent one before any key goes out, so a fast echo is
	// never taken for a rename typed in the agent.
	s.noteSentName(ctx, adapter, session.ID, pushed)
	if err := s.panePort().SendPlan(ctx, session.Slug, keys); err != nil {
		s.forgetSentName(ctx, adapter, session.ID, pushed)
		return s.failPush(ctx, session, fmt.Sprintf("the keystrokes could not be sent: %v", err))
	}
	s.markPending(ctx, adapter, session, pushed)
	return PushResult{Sent: true, Note: "rename sent to " + session.Agent}
}

// sentForm is a sent name as an observation of it will read, "" for an adapter
// that reports no name back.
func sentForm(adapter agent.Adapter, sent string) string {
	if !adapter.Capabilities().Name.ClaimsRead() {
		return ""
	}
	return agent.SanitiseHarnessName(sent)
}

// noteSentName records a name given to the agent, in the form an observation
// of it will have. An adapter that reports no name back never echoes one.
func (s Service) noteSentName(ctx context.Context, adapter agent.Adapter, sessionID, sent string) {
	if form := sentForm(adapter, sent); form != "" {
		_ = s.Store.AddSentName(ctx, sessionID, form)
	}
}

// forgetSentName takes back a name of which nothing was sent.
func (s Service) forgetSentName(ctx context.Context, adapter agent.Adapter, sessionID, sent string) {
	if form := sentForm(adapter, sent); form != "" {
		_ = s.Store.RemoveSentName(ctx, sessionID, form)
	}
}

func (s Service) pause(ctx context.Context, d time.Duration) error {
	if s.Pause != nil {
		return s.Pause(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// pushThroughControl hands the name to an adapter's control channel (Pi's
// control file, SPEC §8.3) when it has one open. It types nothing, so neither
// the status gate nor the dialog check applies. done=false means the channel
// is unavailable and the keystroke plan is the fallback.
func (s Service) pushThroughControl(ctx context.Context, adapter agent.Adapter, session store.Session, pushed string) (PushResult, bool) {
	s.noteSentName(ctx, adapter, session.ID, pushed)
	delivered, err := agent.PushControl(adapter, agent.ControlPushInput{DeckHome: s.DeckHome, ConversationID: session.ConversationID, Name: pushed})
	if err != nil || !delivered {
		s.forgetSentName(ctx, adapter, session.ID, pushed)
	}
	if err != nil {
		return s.failPush(ctx, session, fmt.Sprintf("the control file could not be written: %v", err)), true
	}
	if !delivered {
		return PushResult{}, false
	}
	s.markPending(ctx, adapter, session, pushed)
	return PushResult{Sent: true, Note: "rename sent to " + session.Agent}, true
}

func (s Service) pushAdapter(session store.Session) (agent.Adapter, bool) {
	if s.Agents == nil || s.Store == nil || s.Clock == nil || session.Agent == "shell" {
		return nil, false
	}
	adapter, ok := s.Agents.Lookup(session.Agent)
	if !ok || !adapter.Capabilities().Name.ClaimsPush() {
		return nil, false
	}
	return adapter, true
}

// pushRefusal is the reason a push must not be sent now, or "" when it may be:
// status idle or running, no harness dialog focused and, for a prompt-gated
// adapter, the prompt ready. It never takes status starting: only the startup
// naming of a fresh row does (pushAttempt, SPEC §8.2).
func (s Service) pushRefusal(ctx context.Context, adapter agent.Adapter, session store.Session) string {
	gated := agent.IsPromptGate(adapter)
	if reason := pushStatusRefusal(session.Status, false); reason != "" {
		return reason
	}
	if !gated && !agent.IsDialogDetector(adapter) {
		return ""
	}
	return s.screenRefusal(ctx, adapter, session, gated)
}

// screenRefusal is pushRefusal's reading of the pane.
func (s Service) screenRefusal(ctx context.Context, adapter agent.Adapter, session store.Session, gated bool) string {
	screen, err := s.panePort().Screen(ctx, session.Slug)
	if err != nil {
		return "the pane could not be read to check for a focused dialog"
	}
	if agent.DialogFocused(adapter, screen) {
		return "a harness dialog is focused and would swallow the keystrokes"
	}
	if ready, _ := agent.PromptReady(adapter, screen); gated && !ready {
		return "the " + session.Agent + " prompt is not ready for typed text"
	}
	return ""
}

func pushStatusRefusal(status string, startupNaming bool) string {
	if status == "idle" || status == "running" || (status == "starting" && startupNaming) {
		return ""
	}
	if reason, known := pushStatusRefusals[status]; known {
		return fmt.Sprintf("status is %s: %s", status, reason)
	}
	return fmt.Sprintf("status is %s, not idle or running", status)
}

func (s Service) refusePush(ctx context.Context, session store.Session, reason string) PushResult {
	_ = s.Store.RecordSessionEvent(ctx, session.ID, EventHarnessRenameRefused, reason, s.Clock.Now().UnixMilli())
	return PushResult{Note: fmt.Sprintf("rename not pushed to %s: %s", session.Agent, reason)}
}

func (s Service) failPush(ctx context.Context, session store.Session, reason string) PushResult {
	_ = s.Store.RecordSessionEvent(ctx, session.ID, EventHarnessRenameFailed, reason, s.Clock.Now().UnixMilli())
	return PushResult{Note: fmt.Sprintf("rename of %s in %s failed: %s", session.Name, session.Agent, reason)}
}

// markPending holds the pushed name in pending_harness_name when the adapter
// can report a name back, so the observe path can recognise the echo of pushed
// (the name as sanitised for the harness). An
// adapter with no observation source can never confirm, so nothing is held.
func (s Service) markPending(ctx context.Context, adapter agent.Adapter, session store.Session, pushed string) {
	if !adapter.Capabilities().Name.ClaimsRead() {
		return
	}
	_ = s.Store.SetPendingHarnessName(ctx, session.ID, pushed, s.Clock.Now().UnixMilli())
}

// settlePush resolves a row's pushed name on a tick or hook. The observed echo
// of the name confirms the push and nothing is adopted. A pending name older
// than the timeout is a send that was not confirmed: a push that is kept stays
// due (SPEC §8, R538), any other ends with one harness_rename_failed event and
// is never sent again. A row that has stopped holds nothing pending.
func (s Service) settlePush(ctx context.Context, session store.Session) {
	s.settlePushWith(ctx, session, NameHint{})
}

// settlePushWith is settlePush for a hook that carried a hint.
func (s Service) settlePushWith(ctx context.Context, session store.Session, hint NameHint) {
	if session.PushDueName != "" {
		s.settleDuePush(ctx, session, hint)
		return
	}
	if rowIsTerminal(session) {
		_ = s.Store.ClearPendingHarnessName(ctx, session.ID)
		return
	}
	if s.observedName(ctx, session, hint, session.PendingHarnessName) {
		_ = s.Store.ClearPendingHarnessName(ctx, session.ID)
		return
	}
	age := s.Clock.Now().UnixMilli() - session.PendingHarnessNameAt
	if age < pushConfirmTimeout.Milliseconds() {
		return
	}
	reason := fmt.Sprintf("the harness did not report the name %q within %s; it was not retried", session.PendingHarnessName, pushConfirmTimeout)
	_ = s.Store.ClearPendingHarnessName(ctx, session.ID)
	_ = s.Store.RecordSessionEvent(ctx, session.ID, EventHarnessRenameFailed, reason, s.Clock.Now().UnixMilli())
}

// observedName reports whether the harness's own current name is want.
func (s Service) observedName(ctx context.Context, session store.Session, hint NameHint, want string) bool {
	want = agent.SanitiseHarnessName(want)
	if agent.SanitiseHarnessName(hint.SessionTitle) == want {
		return true
	}
	adapter, ok := s.Agents.Lookup(session.Agent)
	if !ok {
		return false
	}
	// A row with no conversation id yet (Codex before its first prompt) is
	// still read: the adapter itself refuses every source that needs a bound
	// id, so only the id-free pane title can answer.
	name, _, ok := agent.ReadName(adapter, s.nameProbe(ctx, adapter, session, hint))
	return ok && agent.SanitiseHarnessName(name) == want
}
