package service

import (
	"context"
	"sync"
)

// PaneTyping takes a running deck's keyboard attempts, a launch name or a due
// name, out of its reconcile pass (SPEC §8, R538): an attempt may wait as long
// as one tmux send has for the agent's composer, and the pass writes the other
// rows' status meanwhile. One attempt runs for a session at a time. The zero
// value is ready; a nil PaneTyping, every process but a running deck, makes
// the attempt in the caller's own pass.
type PaneTyping struct {
	mu      sync.Mutex
	running map[string]bool
	attempt sync.WaitGroup
}

// start makes the session's attempt and reports true, or makes none and
// reports false while its last one is still running. The attempt outlives the
// pass that asked for it, and is ended by its own bound only.
func (p *PaneTyping) start(ctx context.Context, sessionID string, attempt func(context.Context)) bool {
	if p == nil {
		attempt(ctx)
		return true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.running[sessionID] {
		return false
	}
	if p.running == nil {
		p.running = map[string]bool{}
	}
	p.running[sessionID] = true
	p.attempt.Add(1)
	ctx = context.WithoutCancel(ctx)
	go func() {
		defer p.ended(sessionID)
		attempt(ctx)
	}()
	return true
}

func (p *PaneTyping) ended(sessionID string) {
	p.mu.Lock()
	delete(p.running, sessionID)
	p.mu.Unlock()
	p.attempt.Done()
}

// Wait returns once no attempt is running.
func (p *PaneTyping) Wait() { p.attempt.Wait() }
