package agent

import "strings"

// TrustDialog is a folder-trust dialog that `-ctl` reads option by option
// (R522): the option labels in screen order and the index of the one under the
// cursor.
type TrustDialog struct {
	Options  []string
	Selected int
}

// trustDialogReader is implemented by the adapters whose folder-trust dialog
// `-ctl` supports: Claude (the `Trust this …?` wording) and agy.
type trustDialogReader interface {
	TrustDialog(screen string) (TrustDialog, bool)
}

// ReadTrustDialog reads the folder-trust dialog on screen; ok is false for an
// adapter without a supported one and for any other screen.
func ReadTrustDialog(a Adapter, screen string) (TrustDialog, bool) {
	reader, ok := a.(trustDialogReader)
	if !ok {
		return TrustDialog{}, false
	}
	return reader.TrustDialog(screen)
}

// TrustDialog reads Claude's `Trust this …?` dialog; the older `Do you trust
// the files in this folder` one is not read.
func (Claude) TrustDialog(screen string) (TrustDialog, bool) {
	if !claudeTrustDialog(screen) {
		return TrustDialog{}, false
	}
	return trustOptions("claude", screen, "enter to confirm", "❯")
}

// TrustDialog reads Antigravity CLI's folder-trust dialog.
func (Agy) TrustDialog(screen string) (TrustDialog, bool) {
	return trustOptions("agy", screen, agyNavigateHint, ">")
}

// trustOptions reads the options of a pane its kind's probe calls folder trust:
// the block of lines right above the key hint, one of them under the cursor.
// Their labels start `Yes, ` or `No, `; any other line is the rest of a label
// that a narrow pane wrapped.
func trustOptions(kind, screen, hint, cursor string) (TrustDialog, bool) {
	if _, reason := probe(kind, screen); reason != "folder trust" {
		return TrustDialog{}, false
	}
	dialog := TrustDialog{Selected: -1}
	for _, line := range blockAbove(screen, hint) {
		label, under := strings.CutPrefix(line, cursor)
		label = strings.TrimSpace(label)
		switch last := len(dialog.Options) - 1; {
		case under && dialog.Selected >= 0:
			return TrustDialog{}, false
		case under:
			dialog.Selected = len(dialog.Options)
			dialog.Options = append(dialog.Options, label)
		case hasAnyPrefix(label, "Yes, ", "No, "):
			dialog.Options = append(dialog.Options, label)
		case last < 0:
			return TrustDialog{}, false
		default:
			dialog.Options[last] += " " + label
		}
	}
	return dialog, dialog.Selected >= 0
}

// blockAbove is the run of non-blank lines, trimmed, that ends above the last
// line starting with hint, blank lines between them skipped.
func blockAbove(screen, hint string) []string {
	lines := strings.Split(screen, "\n")
	end := len(lines) - 1
	for end >= 0 && !strings.HasPrefix(strings.TrimSpace(lines[end]), hint) {
		end--
	}
	for end--; end >= 0 && strings.TrimSpace(lines[end]) == ""; {
		end--
	}
	var block []string
	for ; end >= 0 && strings.TrimSpace(lines[end]) != ""; end-- {
		block = append([]string{strings.TrimSpace(lines[end])}, block...)
	}
	return block
}
