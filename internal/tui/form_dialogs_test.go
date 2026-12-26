package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/vt"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/theme"
)

// Tests of the other form dialogs drawn through the §11.4 field renderer
// (R511).

// formDialogCase is one dialog of R511's list: the label and value of a field
// the user can change there and, where it has one, the start of its options
// list on the same row.
type formDialogCase struct {
	name                  string
	model                 func(t *testing.T) Model
	label, value, options string
	focused               bool
	caret                 int // the cells of a text field's caret after its text
}

func moveDialogModel(t *testing.T) Model {
	t.Helper()
	m := moveGroupViewModel(true, []store.Group{{ID: 1, Name: "alpha"}, {ID: 2, Name: "bravo"}})
	m.movingGroup = true
	return m
}

func launchDialogModel(t *testing.T) Model {
	t.Helper()
	m := New(nil, config.Settings{Color: true}, "")
	m.width, m.height = 80, 40
	m.sessions = []store.Session{{ID: "s1", Name: "alpha", Agent: "shell", Status: "stopped"}}
	m.selected = rowCursor(0)
	got := pressKeys(m, "i", "l")
	if !got.launchInputsEditing {
		t.Fatal("\"l\" inside detail did not open the launch-inputs editor")
	}
	return got
}

var formDialogCases = []formDialogCase{
	{name: "rename", model: task021RenameModel, label: "New name:  ", value: "alpha", focused: true, caret: 1},
	{name: "move to group", model: moveDialogModel, label: "New group:     ", value: "bravo", options: "(left/right cycles:", focused: true},
	{name: "launch inputs", model: launchDialogModel, label: "  Event hook (event_hook_enabled): ", value: "inherit", options: "(left/right"},
	{name: "env editor", model: task017EnvTestModel, label: "> ALPHA_VAR               ", value: "alpha-value", focused: true},
	{name: "profile switch", model: task020ProfileModel, label: "New:       ", value: "safe", options: "(left/right cycles:", focused: true},
	{name: "resume mode", model: task020PinModel, label: "New:       ", value: "auto", options: "(left/right cycles:", focused: true},
	{name: "restart choice", model: task020RestartChoiceModel, label: "Choice:     ", value: "restart", options: "(left/right cycles: restart, inject)", focused: true},
	{name: "single delete Purge", model: task019DeleteModel, label: "Purge:      ", value: "keep", options: "(left/right cycles: keep, purge)"},
	{name: "bulk delete Purge", model: func(t *testing.T) Model {
		m := task018BulkDeleteModel(t, 3)
		m.bulkDeletePurgeValue = "keep"
		return m
	}, label: "Purge:      ", value: "keep", options: "(left/right cycles: keep, purge)"},
}

func dialogTerm(t *testing.T, m Model) *vt.Emulator {
	t.Helper()
	return renderSettingsToEmulator(t, m.View(), m.width, m.height)
}

// TestFormDialogsDrawTheirFieldsInTheFieldStyle reads label, value and options
// cell by cell on each dialog of R511's list.
func TestFormDialogsDrawTheirFieldsInTheFieldStyle(t *testing.T) {
	for _, tc := range formDialogCases {
		t.Run(tc.name, func(t *testing.T) {
			m := tc.model(t)
			if tokenHex(t, m, theme.Title) == tokenHex(t, m, theme.Text) {
				t.Fatal("title and text are one colour: the value check would be vacuous")
			}
			term := dialogTerm(t, m)
			row, from, to := screenSpan(t, term, tc.label)
			label := labelStyle
			if tc.focused {
				label = focusedLabelStyle
			}
			assertCells(t, m, term, row, from, to, label, "label")
			end := to + len([]rune(tc.value)) + tc.caret
			assertCells(t, m, term, row, to, end, valueStyle, "value")
			assertCells(t, m, term, row, end, end+1, cellStyle{fg: theme.Text, bg: theme.Surface}, "cell after the value block")
			if tc.options != "" {
				noteFrom := findCol(t, term, row, tc.options)
				assertCells(t, m, term, row, noteFrom, noteFrom+len(tc.options), quietStyle, "options")
			}
		})
	}
}

// A value the dialog cannot change is `text` on `surface` with no block.
func TestFormDialogsDrawAnUnchangeableValueWithNoBlock(t *testing.T) {
	for _, tc := range []struct {
		name, label, value string
		model              func(t *testing.T) Model
	}{
		{"profile switch", "Current:   ", "safe", task020ProfileModel},
		{"resume mode", "Current:   ", "auto", task020PinModel},
		{"move to group", "Current group: ", "alpha", moveDialogModel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := tc.model(t)
			term := dialogTerm(t, m)
			row, from, to := screenSpan(t, term, tc.label)
			assertCells(t, m, term, row, from, to, labelStyle, "label")
			assertCells(t, m, term, row, to, to+len(tc.value), fixedStyle, "unchangeable value")
		})
	}
}

// The env editor's layer is a note after the value, two cells from it also
// when the value is empty, and a value's own line break stays inside the box,
// under the value's first column.
func TestEnvEditorRowsKeepTheirLayerNoteAndLineBreaks(t *testing.T) {
	m := task017EnvTestModel(t)
	m.sessions[0].Env = map[string]string{"EMPTY_VAR": "", "MULTI_VAR": "first\nsecond"}
	term := dialogTerm(t, m)
	row, from, to := screenSpan(t, term, "[session env]")
	assertCells(t, m, term, row, from, to, quietStyle, "layer note")
	rows := screenRows(m.envView())
	want := []string{"> EMPTY_VAR                 [session env]", "  MULTI_VAR               first", "second  [session env]"}
	at := findRowContaining(t, term, want[0])
	valueCol := findCol(t, term, at+1, "first")
	if !strings.Contains(rows[at+1], want[1]) || indentOf(rows[at+2]) != valueCol || !strings.Contains(rows[at+2], want[2]) {
		t.Fatalf("env rows = %q, want %q with the second line under the value", rows[at:at+3], want)
	}
	for i, r := range rows {
		if stringWidth(r) != m.dialogWidth() {
			t.Fatalf("frame line %d is %d cells, want %d: %q", i, stringWidth(r), m.dialogWidth(), r)
		}
	}
}

// A click on `+ new group…` in the move picker works when its list has wrapped,
// and the wrapped lines start under the value.
func TestMovePickerNewGroupOptionIsClickableWhenTheListWraps(t *testing.T) {
	m := moveDialogModel(t)
	m.settings.Mouse = true
	m.moveGroupOptions = []store.Group{{ID: 1, Name: "alpha-services"}, {ID: 2, Name: "bravo-services"}, {ID: 3, Name: "charlie-services"}}
	view := m.View()
	rows := screenRows(view)
	term := dialogTerm(t, m)
	row, _, valueCol := screenSpan(t, term, "New group:     ")
	if strings.Contains(rows[row], "group…)") {
		t.Fatalf("the group options did not wrap:\n%s", stripANSI(view))
	}
	if got := indentOf(rows[row+1]); got != valueCol {
		t.Fatalf("wrapped options start at column %d, want the value's column %d: %q", got, valueCol, rows[row+1])
	}
	x, y := optionCell(t, view)
	if y <= row {
		t.Fatalf("option on row %d, want it below the New group row %d", y, row)
	}
	updated, _ := m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	got := updated.(Model)
	if !got.moveGroupNaming {
		t.Fatal("click on + new group… did not open the name input")
	}
	// The input is the field's value, after the option's own words.
	open := dialogTerm(t, got)
	nameRow, _, to := screenSpan(t, open, "New group:     + new group…: ")
	assertCells(t, got, open, nameRow, to, to+1, cellStyle{fg: theme.Title, bg: theme.Selection, bold: true}, "name input's caret")
}
