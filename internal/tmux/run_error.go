package tmux

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// commandError is the error of a tmux command that failed: the subcommand and
// tmux's own message, and never the arguments, which carry env values
// (new-session's -e and env(1) pairs, set-environment's value; SPEC §6.4).
// Only the subcommand is written as it is: every one of those values is masked
// in the rest, whoever set it, deck's own DECK_* included.
type commandError struct {
	text  string
	cause error
}

func (e *commandError) Error() string { return e.text }

func (e *commandError) Unwrap() error { return e.cause }

// runError builds the commandError of args. The cause is left out when tmux
// itself exited and said why: its exit status is then always 1 and says less.
func runError(socket string, args []string, cause error, output []byte) error {
	values := envArgValues(args)
	message := strings.TrimSpace(maskValues(string(output), values))
	var exit *exec.ExitError
	if message == "" || !errors.As(cause, &exit) || !exit.Exited() {
		message = maskValues(cause.Error(), values) + ": " + message
	}
	return &commandError{text: fmt.Sprintf("tmux -L %s %s: %s", maskValues(socket, values), args[0], message), cause: cause}
}

// envArgValues lists the env values a command's arguments carry:
// set-environment's one value, the last argument, and every value new-session
// is given with -e.
func envArgValues(args []string) []string {
	if args[0] == "set-environment" && len(args) >= 5 {
		return args[len(args)-1:]
	}
	var values []string
	for i := 1; i < len(args) && args[i] != "--"; i++ {
		if args[i-1] == "-e" {
			_, value, _ := strings.Cut(args[i], "=")
			values = append(values, value)
		}
	}
	return values
}

// maskValues replaces every occurrence of each non-empty value in text with
// "***"; occurrences that overlap or touch are masked as one.
func maskValues(text string, values []string) string {
	covered := make([]bool, len(text))
	for _, value := range values {
		for at := 0; value != "" && at+len(value) <= len(text); at++ {
			if text[at:at+len(value)] != value {
				continue
			}
			for i := at; i < at+len(value); i++ {
				covered[i] = true
			}
		}
	}
	var out strings.Builder
	for i := range len(text) {
		switch {
		case !covered[i]:
			out.WriteByte(text[i])
		case i == 0 || !covered[i-1]:
			out.WriteString("***")
		}
	}
	return out.String()
}
