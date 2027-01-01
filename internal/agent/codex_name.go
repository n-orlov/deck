package agent

import (
	"strings"
	"time"
)

// CodexRenameGap is the pause between the typed `/rename <name>` and its
// Enter (R257). Codex's composer treats text and an Enter that arrive together
// as a paste and keeps the Enter as a newline, so the submit follows after
// this gap. It is a measured value, best effort: a slower machine may need
// more.
const CodexRenameGap = 700 * time.Millisecond

// codexModalMarkers are the texts of the full-screen modals Codex draws over
// its composer: the update prompt, the directory trust prompt and an approval
// prompt. While any is up the keyboard belongs to the modal.
var codexModalMarkers = []string{
	"Update available!",
	"Skip until next version",
	"Do you trust the contents of this directory",
	"Press enter to confirm or esc to cancel",
}

// PushName is Codex's rename keystroke plan (R257): `/rename <name>` typed
// as literal text, then a lone Enter. Service sends the Enter after PushGap, so
// Codex sees the command typed before it is submitted. The plan clears nothing
// (ClearComposer does): the composer it goes into is empty, and what a person
// types in the instant after deck read it is not wiped. A name with nothing
// left once cleaned is declined.
func (Codex) PushName(in NamePushInput) (keys []string, ok bool) {
	name, ok := SanitisePushName("codex", in.Name)
	if !ok {
		return nil, false
	}
	return []string{"/rename " + name, "Enter"}, true
}

// ClearComposer is Ctrl-U, which empties Codex's input line.
func (Codex) ClearComposer() []string { return []string{composerClearLine} }

// PushGap is the pause before the plan's final key (CodexRenameGap).
func (Codex) PushGap() time.Duration { return CodexRenameGap }

// DialogFocused reports whether an update, trust or approval modal is on the
// screen.
func (Codex) DialogFocused(screen string) bool {
	return codexDialogOn(plainLines(styledLines(screen)))
}

// codexDialogOn is DialogFocused for the lines of a screen without their styles.
// Only the live region is judged: a modal takes the composer's place, so while
// the composer is drawn a modal's words on the screen are history or a draft.
func codexDialogOn(lines []string) bool {
	end := trimTrailingBlank(lines, len(lines))
	if codexComposerStart(lines, end) < end || codexShellMode(lines) {
		return false
	}
	screen := strings.Join(lines, "\n")
	for _, marker := range codexModalMarkers {
		if strings.Contains(screen, marker) {
			return true
		}
	}
	return false
}

// ShellMode reports Codex's composer in shell mode (`!`).
func (Codex) ShellMode(screen string) bool {
	return codexShellMode(plainLines(styledLines(screen)))
}

// codexShellMode is ShellMode for the lines of a screen without their styles: a
// composer in shell mode is led by "!" in place of "›".
func codexShellMode(lines []string) bool {
	end := trimTrailingBlank(lines, len(lines))
	if end == 0 || strings.HasPrefix(strings.TrimSpace(lines[end-1]), codexDialogMarker) {
		return false
	}
	i := lastCellHead(lines[:end])
	return i >= 0 && strings.HasPrefix(lines[i], "!")
}

// PromptReady reports whether Codex's own composer is on the screen, empty,
// with no modal over it, on an idle or first-launch screen. A working turn, an
// error, a typed draft and any other screen are not ready, whatever an old turn
// says.
func (c Codex) PromptReady(screen string) bool {
	lines, ok := c.Composer(screen)
	if !ok || ComposerHolds(lines, "") != ComposerEmpty {
		return false
	}
	status, _ := c.Probe(strings.Join(plainLines(styledLines(screen)), "\n"))
	return status == "idle" || status == "starting"
}
