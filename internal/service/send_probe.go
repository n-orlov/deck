package service

import (
	"context"
	"fmt"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
)

// sendProbeLines is how much of a pane's end the probe before a send reads,
// the same depth the reconcile probe samples.
const sendProbeLines = 200

// probeDialog probes the held pane of an agent that declares
// Caps.ProbeBeforeSend, once: a waiting verdict is ErrDialogOnPane, whatever
// status the row holds. Such an agent has no dialog detector and no composer
// reader, so this is all its pane is asked. A pane that cannot be read is an
// error too. It returns the text it probed.
func (s Service) probeDialog(ctx context.Context, adapter agent.Adapter, session store.Session) (string, error) {
	pane, err := s.ReadPane(ctx, session, sendProbeLines)
	if err != nil {
		return "", fmt.Errorf("probe the pane before sending: %w", err)
	}
	if status, _ := adapter.Probe(pane); status == "waiting" {
		return pane, ErrDialogOnPane
	}
	return pane, nil
}
