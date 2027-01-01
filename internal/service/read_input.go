package service

import (
	"context"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

// ReadInput says what the input line of the session's pane holds, from one
// capture of the visible screen read through the session's adapter. A session
// with no live pane, and one whose pane cannot be read, is agent.InputUnknown.
// It reads only: no key, row, event or log line is written.
func (s Service) ReadInput(ctx context.Context, session store.Session) agent.InputState {
	adapter, ok := s.Agents.Lookup(session.Agent)
	if !ok {
		return agent.InputUnknown
	}
	live, err := s.TMux.List(ctx)
	if err != nil {
		return agent.InputUnknown
	}
	pane, ok := livePane(live, "deck_"+session.Slug)
	if !ok || pane.Dead {
		return agent.InputUnknown
	}
	screen, err := s.TMux.CapturePane(ctx, pane.ID, tmux.CaptureOptions{StartLine: "0", EndLine: "-", IncludeEscapeSequences: true})
	if err != nil {
		return agent.InputUnknown
	}
	return agent.ReadInput(adapter, string(screen), pane.Width)
}
