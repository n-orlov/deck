package service

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

// Reconcile compares durable rows with deck's private tmux server. A missing
// tmux session is a stopped (and therefore resumable) session; reconciliation
// never launches a replacement. Each observed disappearance is recorded both
// in the store's event log and in the JSONL audit log.
func (s Service) Reconcile(ctx context.Context) error {
	return s.reconcile(ctx, 0)
}

// ReconcileWithProbes is the TUI-only reconciliation path. In addition to the
// same liveness observations as Reconcile, it samples eligible live agent panes
// whose last accepted verdict is at least staleAfter old. Hook callers must use
// Reconcile or ReconcileWithin instead so pane heuristics never enter the hook
// critical path.
func (s Service) ReconcileWithProbes(ctx context.Context, staleAfter time.Duration) error {
	if staleAfter <= 0 {
		return errors.New("probe stale_after must be positive")
	}
	if s.Agents == nil {
		return errors.New("probe reconciliation requires an agent registry")
	}
	return s.reconcile(ctx, staleAfter)
}

func (s Service) reconcile(ctx context.Context, staleAfter time.Duration) error {
	if s.Store == nil || s.Audit == nil || s.Clock == nil {
		return errors.New("reconciliation requires store, audit logger, and clock")
	}
	// Read durable intent before observing tmux. A resume atomically changes a
	// row to starting before it creates the pane; this ordering means a pass
	// racing that launch sees either the old stopped row (which is skipped) or
	// the newly-created pane. Listing tmux first could combine an old "absent"
	// snapshot with the later launch.ready row and falsely stop a successful
	// agent launch on another client.
	rows, err := s.Store.ListSessions(ctx)
	if err != nil {
		return fmt.Errorf("list durable sessions for reconciliation: %w", err)
	}
	live, err := s.TMux.List(ctx)
	if err != nil {
		return fmt.Errorf("list tmux sessions for reconciliation: %w", err)
	}
	liveByName := make(map[string]tmux.Session, len(live))
	for _, session := range live {
		liveByName[session.Name] = session
	}
	for _, session := range rows {
		if err := s.reconcileRow(ctx, session, liveByName, staleAfter); err != nil {
			return err
		}
	}
	return nil
}

// reconcileRow takes one durable row's verdict from the tmux snapshot: an
// absent session is recorded as gone, a dead non-zero pane is collected, and a
// live pane is repaired, promoted or probed.
func (s Service) reconcileRow(ctx context.Context, session store.Session, liveByName map[string]tmux.Session, staleAfter time.Duration) error {
	s.dropSwitchedOffPush(ctx, session)
	livePane, err := s.reconcileRowVerdict(ctx, session, liveByName, staleAfter)
	if err != nil || !livePane {
		return err
	}
	// The existing tick is also an adoption trigger (SPEC §8); never a new poll.
	s.adoptOnTick(ctx, session)
	// Only a running deck's tick (the probing one) types a due name again; a
	// hook's pass never does.
	if staleAfter > 0 {
		s.retryPush(ctx, session)
	}
	return nil
}

// reconcileRowVerdict is reconcileRow without the adoption trigger. livePane
// reports that the row's pane is present and not crashed, the one case in
// which the tick goes on to adoption.
func (s Service) reconcileRowVerdict(ctx context.Context, session store.Session, liveByName map[string]tmux.Session, staleAfter time.Duration) (livePane bool, err error) {
	observed, present := liveByName["deck_"+session.Slug]
	if !present {
		return false, s.recordSessionGone(ctx, session)
	}
	if pane, crashed := crashedPane(observed); crashed {
		return false, s.collectCrashedPane(ctx, session, pane)
	}
	if err := s.reconcileLivePane(ctx, session, observed, staleAfter); err != nil {
		return false, err
	}
	return true, nil
}

// rowIsTerminal marks the rows this pass takes no *liveness verdict* from. A
// user-sourced starting row is between the durable create and tmux launch;
// once launch observes tmux it changes the source to tmux. A stopped row has
// no return edge here, and a stored crash is terminal: collection deliberately
// removes its tmux session, but that absence must not turn the error into a
// clean stop.
//
// It deliberately does not suppress crashed-pane COLLECTION (#6). deck's
// server runs `remain-on-exit failed`, so a non-zero exit RETAINS the pane and
// its session; when a SessionEnd hook writes `stopped` in the same
// millisecond, a status-first short-circuit skipped the row before tmux was
// ever consulted, so the corpse was never captured, never killed, and held the
// session name against every later resume -- exactly the retention SPEC.md:547
// forbids. A dead pane is therefore collected on sight whatever the row says.
// Only the *status write* stays guarded, inside UpdateSessionStatus:
// first-writer-wins on pane_exit_status keeps an already-stored crash verdict
// and tail intact.
//
// An `error` row whose source is `tmux` or `user` (task 011, M9) is ALSO
// terminal here, for the absent-pane case specifically: launchFailed
// (resume.go/shell.go) writes exactly this shape for every one of SPEC §9.3's
// three named resume failures, none of which ever create a tmux session for
// this attempt -- so there is nothing for this pass to observe as "gone" that
// the row does not already claim; without it the specific, SPEC-mandated
// reason would be replaced by the generic "tmux session disappeared". A hook-
// or probe-sourced error (a turn/API failure with the pane still presumably
// alive) is deliberately excluded: it still owns the write if its pane later
// genuinely disappears (SPEC §7's "any -> stopped" on clean exit).
func rowIsTerminal(session store.Session) bool {
	return session.Status == "stopped" || session.PaneExitStatus != nil ||
		(session.Status == "error" && (session.StatusSource == "tmux" || session.StatusSource == "user")) ||
		(session.Status == "starting" && session.StatusSource == "user")
}

// recordSessionGone writes the stopped verdict for a row whose tmux session is
// absent, unless the row already claims the process is gone.
func (s Service) recordSessionGone(ctx context.Context, session store.Session) error {
	if rowIsTerminal(session) {
		return nil
	}
	var seq int64
	at := s.Clock.Now()
	const reason = "tmux session disappeared"
	if err := s.writeStatus(ctx, store.StatusUpdateInput{
		SessionID: session.ID,
		Status:    "stopped",
		Reason:    reason,
		Source:    "tmux",
		At:        at.UnixMilli(),
		EventKind: "tmux.session_gone",
		EventSeq:  &seq,
	}); err != nil {
		return fmt.Errorf("mark session %q stopped: %w", session.ID, err)
	}
	if err := s.auditTransition(session.ID, "tmux.session_gone"); err != nil {
		return fmt.Errorf("audit disappeared tmux session %q: %w", session.ID, err)
	}
	// A clean disappearance is a process death too (SPEC §10.4): it offers
	// `ended`, after the event row is durable.
	s.offerHook(ctx, HookEvent{SessionID: session.ID, StoredKind: "tmux.session_gone", Reason: reason,
		At: at, AppliedStatus: "stopped", EventSeq: seq})
	return nil
}

// collectCrashedPane records the crash verdict and tail of a retained dead
// pane, then tears its tmux session down. Capture and the atomic store write
// must precede teardown. Kill is idempotent, so racing observers need no
// collection lease.
func (s Service) collectCrashedPane(ctx context.Context, session store.Session, pane tmux.Pane) error {
	captured, err := s.TMux.CapturePane(ctx, pane.ID, tmux.CaptureOptions{StartLine: "-", EndLine: "-"})
	if err != nil {
		if tmux.IsTargetAbsent(err) {
			// Another unleased reconciler collected this corpse after our
			// List. Its atomic first-writer update owns the artifact.
			return nil
		}
		return fmt.Errorf("capture crashed pane for session %q: %w", session.ID, err)
	}
	if err := s.recordCrashedPane(ctx, session, pane, captured); err != nil {
		return err
	}
	if err := s.TMux.Kill(ctx, session.Slug); err != nil {
		return fmt.Errorf("collect crashed tmux session %q: %w", session.ID, err)
	}
	return nil
}

// recordCrashedPane writes the first-writer crash verdict, with the captured
// tail, for a dead pane and audits it.
func (s Service) recordCrashedPane(ctx context.Context, session store.Session, pane tmux.Pane, captured []byte) error {
	exitStatus := *pane.DeadStatus
	var seq int64
	at := s.Clock.Now()
	reason := fmt.Sprintf("tmux pane exited with status %d", exitStatus)
	tail := crashTail(captured, 200)
	if err := s.writeStatus(ctx, store.StatusUpdateInput{
		SessionID:      session.ID,
		Status:         "error",
		Reason:         reason,
		Source:         "tmux",
		At:             at.UnixMilli(),
		EventKind:      "tmux.pane_dead",
		PaneExitStatus: &exitStatus,
		CrashTail:      tail,
		EventSeq:       &seq,
	}); err != nil {
		return fmt.Errorf("record crashed pane for session %q: %w", session.ID, err)
	}
	if err := s.auditTransition(session.ID, "tmux.pane_dead"); err != nil {
		return fmt.Errorf("audit crashed tmux pane %q: %w", session.ID, err)
	}
	s.offerHook(ctx, HookEvent{SessionID: session.ID, StoredKind: "tmux.pane_dead", Reason: reason,
		Message: tail, At: at, AppliedStatus: "error", EventSeq: seq})
	return nil
}

// repairsWithLivePane reports whether a live, non-dead pane contradicts the
// row's stored verdict: a stopped row, or an error row that itself carries a
// pane-exit or tmux/user-sourced verdict, is SPEC §7's invariant violation
// regardless of whether rowIsTerminal also holds -- the pane is the part that
// is right. A hook- or probe-sourced error with no pane-exit verdict is
// deliberately excluded: SPEC §7's transition table allows running --turn or
// API failure--> error with no pane death at all, so that row is the agent's
// own considered verdict, not a contradiction tmux liveness gets to overrule
// (finding F40, task 901).
func repairsWithLivePane(session store.Session) bool {
	return session.Status == "stopped" ||
		(session.Status == "error" && (session.PaneExitStatus != nil || session.StatusSource == "tmux" || session.StatusSource == "user"))
}

// reconcileLivePane handles a row whose tmux session is present with no
// crashed pane.
func (s Service) reconcileLivePane(ctx context.Context, session store.Session, observed tmux.Session, staleAfter time.Duration) error {
	if repairsWithLivePane(session) {
		return s.repairTerminalRowWithLivePane(ctx, session)
	}
	if rowIsTerminal(session) {
		// A user-sourced starting row (between the durable create and the tmux
		// launch) is not an invariant violation, only a transient window this
		// pass takes no verdict from; it resolves on its own via
		// tmuxLaunchObservation once the launch is observed.
		return nil
	}
	if err := s.promoteLiveShell(ctx, session); err != nil {
		return err
	}
	return s.samplePane(ctx, session, observed, staleAfter)
}

// samplePane is the probing path of reconcileLivePane (staleAfter > 0 only):
// the output clock reads the pane, a row watched for waiting is sampled, the
// movement fallback may write a verdict (which ends the pass), and an eligible
// agent row is probed. A pane is captured for the probe at most once.
func (s Service) samplePane(ctx context.Context, session store.Session, observed tmux.Session, staleAfter time.Duration) error {
	if staleAfter <= 0 {
		return nil
	}
	if err := s.observeOutput(ctx, session, observed); err != nil {
		return err
	}
	watched, err := s.sampleAhead(ctx, session, observed)
	if err != nil {
		return err
	}
	// A dialog on screen is judged ahead of output movement: a quiet pane
	// under one must not be called idle.
	if watched != nil && watched.status == "waiting" && s.watchesWaiting(session) {
		return s.recordSample(ctx, session, watched, staleAfter)
	}
	if moved, err := s.applyMovement(ctx, session, staleAfter); err != nil || moved {
		return err
	}
	return s.probeWhenDue(ctx, session, observed, staleAfter, watched)
}

// sampleAhead takes the sample a pass needs before it knows whether the row is
// due a probe: every row's for a caller that asked to see each one (OnSample),
// else a watched row's (watchesWaiting). The sample counts for the row only
// when it reads waiting on a watched row, or when the row is due a probe
// anyway.
func (s Service) sampleAhead(ctx context.Context, session store.Session, observed tmux.Session) (*paneSample, error) {
	if s.OnSample == nil && !s.watchesWaiting(session) {
		return nil, nil
	}
	sample, err := s.takeSample(ctx, session, observed)
	if s.OnSample != nil && sample != nil {
		s.OnSample(PaneSample{At: sample.at.UnixMilli(), Screen: sample.screen, Status: sample.status, Reason: sample.reason})
	}
	return sample, err
}

// watchesWaiting reports a starting or running row of an adapter that declares
// WaitingFromPane, which is sampled for a question whatever put the row there
// and however fresh its verdict (R498).
func (s Service) watchesWaiting(session store.Session) bool {
	return s.waitingFromPane(session.Agent) && (session.Status == "starting" || session.Status == "running")
}

// waitingFromPane reports an agent kind whose adapter declares
// WaitingFromPane.
func (s Service) waitingFromPane(kind string) bool {
	if s.Agents == nil {
		return false
	}
	adapter, ok := s.Agents.Lookup(kind)
	return ok && adapter.Capabilities().WaitingFromPane
}

// probeWhenDue records a probe of a row that is due one, from the sample this
// pass already took, if any.
func (s Service) probeWhenDue(ctx context.Context, session store.Session, observed tmux.Session, staleAfter time.Duration, taken *paneSample) error {
	due := probeEligible(session, s.Clock.Now(), staleAfter) || (s.ProbeIdleNow && session.Status == "idle")
	if session.Agent == "shell" || !due {
		return nil
	}
	if taken != nil {
		return s.recordSample(ctx, session, taken, staleAfter)
	}
	return s.probeLivePane(ctx, session, observed, staleAfter)
}

// observeOutput feeds sessions.last_output_at (R304) from the session's pane:
// tmux's window_activity nominates a bucket and the transcript-region hash
// confirms it (OutputClock). It runs only on the TUI's probing path, never in
// the hook-critical Reconcile, and only when the service carries a clock.
func (s Service) observeOutput(ctx context.Context, session store.Session, observed tmux.Session) error {
	if s.Output == nil || len(observed.Panes) == 0 {
		return nil
	}
	return s.observePaneOutput(ctx, session, observed.Panes[0])
}

func (s Service) observePaneOutput(ctx context.Context, session store.Session, pane tmux.Pane) error {
	size := PaneSize{Width: pane.Width, Height: pane.Height}
	_, err := s.Output.ObserveSized(ctx, s.Store, session.ID, pane.WindowActivity, size, func(ctx context.Context) (string, PaneSize, error) {
		// The size after the capture rides in the capture's own tmux process
		// (R409), so the read costs no extra spawn (R185).
		captured, width, height, err := s.TMux.CapturePaneSized(ctx, pane.ID, tmux.CaptureOptions{StartLine: "-200", EndLine: "-"})
		if err != nil {
			return "", PaneSize{}, err
		}
		return string(captured), PaneSize{Width: width, Height: height}, nil
	})
	if err != nil && tmux.IsTargetAbsent(err) {
		return nil
	}
	return err
}

// ObserveAttachedOutput feeds the output clock for one session outside a
// reconcile tick (R305): a full attach hands the terminal to the tmux client
// and the TUI's own ticks stop for as long as it lasts, so the attach watcher
// reads the clock through this while the client is attached. What the agent
// prints during a long attach is then counted bucket by bucket like any other
// output, and only the attach's own bounded windows are discounted. It writes
// last_output_at only, never a status.
func (s Service) ObserveAttachedOutput(ctx context.Context, session store.Session) error {
	if s.Output == nil || session.Slug == "" {
		return nil
	}
	pane, ok, err := s.TMux.PreviewPane(ctx, session.Slug)
	if err != nil || !ok {
		return err
	}
	return s.observePaneOutput(ctx, session, pane)
}

// applyMovement is the output-movement fallback (R316). Output counted in two
// consecutive buckets moves an idle row to running; one quiet bucket takes back
// a running row the fallback itself set. Pi has no hook verdict to defer to and
// uses movement directly; Claude, Codex and Copilot use it only when no hook
// verdict is fresh (the store re-checks that against the stored row). It
// reports whether it wrote, in which case this pass takes no probe.
func (s Service) applyMovement(ctx context.Context, session store.Session, staleAfter time.Duration) (bool, error) {
	if s.Output == nil || session.Agent == "shell" {
		return false, nil
	}
	status, reason, ok := movementVerdict(session, s.Output.Moving(session.ID))
	if !ok {
		return false, nil
	}
	now := s.Clock.Now()
	stale, vetoed := movementStaleAfter(session, status, now, staleAfter)
	if vetoed {
		return false, nil
	}
	kind := "movement." + status
	if err := s.writeStatus(ctx, store.StatusUpdateInput{
		SessionID: session.ID, Status: status, Reason: reason, Source: "movement", At: now.UnixMilli(),
		StaleAfter: stale, EventKind: kind, ExpectedStatus: session.Status,
	}); err != nil {
		return false, fmt.Errorf("record output movement for session %q: %w", session.ID, err)
	}
	if err := s.auditTransition(session.ID, kind); err != nil {
		return false, fmt.Errorf("audit output movement for session %q: %w", session.ID, err)
	}
	return true, nil
}

// movementVerdict is the status movement asks for: idle and moving goes to
// running, and a running row the fallback itself set goes back to idle once
// output is quiet. ok is false when movement has nothing to say.
func movementVerdict(session store.Session, moving bool) (status, reason string, ok bool) {
	switch {
	case session.Status == "idle" && moving:
		return "running", "output movement", true
	case session.Status == "running" && session.StatusSource == "movement" && !moving:
		return "idle", "output quiet", true
	}
	return "", "", false
}

// movementStaleAfter is the hook-freshness window (in milliseconds) the store
// re-checks a movement write against: Pi has no hook verdict to defer to (0).
// vetoed reports a running write that a still-fresh hook verdict overrules.
func movementStaleAfter(session store.Session, status string, now time.Time, staleAfter time.Duration) (stale int64, vetoed bool) {
	if session.Agent == "pi" {
		return 0, false
	}
	stale = staleAfter.Milliseconds()
	return stale, status == "running" && session.StatusSource == "hook" && now.UnixMilli()-session.VerdictAt() < stale
}

// writeStatus is every status write the reconcile makes. A NoEvents service
// (`-ctl wait`'s scoped pass) applies the transition without its events row.
func (s Service) writeStatus(ctx context.Context, input store.StatusUpdateInput) error {
	input.NoEvent = s.NoEvents
	return s.Store.UpdateSessionStatus(ctx, input)
}

// auditTransition writes the audit line of a reconcile transition; a NoEvents
// service writes none.
func (s Service) auditTransition(sessionID, kind string) error {
	if s.NoEvents {
		return nil
	}
	return s.Audit.Transition(sessionID, kind)
}

// promoteLiveShell: shells have no higher-quality signal or probe, so a live
// pane is their sound starting → running transition. For agents it remains
// liveness evidence only and must never fabricate working state.
func (s Service) promoteLiveShell(ctx context.Context, session store.Session) error {
	if session.Agent != "shell" || session.Status != "starting" {
		return nil
	}
	if err := s.writeStatus(ctx, store.StatusUpdateInput{
		SessionID:              session.ID,
		Status:                 "running",
		Reason:                 "tmux pane is alive",
		Source:                 "tmux",
		At:                     s.Clock.Now().UnixMilli(),
		AllowedCurrentStatuses: []string{"starting"},
		EventKind:              "tmux.shell_live",
	}); err != nil {
		return fmt.Errorf("promote live shell session %q: %w", session.ID, err)
	}
	if err := s.auditTransition(session.ID, "tmux.shell_live"); err != nil {
		return fmt.Errorf("audit live shell session %q: %w", session.ID, err)
	}
	return nil
}

// paneSample is one capture of a session's pane as its adapter's probe read
// it, dated by the moment the capture was issued.
type paneSample struct {
	at             time.Time
	status, reason string
	// screen is the visible rows of the capture.
	screen string
}

// PaneSample is one sample of a session's pane, as OnSample is told of it.
type PaneSample struct {
	// At is the millisecond the capture was issued.
	At int64
	// Screen is the visible screen, as plain text.
	Screen string
	// Status and Reason are what the adapter's probe read, "" for no match.
	Status, Reason string
}

// lastRows is the last n rows of a capture: the visible screen of a pane of
// that height, its scrollback cut off. n of 0 keeps all.
func lastRows(capture string, n int) string {
	rows := strings.Split(strings.TrimSuffix(capture, "\n"), "\n")
	if n > 0 && len(rows) > n {
		rows = rows[len(rows)-n:]
	}
	return strings.Join(rows, "\n")
}

// probeLivePane samples an eligible live agent pane and records the verdict.
func (s Service) probeLivePane(ctx context.Context, session store.Session, observed tmux.Session, staleAfter time.Duration) error {
	sample, err := s.takeSample(ctx, session, observed)
	if err != nil {
		return err
	}
	return s.recordSample(ctx, session, sample, staleAfter)
}

// takeSample captures the session's pane and probes it; nil when there is no
// pane to read.
func (s Service) takeSample(ctx context.Context, session store.Session, observed tmux.Session) (*paneSample, error) {
	if len(observed.Panes) == 0 {
		return nil, nil
	}
	// The sample is dated before the capture is issued: the pane is read at
	// some moment while the command runs, never before it starts, so a moment
	// taken when it returns could postdate a prompt the pane had not yet shown.
	sampledAt := s.Clock.Now()
	captured, err := s.TMux.CapturePane(ctx, observed.Panes[0].ID, tmux.CaptureOptions{StartLine: "-200", EndLine: "-"})
	if err != nil {
		if tmux.IsTargetAbsent(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("capture probe pane for session %q: %w", session.ID, err)
	}
	adapter, ok := s.Agents.Lookup(session.Agent)
	if !ok {
		return nil, fmt.Errorf("probe session %q: unknown agent %q", session.ID, session.Agent)
	}
	if err := s.auditProfile(ctx, session, adapter, string(captured)); err != nil {
		return nil, err
	}
	status, reason := adapter.Probe(string(captured))
	return &paneSample{at: sampledAt, status: status, reason: reason,
		screen: lastRows(string(captured), observed.Panes[0].Height)}, nil
}

// recordSample reports and stores a sample's verdict; a nil sample is nothing.
func (s Service) recordSample(ctx context.Context, session store.Session, sample *paneSample, staleAfter time.Duration) error {
	if sample == nil {
		return nil
	}
	if s.OnProbe != nil {
		s.OnProbe(sample.status, sample.at.UnixMilli())
	}
	return s.recordProbeSampled(ctx, session, sample.status, sample.reason, staleAfter, sample.at)
}

// auditProfile reports, through the stored permission-profile reason the
// detail pane shows as `degraded:`, a live pane that is more permissive than
// the profile deck launched. An existing reason (an unsupported profile that
// fell back to safe) is kept and extended, and an already-reported pane is not
// rewritten on every pass.
func (s Service) auditProfile(ctx context.Context, session store.Session, adapter agent.Adapter, pane string) error {
	auditor, ok := adapter.(agent.ProfileAuditor)
	if !ok || s.NoEvents {
		return nil
	}
	reason := auditor.AuditProfile(session.PermissionProfile, pane)
	if reason == "" || strings.Contains(session.PermissionProfileReason, reason) {
		return nil
	}
	if session.PermissionProfileReason != "" {
		reason = session.PermissionProfileReason + "; " + reason
	}
	if err := s.Store.SetPermissionProfileReason(ctx, session.ID, reason, "probe", s.Clock.Now().UnixMilli()); err != nil {
		return fmt.Errorf("record elevated profile for session %q: %w", session.ID, err)
	}
	return nil
}

// recordProbe stores a probe verdict. A total miss (no probeRule matched at
// all) is diagnostic evidence, not a verdict: it must never touch status,
// status_source or status_at (SPEC §7 is untouched), but is still worth
// recording so the `i` detail dialog can tell "sampled, no rule matched" apart
// from "never sampled" (task 009).
func (s Service) recordProbe(ctx context.Context, session store.Session, status, reason string, staleAfter time.Duration) error {
	return s.recordProbeSampled(ctx, session, status, reason, staleAfter, s.Clock.Now())
}

// recordProbeSampled is recordProbe for a sample taken at sampledAt, the
// moment its capture was issued: the verdict's status_at, its probe.* event and
// the sparse-cadence anchor all carry that moment, so a sample whose capture
// began before a hook never reads as taken after it (SPEC §7).
func (s Service) recordProbeSampled(ctx context.Context, session store.Session, status, reason string, staleAfter time.Duration, sampledAt time.Time) error {
	now := sampledAt.UnixMilli()
	if status == "" {
		if err := s.Store.RecordProbeMiss(ctx, session.ID, now); err != nil {
			return fmt.Errorf("record probe miss for session %q: %w", session.ID, err)
		}
		return nil
	}
	var seq int64
	if err := s.writeStatus(ctx, store.StatusUpdateInput{
		SessionID: session.ID, Status: status, Reason: reason, Source: "probe", At: now,
		StaleAfter: staleAfter.Milliseconds(), EventKind: "probe." + status, EventSeq: &seq,
		WaitingOverHook: s.waitingFromPane(session.Agent),
	}); err != nil {
		return fmt.Errorf("record probe for session %q: %w", session.ID, err)
	}
	if session.Status == "idle" {
		// An idle row is sampled at the sparse cadence measured from this
		// sample, whatever it said (R314).
		if err := s.Store.RecordProbeSample(ctx, session.ID, now); err != nil {
			return fmt.Errorf("record probe sample for session %q: %w", session.ID, err)
		}
	}
	// Only a probe that CHANGED the status is an event of its own; a verdict
	// that repeats what a hook (or an earlier probe) already put on the row is
	// the same attention episode, not a second event to ping about.
	if session.Status != status {
		s.offerHook(ctx, HookEvent{SessionID: session.ID, StoredKind: "probe." + status, Reason: reason,
			At: s.Clock.Now(), AppliedStatus: status, EventSeq: seq})
	}
	return nil
}

// repairTerminalRowWithLivePane is SPEC §7's one self-healing rule: a
// stopped row, or an error row that itself already carries a pane-exit or
// tmux/user-sourced verdict, paired with a live, non-dead pane is an
// invariant violation, not evidence to act on -- the pane is the part that
// is right. A hook- or probe-sourced error row with no pane-exit verdict is
// deliberately excluded: SPEC §7's transition table allows running --turn or
// API failure--> error with no pane death at all, so that row is the
// agent's own considered verdict, not a contradiction tmux liveness gets to
// overrule (finding F40, task 901); the caller (reconcile.go's terminal-row
// branch above) is what enforces that narrower trigger before ever calling
// this function. It corrects the row from what liveness alone can observe: for a
// shell row that is exactly the §7 shell-liveness rule (a live pane always
// means running, because a shell has no other signal, ever); for an agent
// row liveness supplies no verdict at all, so the row is reset to the
// neutral "starting" a fresh pane always begins at, leaving the hook/probe
// rules to take it from there on a later pass. The two terminal verdicts the
// row may be carrying are spent by the same observation and are cleared with
// it: killed_by_user exists so an in-flight hook cannot undo an explicit
// kill, and a stored pane_exit_status/crash tail describes a pane that died
// -- a live pane is direct evidence against both. Left set, either one
// re-freezes the row the moment it is repaired (the status reads live while
// every hook is outranked forever, and PaneExitStatus alone keeps the row
// terminal for every later pass), which is SPEC §9.1's "spent verdict
// outranks everything forever" bug and the very unrecoverable row §7 sends
// this repair to fix. Either way the pane itself is touched not at all -- no
// kill, no respawn, no send-keys -- and the correction is recorded as an
// event, the same way every other reconcile verdict is. It is unleased and
// idempotent: once applied, the row is no longer terminal, so a repeat pass
// takes the ordinary (non-terminal, no-op) path above instead of repairing it
// again.
func (s Service) repairTerminalRowWithLivePane(ctx context.Context, session store.Session) error {
	status, reason, eventKind := "starting", "tmux pane is alive; terminal row corrected", "tmux.terminal_pane_alive"
	if session.Agent == "shell" {
		status, reason, eventKind = "running", "tmux pane is alive", "tmux.shell_live"
	}
	if err := s.writeStatus(ctx, store.StatusUpdateInput{
		SessionID:         session.ID,
		Status:            status,
		Reason:            reason,
		Source:            "tmux",
		At:                s.Clock.Now().UnixMilli(),
		EventKind:         eventKind,
		ClearKilledByUser: true,
		ClearCrashVerdict: true,
	}); err != nil {
		return fmt.Errorf("repair terminal row with live pane for session %q: %w", session.ID, err)
	}
	if err := s.auditTransition(session.ID, eventKind); err != nil {
		return fmt.Errorf("audit terminal-row repair for session %q: %w", session.ID, err)
	}
	return nil
}

// idleProbeFactor is the multiple of stale_after an idle row waits before it is
// probe-eligible (R314). It is a fixed multiple of the configured window, not a
// setting of its own.
const idleProbeFactor = 4

// probeEligible reports whether a row is sampled on this pass: starting,
// running and waiting rows after stale_after, idle rows after
// idleProbeFactor x stale_after (a sparse check for a turn begun without a
// hook, R314). error and stopped rows are never probed.
func probeEligible(session store.Session, now time.Time, staleAfter time.Duration) bool {
	switch session.Status {
	case "starting", "running", "waiting":
		return now.UnixMilli()-session.VerdictAt() >= staleAfter.Milliseconds()
	case "idle":
		// The anchor is the newer of the verdict and the last sample: a
		// probe that matched idle again or nothing at all leaves the verdict
		// old, and must still push the next sample a whole cadence out.
		return now.UnixMilli()-max(session.VerdictAt(), session.LastProbeAt) >= idleProbeFactor*staleAfter.Milliseconds()
	default:
		return false
	}
}

func crashedPane(session tmux.Session) (tmux.Pane, bool) {
	for _, pane := range session.Panes {
		if pane.Dead && pane.DeadStatus != nil && *pane.DeadStatus != 0 {
			return pane, true
		}
	}
	return tmux.Pane{}, false
}

// crashTail converts captured terminal contents into inert UTF-8 text and
// keeps only the last maxLines. tmux capture without -e already omits terminal
// rendition escapes; the sanitizer is a second boundary against controls in
// malformed or synthetic captures before the bytes enter deck's own chrome.
func crashTail(captured []byte, maxLines int) string {
	plain := stripTerminalControls(strings.ToValidUTF8(string(captured), "�"))
	plain = strings.TrimSuffix(plain, "\n")
	if plain == "" || maxLines <= 0 {
		return ""
	}
	lines := strings.Split(plain, "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n")
}

func stripTerminalControls(text string) string {
	var out strings.Builder
	for i := 0; i < len(text); {
		if text[i] == 0x1b {
			i = skipEscapeSequence(text, i)
			continue
		}
		r, size := utf8.DecodeRuneInString(text[i:])
		i += size
		if keepTerminalRune(r) {
			out.WriteRune(r)
		}
	}
	return out.String()
}

// skipEscapeSequence returns the index just past the escape sequence that
// starts at text[i] (an ESC byte): a CSI, an OSC, or a two-byte escape.
func skipEscapeSequence(text string, i int) int {
	i++
	if i >= len(text) {
		return i
	}
	switch text[i] {
	case '[':
		return skipCSI(text, i+1)
	case ']':
		return skipOSC(text, i+1)
	default: // A two-byte escape sequence.
		return i + 1
	}
}

// skipCSI consumes a CSI sequence's parameters through its final byte.
func skipCSI(text string, i int) int {
	for i < len(text) {
		b := text[i]
		i++
		if b >= 0x40 && b <= 0x7e {
			break
		}
	}
	return i
}

// skipOSC consumes an OSC sequence through BEL or ST.
func skipOSC(text string, i int) int {
	for i < len(text) {
		if text[i] == 0x07 {
			return i + 1
		}
		if i+1 < len(text) && text[i] == 0x1b && text[i+1] == '\\' {
			return i + 2
		}
		i++
	}
	return i
}

// keepTerminalRune reports whether a rune survives control stripping:
// newline, tab, and printable runes outside DEL and the C1 range.
func keepTerminalRune(r rune) bool {
	return r == '\n' || r == '\t' || r >= 0x20 && r != 0x7f && (r < 0x80 || r > 0x9f)
}

// RunReconciler performs an immediate reconciliation and repeats it at the
// configured interval until ctx is cancelled. It does not create or bootstrap
// a tmux server, so a killed server is observed as an empty server rather than
// being relaunched.
//
// The cadence is anchored at the loop's start, not at the end of the first
// pass: the ticker is created before the immediate pass, so a first snapshot
// that is slow to return (and may have been taken just before a session
// vanished) cannot push the detecting second pass a whole extra interval out.
//
// Cancelling ctx is how the caller stops the loop, so a pass cut short by that
// cancellation (its tmux child killed: `signal: killed`) ends the loop with
// nil. A pass that runs out of its own bound (BoundExceededError) has only
// skipped work the next tick repairs, exactly as for `deck _hook` (SPEC §10.4),
// so the loop goes on to that tick. Any other pass error is returned.
func (s Service) RunReconciler(ctx context.Context, interval time.Duration) error {
	return s.runReconciler(ctx, interval, nil)
}

// runReconciler is RunReconciler with an observer: after every pass it is told
// whether the pass was skipped (it ended in any error: the bound ran out, or
// ctx was cancelled) rather than completed, so a caller can tell which passes
// owed their work by the time they returned. A nil observer is ignored.
func (s Service) runReconciler(ctx context.Context, interval time.Duration, passed func(skipped bool)) error {
	if interval <= 0 {
		return errors.New("reconciliation interval must be positive")
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	pass := func() error {
		skipped, err := s.reconcilePass(ctx, interval)
		if passed != nil {
			passed(skipped)
		}
		return err
	}
	if err := pass(); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := pass(); err != nil {
				return err
			}
		}
	}
}

// reconcilePass is one budgeted pass of the loop. An error that arrives once
// ctx is cancelled is the cancellation's own doing, not a failure of the pass,
// and a pass that ran out of its bound has only skipped work the next tick
// repairs: both end the pass as skipped with a nil error.
func (s Service) reconcilePass(ctx context.Context, interval time.Duration) (skipped bool, err error) {
	err = s.ReconcileWithin(ctx, interval)
	if err != nil && ctx.Err() != nil {
		return true, nil
	}
	var ranOut *BoundExceededError
	if errors.As(err, &ranOut) {
		return true, nil
	}
	return err != nil, err
}

// ReconcileWithin runs one liveness-only pass with a hard budget. It is shared
// by the TUI loop and the post-hook path: neither caller may be held forever by
// a stalled tmux command, and this surface deliberately contains no probing.
// The event hook for a process death the pass records is spawned after the
// pass returns (SPEC §10.4): its event_hook_timeout is its own bound, never
// charged against the pass's budget.
func (s Service) ReconcileWithin(ctx context.Context, budget time.Duration) error {
	if budget <= 0 {
		return errors.New("reconciliation budget must be positive")
	}
	queued, hooks := withDeferredHooks(ctx)
	passCtx, cancel := context.WithTimeout(queued, budget)
	err := s.Reconcile(passCtx)
	// Only the pass's own timer counts as running out of the bound: the
	// caller's cancellation is not one. The error a killed tmux child
	// returns is `signal: killed`, never context.DeadlineExceeded, so the
	// pass context, not the error, is what says the bound ran out.
	// Only a timeout-shaped error at that deadline is the bound running out:
	// any other failure that happens to land after it is still a failure.
	ranOut := ranOutOfBound(ctx, passCtx, err)
	cancel()
	s.dispatchDeferred(ctx, hooks)
	if ranOut {
		return &BoundExceededError{Budget: budget, Err: err}
	}
	return err
}

// passBudgetSpent reports whether the pass's own deadline has passed. A store
// call bounded to that deadline (store.beginWithin) can fail with a busy error
// the instant the deadline passes, before the context's timer has marked the
// context done, so the clock is read as well as the context.
func passBudgetSpent(passCtx context.Context) bool {
	if errors.Is(passCtx.Err(), context.DeadlineExceeded) {
		return true
	}
	deadline, bounded := passCtx.Deadline()
	return bounded && !time.Now().Before(deadline)
}

// ranOutOfBound is the verdict above: a failed pass, the caller still
// live, the pass's own deadline spent and the error shaped by a timeout.
func ranOutOfBound(ctx, passCtx context.Context, err error) bool {
	return err != nil && ctx.Err() == nil && passBudgetSpent(passCtx) && timeoutShaped(err)
}

// timeoutShaped reports whether err is what a call cut off by the pass's own
// deadline returns: context.DeadlineExceeded, the busy answer of a store write
// whose lock wait was bounded to that deadline (store.beginWithin), the
// `signal: killed` of a tmux child the deadline killed, or the `WaitDelay
// expired` of a child whose output pipe was still open when its grace after
// that cancellation ran out (exec.ErrWaitDelay). Any other error,
// such as a missing tmux binary or a failed write, is not running out of the
// bound, whenever it arrives.
func timeoutShaped(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || store.IsBusy(err) || errors.Is(err, exec.ErrWaitDelay) {
		return true
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ProcessState == nil {
		return false
	}
	status, ok := exit.Sys().(syscall.WaitStatus)
	return ok && status.Signaled() && status.Signal() == syscall.SIGKILL
}

// BoundExceededError is what ReconcileWithin returns when its pass ran out of
// its budget on one of its tmux or store calls. It reads exactly as the call's
// own error did; callers that treat a skipped pass differently from a failed
// one (`deck _hook`) test for it with errors.As. The pass skipped whatever it
// had not reached, and the next reconcile repairs that.
type BoundExceededError struct {
	Budget time.Duration
	Err    error
}

func (e *BoundExceededError) Error() string { return e.Err.Error() }
func (e *BoundExceededError) Unwrap() error { return e.Err }

// CallThatRanOut names the call a BoundExceededError cut short, as the error
// chain's own text up to and including its innermost cause. Anything a tmux
// command printed after that cause (the `: <output>` its wrapper appends) is
// dropped, so the line can never carry pane text.
func (e *BoundExceededError) CallThatRanOut() string {
	text := e.Err.Error()
	leaf := e.Err
	for next := errors.Unwrap(leaf); next != nil; next = errors.Unwrap(leaf) {
		leaf = next
	}
	cause := leaf.Error()
	if cause == "" {
		return text
	}
	if at := strings.Index(text, cause); at >= 0 {
		return text[:at+len(cause)]
	}
	return text
}
