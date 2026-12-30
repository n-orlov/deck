package tui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	tea "github.com/charmbracelet/bubbletea"
)

// "+ new group…" is clickable in both pickers (R452, R453; §11.8): a left press
// on the option's name in the Group row's cycle list opens the name input, like
// cycling onto it with the keys. Nothing else in a dialog is a click target, and
// the mouse still neither cancels nor confirms.

// clickWord is one word of a drawn dialog line and the cells it occupies.
type clickWord struct {
	line, from, to int
	text           string
}

// newGroupClickWords is the words of the frame's lines, by the cells they were
// drawn at; the box's own border characters are not words.
func newGroupClickWords(view string) []clickWord {
	var words []clickWord
	for y, line := range strings.Split(ansi.Strip(view), "\n") {
		col, start, text := 0, -1, strings.Builder{}
		flush := func() {
			if start >= 0 && !isBorderWord(text.String()) {
				words = append(words, clickWord{y, start, col, text.String()})
			}
			start = -1
			text.Reset()
		}
		for _, r := range line {
			if r == ' ' {
				flush()
			} else if start < 0 {
				start = col
			}
			if r != ' ' {
				text.WriteRune(r)
			}
			col += cellWidth(r)
		}
		flush()
	}
	return words
}

// isBorderWord reports whether w is only box-drawing or ASCII border cells.
func isBorderWord(w string) bool {
	return strings.Trim(w, "│|╭╮╰╯─┌┐└┘+-") == "" && w != "+"
}

// newGroupClickLabel is the option's words as the cycle list ends with them:
// the last item of "(left/right cycles: …)", so the closing parenthesis rides
// on the last word. The same words in the footer or a help line do not match.
var newGroupClickLabel = strings.Fields(newGroupOptionLabel)

// newGroupOptionHit reports whether the screen cell (x, y) is on the option in
// a Group row's cycle list of view. The dialogs are drawn from the top-left
// cell and the create dialog bounds itself to the frame height, so view's
// lines are the screen's rows.
func newGroupOptionHit(view string, x, y int) bool {
	words := newGroupClickWords(view)
	for i := 0; i+len(newGroupClickLabel) <= len(words); i++ {
		if optionAt(words[i:i+len(newGroupClickLabel)], x, y) {
			return true
		}
	}
	return false
}

// optionAt is whether the words are the option's, closing parenthesis and all,
// and (x, y) is on one of them.
func optionAt(words []clickWord, x, y int) bool {
	hit := false
	for i, w := range words {
		want := newGroupClickLabel[i]
		if i == len(words)-1 {
			want += ")"
		}
		if w.text != want {
			return false
		}
		hit = hit || (w.line == y && x >= w.from && x < w.to)
	}
	return hit
}

// newGroupClickTarget is which picker the view on screen is, if it is one with
// a name input that is not already open.
func (m Model) newGroupClickTarget() (create, move bool) {
	if m.lostAttach || m.help {
		return false, false
	}
	if m.creating {
		return !m.createGroupNaming, false
	}
	return false, m.moveGroupOnTop() && !m.moveGroupNaming
}

// moveGroupOnTop is whether the `g` picker is the screen drawn: it is open and
// no dialog that takes the screen ahead of it is.
func (m Model) moveGroupOnTop() bool {
	ahead := []bool{
		m.profileSwitching, m.pinning, m.envEditing, m.restartChoosing, m.deleteConfirming,
		m.archiveConfirming, m.updateConfirming, m.settingsOpen, m.renaming, m.launchInputsEditing,
		m.lostAsk != nil,
	}
	for _, open := range ahead {
		if open {
			return false
		}
	}
	return m.movingGroup && m.hasSessions()
}

// clickNewGroupOption is the left press on the option: it reports whether the
// press was one, with the model that has the name input open.
func (m Model) clickNewGroupOption(msg tea.MouseMsg) (Model, bool) {
	if msg.Button != tea.MouseButtonLeft || msg.Action != tea.MouseActionPress {
		return m, false
	}
	create, move := m.newGroupClickTarget()
	if (!create && !move) || !newGroupOptionHit(m.View(), msg.X, msg.Y) {
		return m, false
	}
	if create {
		m.createField = createFieldGroup
		m.openCreateGroupName()
		return m, true
	}
	m.openMoveGroupName()
	return m, true
}
