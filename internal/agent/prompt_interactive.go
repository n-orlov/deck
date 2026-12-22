package agent

import "strings"

// promptInteractiveArgs is the initial message as Qwen Code and agy take it:
// `-i <message>`. A message that begins with `-` rides attached to the long
// flag instead, so that it is a value and never a flag of its own: Qwen Code
// reads a detached `--mcp-config=...` as the option and runs its command. The
// attached form is not used for every message because Qwen Code strips the
// quotes from an attached value that is quoted as a whole.
func promptInteractiveArgs(message string) []string {
	if strings.HasPrefix(message, "-") {
		return []string{"--prompt-interactive=" + message}
	}
	return []string{"-i", message}
}
