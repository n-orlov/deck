package tui

import (
	"slices"
	"strings"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/theme"
	"github.com/n-orlov/deck/internal/tui/lineedit"
)

// The §11.5 settings values in the §11.4 field style (R512). A value is drawn
// through the form's own band (form_field.go), so settings and dialogs cannot
// drift apart; only the note's token differs, because the takeover marks its
// selected row with a full-width band.

// settingsValueText is a value the user can change: `title`, bold, on a
// `selection` block exactly as wide as the value, underlined while it is an
// offer. It closes its own colours; the row's ground is reopened by the panel
// line that draws it. No value draws nothing.
func (m Model) settingsValueText(value string, offered bool) string {
	if value == "" {
		return ""
	}
	return m.formBand("", m.formValueText(formSpan{text: value, offered: offered}))
}

// settingsEditorText is a §11.11 editor's view as a value being edited.
func (m Model) settingsEditorText(ed lineedit.Editor, width int, st lineedit.Style) string {
	return m.settingsValueText(ed.View(width, st), ed.Offered() && ed.Value() != "")
}

// settingsNoteToken is the token of what follows a value on its row: `dimmed`,
// and `hint` on the selected row, where `dimmed` over the band is below 3:1 in
// some themes.
func settingsNoteToken(selected bool) theme.Token {
	if selected {
		return theme.Hint
	}
	return theme.Dimmed
}

const settingsYoloInertNote = "(inert: allow_yolo is off, so this has no effect yet)"

// settingsFieldOwnNote is the part of a field's displayed text that is not its
// value: an integer's bounds, or why a toggle has no effect. "" when the whole
// text is the value.
func settingsFieldOwnNote(f config.Field, cfg config.FileConfig) string {
	if bounds := settingsIntegerBoundsText(f); bounds != "" {
		return "(" + bounds + ")"
	}
	// steer 017 item 2: yolo_default=true with allow_yolo=false is a stated,
	// visible inconsistency in this row's own text, never a silent override of
	// either key.
	if f.FullKey() == "yolo_default" && settingsToggleValue(f, cfg) && !cfg.AllowYolo {
		return settingsYoloInertNote
	}
	return ""
}

// settingsFieldUnset reports whether f has no value, so that its row shows a
// placeholder such as "(not set)" or "(default)".
func settingsFieldUnset(f config.Field, cfg config.FileConfig) bool {
	switch f.Kind {
	case config.KindEnum:
		return settingsEnumValue(f, cfg) == ""
	case config.KindString, config.KindPath:
		return settingsStringValue(f, cfg) == ""
	case config.KindListOfStrings:
		return slices.Contains([]string{"(none)", "(empty)"}, settingsListValueDisplay(f, cfg))
	}
	return false
}

// settingsFieldValueText draws everything after a field row's "label: ": the
// value, then its notes. A link row has nothing to change and stays `text`; a
// placeholder for an empty value has no block.
func (m Model) settingsFieldValueText(f config.Field, fileValue string, selected bool) string {
	quiet := settingsNoteToken(selected)
	own := settingsFieldOwnNote(f, m.settingsEdits)
	value := strings.TrimSuffix(fileValue, " "+own)

	var drawn string
	switch {
	case f.Kind == config.KindLink:
		drawn = m.settingsRenderRowOpen([]settingsRowSegment{{Text: value, Tok: theme.Text}})
	case settingsFieldUnset(f, m.settingsEdits):
		drawn = m.settingsRenderRowOpen([]settingsRowSegment{{Text: value, Tok: quiet}})
	default:
		drawn = m.settingsValueText(value, false)
	}

	notes := make([]string, 0, 2)
	if own != "" {
		notes = append(notes, own)
	}
	if envVar, ok := settingsFieldEnvOverride(f, m.settings); ok {
		// Kept short (not the longer detail-line phrasing) so it stays within
		// the field panel's row budget; the detail lines below the row state
		// it in full.
		notes = append(notes, "(file value; overridden by "+envVar+", running: "+
			settingsFieldRunningValueDisplay(f, m.settings, fileValue)+")")
	}
	if len(notes) == 0 {
		return drawn
	}
	return drawn + m.settingsRenderRowOpen([]settingsRowSegment{
		{Text: " ", Tok: theme.Text},
		{Text: strings.Join(notes, " "), Tok: quiet},
	})
}
