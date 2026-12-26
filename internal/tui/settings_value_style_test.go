package tui

import (
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/vt"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/theme"
	"github.com/n-orlov/deck/internal/tui/lineedit"
)

// Tests of R512: the settings view draws its values in the form field's value
// style (form_field_test.go's valueStyle), read cell by cell.

var (
	rowLabelStyle      = cellStyle{fg: theme.Hint, bg: theme.Background}
	rowNoteStyle       = cellStyle{fg: theme.Dimmed, bg: theme.Background}
	selectedLabelStyle = cellStyle{fg: theme.Hint, bg: theme.Selection}
	selectedNoteStyle  = cellStyle{fg: theme.Hint, bg: theme.Selection}
)

// assertSettingsValue finds "before+value" on the frame and checks that value
// is drawn in the value style, on a block that starts and ends with it when the
// row's own ground is not `selection` too.
func assertSettingsValue(t *testing.T, m Model, term *vt.Emulator, before, value string, ground theme.Token) {
	t.Helper()
	row, from, to := screenSpan(t, term, before+value)
	from += len([]rune(before))
	assertCells(t, m, term, row, from, to, valueStyle, "value "+before+value)
	if ground == theme.Selection {
		return
	}
	want := tokenHex(t, m, ground)
	for _, col := range []int{from - 1, to} {
		if got, _ := cellBgHex(t, term, col, row); got != want {
			t.Fatalf("%q: cell %d beside the value has bg %s, want %s %s: the block must be as wide as the value", before+value, col, got, ground, want)
		}
	}
}

// assertSettingsText checks every cell of text on the frame against want.
func assertSettingsText(t *testing.T, m Model, term *vt.Emulator, text string, want cellStyle) {
	t.Helper()
	row, from, to := screenSpan(t, term, text)
	assertCells(t, m, term, row, from, to, want, text)
}

// assertFullWidthBand checks that the row holding text carries band from its
// marker to the panel's right border, the value's block excepted.
func assertFullWidthBand(t *testing.T, m Model, term *vt.Emulator, text string, band theme.Token) {
	t.Helper()
	row, from, _ := screenSpan(t, term, text)
	want, block := tokenHex(t, m, band), tokenHex(t, m, theme.Selection)
	for col := from; col < m.width-1; col++ {
		got, _ := cellBgHex(t, term, col, row)
		bold := term.CellAt(col, row).Style.Attrs&uv.AttrBold != 0
		onBlock := bold && got == block
		if got != want && !onBlock {
			t.Fatalf("selected row %q: cell %d has bg %s, want %s %s across the whole width", text, col, got, band, want)
		}
	}
}

// TestSettingsValuesUseTheFieldValueStyle reads a plain, an overridden and a
// selected field in every built-in theme.
func TestSettingsValuesUseTheFieldValueStyle(t *testing.T) {
	const note = "(file value; overridden by DECK_ASCII, running: On)"
	for _, th := range theme.Builtins() {
		t.Run(th.Name, func(t *testing.T) {
			m := settingsEnvOverrideTestModel(t)
			m.settings.Theme = th
			if tokenHex(t, m, theme.Title) == tokenHex(t, m, theme.Text) {
				t.Fatal("title and text are one colour: the value check would be vacuous")
			}

			// The overridden Ascii field is selected.
			term := renderSettingsToEmulator(t, m.settingsView(), m.width, m.height)
			assertSettingsText(t, m, term, "Ascii", selectedLabelStyle)
			assertSettingsValue(t, m, term, "Ascii: ", "Off", theme.Selection)
			assertSettingsText(t, m, term, note, selectedNoteStyle)
			assertFullWidthBand(t, m, term, "> Ascii: ", theme.Selection)
			assertSettingsText(t, m, term, "Mouse", rowLabelStyle)
			assertSettingsValue(t, m, term, "Mouse: ", "On", theme.Background)

			// The plain Mouse field is selected: Ascii is overridden only.
			m.settingsFieldIndex = 2
			term = renderSettingsToEmulator(t, m.settingsView(), m.width, m.height)
			assertSettingsValue(t, m, term, "Mouse: ", "On", theme.Selection)
			assertFullWidthBand(t, m, term, "> Mouse: ", theme.Selection)
			assertSettingsValue(t, m, term, "Ascii: ", "Off", theme.Background)
			assertSettingsText(t, m, term, note, rowNoteStyle)
			assertSettingsValue(t, m, term, "Recent Cwd Limit: ", "5 entries", theme.Background)
			assertSettingsText(t, m, term, "(0-50)", rowNoteStyle)

			// With the categories focused the band is selection_idle.
			m.settingsFocus = settingsFocusCategories
			term = renderSettingsToEmulator(t, m.settingsView(), m.width, m.height)
			assertSettingsValue(t, m, term, "Mouse: ", "On", theme.SelectionIdle)
			assertFullWidthBand(t, m, term, "> Mouse: ", theme.SelectionIdle)
		})
	}
}

// TestSettingsEmptyAndFixedValuesHaveNoBlock: a placeholder for an empty value
// and a row with nothing to change are not drawn as values (R509).
func TestSettingsEmptyAndFixedValuesHaveNoBlock(t *testing.T) {
	m := settingsEnvOverrideTestModel(t)
	m.settingsFieldIndex = 2
	term := renderSettingsToEmulator(t, m.settingsView(), m.width, m.height)
	assertSettingsText(t, m, term, "(default)", rowNoteStyle)
	assertSettingsText(t, m, term, "press enter/space to clear now", cellStyle{fg: theme.Text, bg: theme.Background})

	m.settingsFieldIndex = 0
	term = renderSettingsToEmulator(t, m.settingsView(), m.width, m.height)
	assertSettingsText(t, m, term, "(default)", selectedNoteStyle)
}

// TestSettingsEnvEntryValuesUseTheFieldValueStyle: the [env] list and the
// entry editor, with a secret-shaped key whose value never reaches the frame.
func TestSettingsEnvEntryValuesUseTheFieldValueStyle(t *testing.T) {
	const secret = "hunter2-secret"
	m := settingsOpenOnEnvField(t, config.Settings{Color: true, Env: map[string]string{"API_TOKEN": secret, "PLAIN": "shown"}})
	m.width, m.height = 100, 30
	m = settingsPress(m, "enter")
	masked := m.maskedSecretPlaceholder()
	frame := func() *vt.Emulator {
		t.Helper()
		view := m.settingsView()
		if strings.Contains(stripANSI(view), "hunter2") {
			t.Fatal("the masked entry's secret is in the frame")
		}
		return renderSettingsToEmulator(t, view, m.width, m.height)
	}

	term := frame()
	assertSettingsValue(t, m, term, "API_TOKEN=", masked, theme.Selection)
	assertFullWidthBand(t, m, term, "> API_TOKEN=", theme.Selection)
	assertSettingsValue(t, m, term, "PLAIN=", "shown", theme.Background)

	m = settingsPress(m, "down")
	term = frame()
	assertSettingsValue(t, m, term, "API_TOKEN=", masked, theme.Background)

	// The entry editor: the key and the offered, still masked value.
	m = settingsPress(m, "up", "enter")
	term = frame()
	assertSettingsValue(t, m, term, "Key: ", "API_TOKEN", theme.Background)
	assertSettingsValue(t, m, term, "Value: ", masked, theme.Selection)
	assertUnderlined(t, term, "Value: ", masked, true)
}

// assertUnderlined checks the underline of value's first cell, which marks a
// value that is still an offer (§11.11).
func assertUnderlined(t *testing.T, term *vt.Emulator, before, value string, want bool) {
	t.Helper()
	row, from, _ := screenSpan(t, term, before+value)
	got := term.CellAt(from+len([]rune(before)), row).Style.Underline != 0
	if got != want {
		t.Fatalf("%q underlined = %v, want %v", before+value, got, want)
	}
}

// TestSettingsValuesBeingEditedUseTheFieldValueStyle: the text editor, offered
// and then typed, and the group-name editor.
func TestSettingsValuesBeingEditedUseTheFieldValueStyle(t *testing.T) {
	m := settingsStringOfferedModel(t)
	m.settings.Color = true
	value := m.settingsStringEdit.Value()
	term := renderSettingsToEmulator(t, m.settingsView(), m.width, m.height)
	assertSettingsValue(t, m, term, "> ", value, theme.Selection)
	assertUnderlined(t, term, "> ", value, true)

	m = settingsPress(m, "typed")
	term = renderSettingsToEmulator(t, m.settingsView(), m.width, m.height)
	assertSettingsValue(t, m, term, "> ", "typed", theme.Selection)
	assertUnderlined(t, term, "> ", "typed", false)

	m.settingsStringEditing = false
	for i, cat := range settingsCategories() {
		if cat.Section == "groups" {
			m.settingsCategoryIndex = i
		}
	}
	m.settingsGroupCreating = true
	m.settingsGroupEdit = lineedit.New("ops")
	term = renderSettingsToEmulator(t, m.settingsView(), m.width, m.height)
	assertSettingsValue(t, m, term, "New group name:  ", "ops", theme.Selection)
}

// TestSettingsValuesGainNoAttributeUnderNoColor: NO_COLOR adds neither bold nor
// underline to a value, offered or not.
func TestSettingsValuesGainNoAttributeUnderNoColor(t *testing.T) {
	m := settingsStringOfferedModel(t)
	m.settings.Color = false
	edit := m.settingsView()
	m.settingsStringEditing = false
	for name, view := range map[string]string{"editor": edit, "field list": m.settingsView()} {
		for _, sgr := range []string{"\x1b[1m", "\x1b[4m"} {
			if strings.Contains(view, sgr) {
				t.Fatalf("%s under NO_COLOR carries %q", name, sgr)
			}
		}
	}
}
