package tui

import (
	"context"
	"errors"
	"fmt"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/theme"
)

// lostQuestion is what `r` and `R` ask before a lost conversation is replaced
// by a blank one (R543, SPEC §9.1): the service changed nothing and said so.
type lostQuestion struct {
	session store.Session
	// checked is what the service decided on; the yes is for it.
	checked service.RelaunchDecision
	// restart: the pane is still there, so the yes goes to Restart.
	restart bool
}

// askBlankStart puts the question for a relaunch the service refused as lost;
// handled reports that err was that refusal. While another layer owns the
// keyboard the question is not put over it: a keystroke meant for that layer
// must not answer it, so the refusal is only reported.
func (m Model) askBlankStart(session store.Session, err error, restart bool) (Model, bool) {
	var lost *service.ConversationLostError
	if !errors.As(err, &lost) {
		return m, false
	}
	if m.mouseBlockedByOverlay() || m.pendingDelete || m.movingGroup {
		m.setAttachError("Cannot resume: " + err.Error())
		return m, true
	}
	m.setAttachError("")
	m.lostAsk = &lostQuestion{session: session, checked: lost.Decision, restart: restart && session.Status != "stopped"}
	return m, true
}

// updateLostQuestion takes the answer: only `y` starts the blank conversation,
// any other key closes the question and changes nothing.
func (m Model) updateLostQuestion(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	question := m.lostAsk
	m.lostAsk = nil
	if msg.String() != "y" {
		return m, nil
	}
	ctx := service.WithBlankConsent(context.Background(), &service.BlankConsent{Checked: question.checked})
	id := question.session.ID
	if question.restart {
		return m, func() tea.Msg {
			restarted, outcome, err := m.restart(ctx, id)
			return sessionRestarted{session: restarted, outcome: outcome, err: err}
		}
	}
	return m, func() tea.Msg {
		resumed, outcome, err := m.resume(ctx, id)
		return sessionResumed{session: resumed, outcome: outcome, err: err, fromResumeKey: true}
	}
}

// lostQuestionView draws the question.
func (m Model) lostQuestionView() string {
	d := m.newCycleDialogBody()
	d.whole(theme.Title, fmt.Sprintf("Start %s blank?", agent.DisplayText(m.lostAsk.session.Name)))
	d.blank()
	d.whole(theme.BadgeWarn, "The agent no longer has this conversation.\nA blank one will start in its place.")
	if m.lostAsk.restart {
		d.blank()
		d.whole(theme.Dimmed, "The running pane is killed first.")
	}
	d.blank()
	d.whole(theme.Hint, "y starts it · any other key changes nothing")
	return m.framedDialog(d.String())
}
