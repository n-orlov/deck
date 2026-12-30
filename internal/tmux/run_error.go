package tmux

import (
	"fmt"
	"strings"
)

// runError is the error of a tmux command that failed: the subcommand, the
// cause and tmux's own message, and never the arguments, which carry env values
// (new-session's -e and env(1) pairs, set-environment's value; SPEC §6.4). A
// message that quotes one of those values back has it masked.
func runError(socket string, args []string, cause error, output []byte) error {
	message := maskValues(string(output), envArgValues(args))
	return fmt.Errorf("tmux -L %s %s: %w: %s", socket, args[0], cause, strings.TrimSpace(message))
}

// envArgValues lists the env values a command's arguments carry:
// set-environment's one value, and every value new-session is given with -e.
// Deck's own session context (DECK_*) is not an env value of the user's.
func envArgValues(args []string) []string {
	if args[0] == "set-environment" && len(args) == 5 {
		return args[4:]
	}
	var values []string
	for i := 1; i < len(args) && args[i] != "--"; i++ {
		if args[i-1] != "-e" {
			continue
		}
		if key, value, _ := strings.Cut(args[i], "="); !deckOwnedKey(key) {
			values = append(values, value)
		}
	}
	return values
}

// deckOwnedKey reports whether key is one deck itself sets on every launch
// (SPEC §6.1); its value is a fact of the row or of deck, such as the slug
// tmux's own "duplicate session" message names.
func deckOwnedKey(key string) bool {
	return strings.HasPrefix(key, "DECK_SESSION_") || key == "DECK_HOME" || key == "DECK_PROFILE" || key == "DECK_LAUNCH_GENERATION"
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
