package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/vt"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/theme"
	"github.com/n-orlov/deck/internal/tui/lineedit"
)

// Tests of the §11.4 form field (R509) and its hanging indent (R510), read on
// the create dialog.

// cellStyle is what one part of a field must look like: the tokens of its
// foreground and background and whether it is bold.
type cellStyle struct {
	fg, bg theme.Token
	bold   bool
}

var (
	labelStyle        = cellStyle{fg: theme.Hint, bg: theme.Surface}
	focusedLabelStyle = cellStyle{fg: theme.Hint, bg: theme.Selection}
	valueStyle        = cellStyle{fg: theme.Title, bg: theme.Selection, bold: true}
	quietStyle        = cellStyle{fg: theme.Dimmed, bg: theme.Surface}
	fixedStyle        = cellStyle{fg: theme.Text, bg: theme.Surface}
)

// assertCells checks every cell of columns [from, to) on row against want.
func assertCells(t *testing.T, m Model, term *vt.Emulator, row, from, to int, want cellStyle, what string) {
	t.Helper()
	if from >= to {
		t.Fatalf("%s: empty column range [%d, %d)", what, from, to)
	}
	fg, bg := tokenHex(t, m, want.fg), tokenHex(t, m, want.bg)
	for col := from; col < to; col++ {
		gotFg, fgOK := cellFgHex(t, term, col, row)
		gotBg, bgOK := cellBgHex(t, term, col, row)
		bold := term.CellAt(col, row).Style.Attrs&uv.AttrBold != 0
		if !fgOK || gotFg != fg || !bgOK || gotBg != bg || bold != want.bold {
			t.Fatalf("%s: cell (%d,%d) %q = fg %q bg %q bold %v, want %s %s on %s %s bold %v",
				what, col, row, term.CellAt(col, row).Content, gotFg, gotBg, bold, want.fg, fg, want.bg, bg, want.bold)
		}
	}
}

// screenSpan finds text on the frame and returns its row and columns.
func screenSpan(t *testing.T, term *vt.Emulator, text string) (row, from, to int) {
	t.Helper()
	row = findRowContaining(t, term, text)
	from = findCol(t, term, row, text)
	return row, from, from + len([]rune(text))
}

// fieldStyleModel is a create modal whose Agent field offers two kinds, with
// focus on the Agent field: the Permission profile field below is unfocused.
func fieldStyleModel(t *testing.T) Model {
	t.Helper()
	m := task016CreateTestModel(t)
	m.createAvailableAgentKinds = []string{"shell", "claude"}
	m.createField = createFieldAgent
	return m
}

// TestCreateFieldStyleInEveryBuiltinTheme reads R509's table cell by cell.
func TestCreateFieldStyleInEveryBuiltinTheme(t *testing.T) {
	names := []string{}
	for _, th := range theme.Builtins() {
		names = append(names, th.Name)
	}
	want := []string{"amber", "cobalt", "daylight", "empire", "gruvbox-dark", "high-contrast", "matrix", "parchment", "solarized-dark"}
	slices.Sort(names)
	if !slices.Equal(names, want) {
		t.Fatalf("built-in themes = %v, want %v", names, want)
	}
	for _, th := range theme.Builtins() {
		t.Run(th.Name, func(t *testing.T) {
			m := fieldStyleModel(t)
			m.settings.Theme = th
			if tokenHex(t, m, theme.Title) == tokenHex(t, m, theme.Text) {
				t.Fatal("title and text are one colour: the value check would be vacuous")
			}
			term := renderSettingsToEmulator(t, m.createView(), m.width, m.height)
			assertFocusedAgentField(t, m, term)
			assertUnfocusedProfileField(t, m, term)
		})
	}
}

// assertFocusedAgentField: the band covers marker, label and value only.
func assertFocusedAgentField(t *testing.T, m Model, term *vt.Emulator) {
	t.Helper()
	row, from, to := screenSpan(t, term, "> Agent: ")
	assertCells(t, m, term, row, from, to, focusedLabelStyle, "focused marker and label")
	assertCells(t, m, term, row, to, to+len("shell"), valueStyle, "focused value")
	note := "(left/right cycles: shell, claude)"
	_, noteFrom, noteTo := screenSpan(t, term, note)
	assertCells(t, m, term, row, to+len("shell"), noteFrom, cellStyle{fg: theme.Text, bg: theme.Surface}, "gap after the focused value")
	assertCells(t, m, term, row, noteFrom, noteTo, quietStyle, "focused field's options")
	help, helpFrom, helpTo := screenSpan(t, term, "which coding agent adapter launches this session")
	assertCells(t, m, term, help, helpFrom, helpTo, quietStyle, "focused field's help")
}

func assertUnfocusedProfileField(t *testing.T, m Model, term *vt.Emulator) {
	t.Helper()
	row, from, to := screenSpan(t, term, "  Permission profile: ")
	assertCells(t, m, term, row, from, to, labelStyle, "unfocused label")
	assertCells(t, m, term, row, to, to+len("safe"), valueStyle, "unfocused value")
	_, noteFrom, noteTo := screenSpan(t, term, "(left/right cycles: safe)")
	if noteFrom != to+len("safe ") {
		t.Fatalf("options start at column %d, want %d", noteFrom, to+len("safe "))
	}
	assertCells(t, m, term, row, to+len("safe"), noteFrom, cellStyle{fg: theme.Text, bg: theme.Surface}, "cell after the value block")
	assertCells(t, m, term, row, noteFrom, noteTo, quietStyle, "unfocused options")
	help, helpFrom, helpTo := screenSpan(t, term, "how much the agent may do without asking;")
	assertCells(t, m, term, help, helpFrom, helpTo, quietStyle, "unfocused help")
}

// The parts createFieldRows supplies are the parts drawn: a row whose label,
// value, note and help name no field of the dialog is drawn with exactly those,
// and every row of the dialog starts with its own label.
func TestCreateRowSuppliesEveryPartDrawn(t *testing.T) {
	m := fieldStyleModel(t)
	for field, own := range m.createFieldRows() {
		marker := "  "
		if field == m.createField {
			marker = "> "
		}
		row := createRow{label: "Some label", lead: "lead ", value: "val", ghost: "ue", note: "(a note)", help: "some help"}
		var got []string
		for _, l := range m.formFieldLines(m.createFormField(field, row)) {
			got = append(got, l.plain())
		}
		if want := []string{marker + "Some label: lead value (a note)", "    some help"}; !slices.Equal(got, want) {
			t.Fatalf("field %d drawn as %q, want the row's own parts %q", field, got, want)
		}
		lines, rows := m.createLayout()
		if first := lines[rows[field][0]].plain(); !strings.HasPrefix(first, marker+own.label+": ") {
			t.Fatalf("field %d starts %q, want its row's label %q", field, first, own.label)
		}
	}
}

// A value that cannot be changed is `text` with no block, and an empty value's
// placeholder is `dimmed` with no block, focused or not.
func TestFormFieldFixedValueAndPlaceholder(t *testing.T) {
	m := fieldStyleModel(t)
	for _, focused := range []bool{false, true} {
		var out []string
		for _, f := range []formField{
			{label: "  Current: ", value: "safe", fixed: true, focused: focused},
			{label: "  Empty: ", placeholder: "(none)", note: "(a note)", focused: focused},
		} {
			for _, l := range m.formFieldLines(f) {
				out = append(out, m.renderFormLine(l))
			}
		}
		term := renderSettingsToEmulator(t, m.canvasBackground(theme.Surface, strings.Join(out, "\x1b[0m\n")), 80, 3)
		row, from, to := screenSpan(t, term, "safe")
		assertCells(t, m, term, row, from, to, fixedStyle, "fixed value")
		row, from, to = screenSpan(t, term, "(none)")
		assertCells(t, m, term, row, from, to, quietStyle, "placeholder")
		row, from, to = screenSpan(t, term, "(a note)")
		assertCells(t, m, term, row, from, to, quietStyle, "note")
	}
}

// An empty field of the dialog draws no block at all.
func TestCreateEmptyValueDrawsNoBlock(t *testing.T) {
	m := fieldStyleModel(t)
	m.height = 60
	term := renderSettingsToEmulator(t, m.createView(), m.width, m.height)
	row, _, to := screenSpan(t, term, "Post-destroy command: ")
	selection := tokenHex(t, m, theme.Selection)
	for col := 2; col < m.dialogWidth()-2; col++ {
		if bg, ok := cellBgHex(t, term, col, row); ok && bg == selection {
			t.Fatalf("empty unfocused field has a selection cell at column %d (value column %d)", col, to)
		}
	}
}

// An offered value takes the same style underlined; typing over it (the user's
// own text) does not.
func TestCreateOfferedValueIsUnderlinedAndTypedIsNot(t *testing.T) {
	m := task016CreateTestModel(t)
	offered := pressKeys(m, "down") // the cwd field
	offered.setCreateText(createFieldCWD, "/tmp/x")
	typed := offered
	offered.createEdits[createFieldCWD] = newOfferedEdit("/tmp/x")
	for _, tc := range []struct {
		m    Model
		want bool
	}{{offered, true}, {typed, false}} {
		term := renderSettingsToEmulator(t, tc.m.createView(), tc.m.width, tc.m.height)
		row, from, to := screenSpan(t, term, "/tmp/x")
		assertCells(t, tc.m, term, row, from, to, valueStyle, "cwd value")
		for col := from; col < to; col++ {
			if got := underlined(term, col, row); got != tc.want {
				t.Fatalf("cwd value cell %d underlined = %v, want %v", col, got, tc.want)
			}
		}
		if underlined(term, from-2, row) {
			t.Fatal("the underline reaches the label")
		}
	}
}

// Under NO_COLOR the field gains no bold, no underline and no background.
func TestCreateFieldGainsNoAttributeUnderNoColor(t *testing.T) {
	m := task016CreateTestModel(t)
	m.createEdits[createFieldCWD] = newOfferedEdit("/tmp/x")
	m.settings.Color = false
	for _, field := range []int{createFieldName, createFieldCWD, createFieldAgent} {
		m.createField = field
		term := renderSettingsToEmulator(t, m.createView(), m.width, m.height)
		for row := 0; row < m.height; row++ {
			for col := 0; col < m.width; col++ {
				c := term.CellAt(col, row)
				if c == nil {
					continue
				}
				if c.Style.Attrs&uv.AttrBold != 0 || c.Style.Underline != uv.UnderlineNone || c.Style.Bg != nil || c.Style.Fg != nil {
					t.Fatalf("NO_COLOR, field %d: cell (%d,%d) %q carries style %+v", field, col, row, c.Content, c.Style)
				}
			}
		}
	}
}

// screenRows is the frame's text, row by row.
func screenRows(view string) []string {
	return strings.Split(stripANSI(view), "\n")
}

// indentOf is the column of the first cell of a dialog row's text.
func indentOf(row string) int {
	inner := []rune(row)[1:]
	return 1 + len(inner) - len([]rune(strings.TrimLeft(string(inner), " ")))
}

func wrappingCreateModel(t *testing.T, width int) Model {
	t.Helper()
	m := task016CreateTestModel(t)
	m.width, m.height = width, 60
	m.createAvailableAgentKinds = []string{"shell", "claude", "codex", "pi", "copilot", "qwen", "agy"}
	m.createField = createFieldAgent
	return m
}

// TestCreateWrappedLinesKeepTheirIndent is R510 at 80 and 120 columns.
func TestCreateWrappedLinesKeepTheirIndent(t *testing.T) {
	for _, width := range []int{80, 120} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			m := wrappingCreateModel(t, width)
			rows := screenRows(m.createView())
			at := func(text string) int {
				for i, r := range rows {
					if strings.Contains(r, text) {
						return i
					}
				}
				t.Fatalf("no row with %q in:\n%s", text, strings.Join(rows, "\n"))
				return 0
			}
			agent := at("> Agent: ")
			label, _, found := strings.Cut(rows[agent], "shell")
			if !found {
				t.Fatalf("no value on the Agent row: %q", rows[agent])
			}
			valueCol := len([]rune(label))
			if strings.Contains(rows[agent], "agy)") {
				t.Fatalf("the agent list did not wrap: %q", rows[agent])
			}
			if got := indentOf(rows[agent+1]); got != valueCol {
				t.Fatalf("wrapped options start at column %d, want the value's column %d: %q", got, valueCol, rows[agent+1])
			}
			help := at("the session's cwd;")
			helpCol := indentOf(rows[help])
			if strings.Contains(rows[help], "directory match") {
				t.Fatalf("the cwd help did not wrap: %q", rows[help])
			}
			for i := help + 1; i < at("> Agent: "); i++ {
				if got := indentOf(rows[i]); got != helpCol {
					t.Fatalf("wrapped help starts at column %d, want the help indent's %d: %q", got, helpCol, rows[i])
				}
			}
			assertPlainMatchesStyled(t, m)
		})
	}
}

// assertPlainMatchesStyled: the lines the scroll sums measure are the lines on
// screen with their colours stripped, and none is wrapped a second time.
func assertPlainMatchesStyled(t *testing.T, m Model) {
	t.Helper()
	body := strings.TrimRight(m.createBody(), "\n")
	plain := m.wrapDialogLines(body)
	if !slices.Equal(plain, strings.Split(body, "\n")) {
		t.Fatalf("the plain body is wrapped a second time:\n%s", body)
	}
	styled := m.wrapDialogLines(m.styledCreateBody())
	if len(styled) != len(plain) {
		t.Fatalf("styled body has %d lines, plain has %d", len(styled), len(plain))
	}
	for i := range plain {
		if got, want := stripANSI(styled[i]), stripANSI(plain[i]); got != want {
			t.Fatalf("line %d: styled %q, plain %q", i, got, want)
		}
	}
}

// Words no line can hold are cut into pieces rather than lost, and the plain
// and styled bodies still agree at a width below the supported ones.
func TestFormWrapCutsOverlongWordsAndKeepsThem(t *testing.T) {
	long := strings.Repeat("x", 100)
	got := wrapHanging(formSpan{text: "> Name: ", role: roleLabel}, []formSpan{{text: long, role: roleValue}, {text: "  ", role: roleSpace}}, 44)
	var joined strings.Builder
	for i, spans := range got {
		line := formLine{spans: spans}.plain()
		if stringWidth(line) > 44 {
			t.Fatalf("line %d is %d cells wide: %q", i, stringWidth(line), line)
		}
		if i > 0 && !strings.HasPrefix(line, strings.Repeat(" ", 8)+"x") {
			t.Fatalf("line %d lost its indent: %q", i, line)
		}
		joined.WriteString(strings.TrimSpace(strings.TrimPrefix(line, "> Name: ")))
	}
	if joined.String() != long {
		t.Fatalf("cut word reassembles to %q", joined.String())
	}
	m := wrappingCreateModel(t, 26)
	m.createError = strings.Repeat("y", 60)
	assertPlainMatchesStyled(t, m)
}

// The focused field stays in view while moving through every row at 80x24.
func TestCreateFocusedFieldStaysInViewAt80x24(t *testing.T) {
	m := task016CreateTestModel(t)
	m.createAvailableAgentKinds = []string{"shell", "claude", "codex", "pi", "copilot", "qwen", "agy"}
	check := func(m Model) {
		t.Helper()
		view := stripANSI(m.createView())
		lines, rows := m.createLayout()
		from, to := rows[m.createField][0], rows[m.createField][1]
		for _, l := range lines[from:to] {
			if text := strings.TrimRight(stripANSI(l.plain()), " "); !strings.Contains(view, text) {
				t.Fatalf("field %d (%s): line %q is not in view:\n%s", m.createField, m.createFieldRows()[m.createField].label, text, view)
			}
		}
		if want := "> " + m.createFieldRows()[m.createField].label + ":"; !strings.Contains(view, want) {
			t.Fatalf("no %q in view:\n%s", want, view)
		}
	}
	count := len(m.createFieldRows())
	for i := 1; i < count; i++ {
		m = pressKeys(m, "down")
		if m.createField != i {
			t.Fatalf("down reached field %d, want %d", m.createField, i)
		}
		check(m)
	}
	if m.createScroll == 0 {
		t.Fatal("the dialog never scrolled: the check would be vacuous at this height")
	}
	for i := count - 2; i >= 0; i-- {
		m = pressKeys(m, "up")
		check(m)
	}
	if !strings.Contains(stripANSI(m.createView()), "Create shell session") {
		t.Fatal("back on the first field the title is not in view")
	}
}

// A rejection still shows its line when the focus had scrolled the dialog, and
// moving on from it brings the focused field back.
func TestCreateRejectionShowsAfterTheViewFollowedFocus(t *testing.T) {
	m := task016CreateTestModel(t)
	for range createFieldGroup {
		m = pressKeys(m, "down")
	}
	m.setCreateText(createFieldCWD, "/no/such/directory")
	if m.createScroll == 0 {
		t.Fatal("focus moves did not scroll the dialog")
	}
	m = pressKeys(m, "enter")
	if m.createError == "" {
		t.Fatal("the submit was not rejected")
	}
	if view := stripANSI(m.createView()); !strings.Contains(view, "Cannot create session") {
		t.Fatalf("the rejection is not in view:\n%s", view)
	}
	m = pressKeys(m, "pgup")
	if view := stripANSI(m.createView()); strings.Contains(view, "Cannot create session") {
		t.Fatalf("pgup did not leave the rejection:\n%s", view)
	}
	m = pressKeys(m, "up")
	if view := stripANSI(m.createView()); !strings.Contains(view, "> Event hook kinds (event_hook_events):") {
		t.Fatalf("the focused field is not in view:\n%s", view)
	}
}

// A click on `+ new group…` works when the options list has wrapped, at 80x24.
func TestNewGroupOptionIsClickableWhenTheListWraps(t *testing.T) {
	m := task016CreateTestModel(t)
	m.settings.Mouse = true
	m.createGroups = []store.Group{{ID: 1, Name: "alpha-services"}, {ID: 2, Name: "bravo-services"}, {ID: 3, Name: "charlie-services"}}
	for range createFieldGroup {
		m = pressKeys(m, "down")
	}
	// The footer scrolls into view with a page down, whatever follows the row.
	view := m.View()
	rows := screenRows(view)
	group := -1
	for i, r := range rows {
		if strings.Contains(r, "> Group: ") {
			group = i
		}
	}
	if group < 0 || strings.Contains(rows[group], "group…)") {
		t.Fatalf("the Group options did not wrap:\n%s", stripANSI(view))
	}
	x, y := optionCell(t, view)
	if y <= group {
		t.Fatalf("option on row %d, want it below the Group row %d", y, group)
	}
	updated, _ := m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if got := updated.(Model); !got.createGroupNaming || got.createField != createFieldGroup {
		t.Fatalf("click on + new group…: naming=%v field=%d", got.createGroupNaming, got.createField)
	}
}

// newOfferedEdit is a field still holding an offer (§11.11).
func newOfferedEdit(text string) lineedit.Editor { return lineedit.NewOffered(text) }
