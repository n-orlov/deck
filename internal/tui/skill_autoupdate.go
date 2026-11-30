package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/n-orlov/deck/internal/skill"
)

// skillAutoUpdated carries the start-up auto-update's outcome back to Update.
type skillAutoUpdated struct {
	result skill.AutoUpdateResult
}

// WithSkillAutoUpdater wires the start-up auto-update of the deck skill (R457):
// when the TUI starts, and `[skill] auto_update` is not false, it calls update
// once and shows what it did as one footer note. A nil update is no
// auto-update.
func (m Model) WithSkillAutoUpdater(update func() skill.AutoUpdateResult) Model {
	m.skillAutoUpdater = update
	return m
}

// skillAutoUpdateCmd runs the auto-update off the render path, or is nil when
// it is not wired or `[skill] auto_update = false`.
func (m Model) skillAutoUpdateCmd() tea.Cmd {
	update := m.skillAutoUpdater
	if update == nil || !m.settings.SkillAutoUpdate {
		return nil
	}
	return func() tea.Msg { return skillAutoUpdated{result: update()} }
}

// onSkillAutoUpdated shows the one note for the auto-update's outcome; an
// update that touched nothing shows none.
func (m Model) onSkillAutoUpdated(msg skillAutoUpdated) (tea.Model, tea.Cmd) {
	m.setSkillUpdateNote(skillUpdateNote(msg.result))
	return m, nil
}

func (m *Model) setSkillUpdateNote(text string) {
	m.skillUpdateNote = text
	if text != "" {
		m.footerNoteSets[noteSkillUpdate]++
	}
}

// skillUpdateNote is the one footer note for a result: what was rewritten, and
// the first copy that could not be, with the count of the others.
func skillUpdateNote(r skill.AutoUpdateResult) string {
	var parts []string
	if n := len(r.Updated); n > 0 {
		parts = append(parts, fmt.Sprintf("updated the deck skill (%s)", countCopies(n)))
	}
	if n := len(r.Failed); n > 0 {
		first := r.Failed[0]
		part := fmt.Sprintf("could not update the deck skill at %s: %s", filepath.ToSlash(first.Path), first.Err)
		if n > 1 {
			part += fmt.Sprintf(" (+%d more)", n-1)
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "; ")
}

func countCopies(n int) string {
	if n == 1 {
		return "1 copy"
	}
	return fmt.Sprintf("%d copies", n)
}
