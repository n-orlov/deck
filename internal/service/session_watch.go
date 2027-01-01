package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

// SessionWatch is the liveness reconcile and pane probe `-ctl wait` runs while
// it waits with no TUI open (SPEC §3.4). Each Pass is the TUI's own per-row
// reconcile, applied to the one session being waited on: no other row is read
// for a verdict or written, and no other pane is captured. Only that session's
// pane is captured, and no more often than CaptureMinInterval: a pass inside
// that spacing still takes the liveness verdict (a vanished pane is `stopped`,
// a live shell is promoted) but takes no sample. A pass writes the verdicts it
// reaches to the session row and nothing else: no events row, no audit
// transition line and no event-hook offer (Service.NoEvents).
type SessionWatch struct {
	// Service carries the store, tmux client, audit logger, clock and agent
	// registry the pass needs.
	Service Service
	// SessionID is the row being waited on.
	SessionID string
	// StaleAfter is the probe window the TUI uses (config stale_after).
	StaleAfter time.Duration
	// CaptureMinInterval is the least spacing between two captures of the pane
	// (config capture_min_interval).
	CaptureMinInterval time.Duration
	// ProbeIdle makes a pass that may sample probe the row when it is idle,
	// rather than at the sparse idle cadence (Service.ProbeIdleNow).
	ProbeIdle bool
	// OnSample, when set, is told of a sample on every pass that may capture,
	// whatever the row's status and however fresh (Service.OnSample).
	OnSample func(PaneSample)
	// Verdict is, after each Pass, what that pass's pane probe read on the
	// capture it took: "" when it took none or no probe rule matched. It is
	// the pane's own view, whether or not it won the row (a fresh hook verdict
	// keeps the row's status while the probe still reads another).
	Verdict string
	// VerdictAt is the millisecond (Service.Clock) at which that pass's pane
	// probe took the sample Verdict reads, the moment its capture was issued
	// (a capture returning later read the pane no later than it returned, and
	// no earlier than this); 0 when it took none. A verdict that
	// repeats the row's status leaves the row's status_at where it was, so
	// only this says when the pane was last seen saying it.
	VerdictAt int64
	// Now is the wall clock the capture spacing is measured on; nil is
	// time.Now. It is separate from Service.Clock, which a scenario may freeze.
	Now func() time.Time

	lastCapture time.Time
	captured    bool
}

// Pass runs one reconcile and probe pass for the session and returns the row
// as the pass left it.
func (w *SessionWatch) Pass(ctx context.Context) (store.Session, error) {
	if err := w.validate(); err != nil {
		return store.Session{}, err
	}
	s := w.Service
	// A wait is a read-only verb: the verdicts it reaches go to the row, but
	// no events row, audit transition line or event-hook offer is written.
	s.NoEvents = true
	s.ProbeIdleNow = w.ProbeIdle
	s.OnSample = w.OnSample
	// Durable intent is read before tmux is observed, for the ordering reason
	// reconcile documents.
	row, err := s.Store.GetSession(ctx, w.SessionID)
	if err != nil {
		return store.Session{}, err
	}
	live, err := s.TMux.List(ctx)
	if err != nil {
		return store.Session{}, fmt.Errorf("list tmux sessions for session %q: %w", w.SessionID, err)
	}
	liveByName := onlySession(live, "deck_"+row.Slug)
	staleAfter := time.Duration(0) // 0 takes the liveness verdict and no sample
	if w.captureAllowed() {
		staleAfter = w.StaleAfter
	}
	w.Verdict, w.VerdictAt = "", 0
	s.OnProbe = func(status string, sampledAt int64) { w.Verdict, w.VerdictAt = status, sampledAt }
	// No adoption: a wait reads and probes, and renames nothing.
	if _, err := s.reconcileRowVerdict(ctx, row, liveByName, staleAfter); err != nil {
		return store.Session{}, err
	}
	return s.Store.GetSession(ctx, w.SessionID)
}

func (w *SessionWatch) validate() error {
	s := w.Service
	if s.Store == nil || s.Audit == nil || s.Clock == nil || s.Agents == nil {
		return errors.New("session watch requires store, audit logger, clock and agent registry")
	}
	if w.StaleAfter <= 0 {
		return errors.New("probe stale_after must be positive")
	}
	return nil
}

// captureAllowed reports whether this pass may capture the pane, and starts a
// new spacing when it may. A pass that is allowed counts as the capture even
// when the row turns out not to be probe-eligible, which only ever captures
// less often than the spacing allows.
func (w *SessionWatch) captureAllowed() bool {
	at := w.now()
	if w.captured && at.Sub(w.lastCapture) < w.CaptureMinInterval {
		return false
	}
	w.captured, w.lastCapture = true, at
	return true
}

// UntilCapture is how long it is until a pass may capture the pane again.
func (w *SessionWatch) UntilCapture() time.Duration {
	if !w.captured {
		return 0
	}
	return max(0, w.CaptureMinInterval-w.now().Sub(w.lastCapture))
}

func (w *SessionWatch) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

// onlySession is the tmux sessions list narrowed to the one named name.
func onlySession(live []tmux.Session, name string) map[string]tmux.Session {
	only := map[string]tmux.Session{}
	for _, session := range live {
		if session.Name == name {
			only[name] = session
		}
	}
	return only
}
