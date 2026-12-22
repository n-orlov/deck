package service

import (
	"context"
	"fmt"

	"github.com/n-orlov/deck/internal/store"
)

// sendProbeLines is how much of a pane's end the probe before a send reads,
// the same depth the reconcile probe samples.
const sendProbeLines = 200

// PaneRefusesSend probes the pane of a session whose adapter declares
// Caps.ProbeBeforeSend, once, and reports a waiting verdict: a dialog is up,
// so nothing may be typed, whatever status the row holds. A session of any
// other kind is not probed and its pane is not read. It reads only.
func (s Service) PaneRefusesSend(ctx context.Context, session store.Session) (bool, error) {
	adapter, ok := s.Agents.Lookup(session.Agent)
	if !ok || !adapter.Capabilities().ProbeBeforeSend {
		return false, nil
	}
	pane, err := s.ReadPane(ctx, session, sendProbeLines)
	if err != nil {
		return false, fmt.Errorf("probe the pane before sending: %w", err)
	}
	status, _ := adapter.Probe(pane)
	return status == "waiting", nil
}
