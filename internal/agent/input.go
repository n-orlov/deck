package agent

// InputState says what an agent's input line holds, as `-ctl show` prints it
// (SPEC §3.4).
type InputState string

const (
	// InputEmpty holds nothing, or only what the agent draws there itself.
	InputEmpty InputState = "empty"
	// InputTyped holds typed text, or is in shell mode (`!`).
	InputTyped InputState = "typed"
	// InputUnknown cannot be read: a dialog, no composer on the screen, or an
	// adapter with no composer reader.
	InputUnknown InputState = "unknown"
)

// shellModeReader is the optional interface of a ComposerReader whose composer
// has a shell mode. Composer reads none there, so it is asked for separately.
type shellModeReader interface {
	ShellMode(screen string) bool
}

// ReadInput says what the input line on screen (the visible pane with its SGR
// sequences) holds, for adapter a on a pane width columns wide, 0 if unknown.
func ReadInput(a Adapter, screen string, width int) InputState {
	reader, ok := a.(ComposerReader)
	if !ok || DialogFocused(a, screen) {
		return InputUnknown
	}
	if shell, ok := a.(shellModeReader); ok && shell.ShellMode(screen) {
		return InputTyped
	}
	lines, ok := ReadComposer(reader, screen, width)
	switch {
	case !ok:
		return InputUnknown
	case ComposerHolds(lines, "") == ComposerEmpty:
		return InputEmpty
	}
	return InputTyped
}
