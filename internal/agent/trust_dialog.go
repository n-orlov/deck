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
	// trustMarks are the key hint that ends the dialog and the mark of the
	// option under the cursor.
	trustMarks() (hint, cursor string)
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

// ReadsTrustDialog reports whether a's folder-trust dialog is one `-ctl`
// answers.
func ReadsTrustDialog(a Adapter) bool {
	_, ok := a.(trustDialogReader)
	return ok
}

// TrustDialogFrame is everything of screen down to the dialog's key hint, each
// line trimmed and without the cursor mark: what has to read the same, the
// folder path included, when only the cursor moved. "" for an adapter without
// a supported dialog.
func TrustDialogFrame(a Adapter, screen string) string {
	reader, ok := a.(trustDialogReader)
	if !ok {
		return ""
	}
	hint, cursor := reader.trustMarks()
	lines := strings.Split(screen, "\n")
	frame := make([]string, 0, len(lines))
	end := 0
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, hint) {
			end = len(frame) + 1
		}
		frame = append(frame, strings.TrimSpace(strings.TrimPrefix(line, cursor)))
	}
	return strings.Join(frame[:end], "\n")
}

func (Claude) trustMarks() (hint, cursor string) { return "enter to confirm", "❯" }

func (Agy) trustMarks() (hint, cursor string) { return agyNavigateHint, agyCursor }

// TrustDialog reads Claude's `Trust this …?` dialog; the older `Do you trust
// the files in this folder` one is not read.
func (c Claude) TrustDialog(screen string) (TrustDialog, bool) {
	if !claudeTrustDialog(screen) {
		return TrustDialog{}, false
	}
	hint, cursor := c.trustMarks()
	return trustOptions("claude", screen, hint, cursor)
}

// TrustDialog reads Antigravity CLI's folder-trust dialog.
func (a Agy) TrustDialog(screen string) (TrustDialog, bool) {
	hint, cursor := a.trustMarks()
	return trustOptions("agy", screen, hint, cursor)
}

// trustOptions reads the options of a pane its kind's probe calls folder trust:
// the block of lines right above the key hint, one of them under the cursor.
// Their labels start `Yes, ` or `No, `; any other line is the rest of a label
// that a narrow pane wrapped (claude only: agy's probe takes one line each).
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
	if above := paragraphsAbove(screen, hint); len(above) > 0 {
		return above[0]
	}
	return nil
}

// paragraphsAbove are the runs of non-blank lines, trimmed, above the last
// line starting with hint, the nearest first.
func paragraphsAbove(screen, hint string) [][]string {
	lines := strings.Split(screen, "\n")
	end := len(lines) - 1
	for end >= 0 && !strings.HasPrefix(strings.TrimSpace(lines[end]), hint) {
		end--
	}
	var paragraphs [][]string
	var block []string
	for end--; end >= 0; end-- {
		if line := strings.TrimSpace(lines[end]); line != "" {
			block = append([]string{line}, block...)
		} else if block != nil {
			paragraphs, block = append(paragraphs, block), nil
		}
	}
	if block != nil {
		paragraphs = append(paragraphs, block)
	}
	return paragraphs
}
