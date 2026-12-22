package agent

import (
	"slices"
	"testing"
)

// A message that begins with a dash must reach the CLI as the value of the
// prompt flag: as an argument of its own Qwen Code would read it as an option.
func TestDashMessageIsNeverAFlagOfItsOwn(t *testing.T) {
	adapters := map[string]Adapter{"qwen": NewQwen(), "agy": NewAgy()}
	for name, adapter := range adapters {
		for _, message := range []string{"--allowed-tools=run_shell_command", `--mcp-config={"mcpServers":{}}`, "- fix the bug\n- and this", "-y", "--"} {
			argv, err := adapter.Launch(LaunchInput{ConversationID: qwenTestID, Profile: "safe", InitialMessage: message})
			if err != nil || slices.Contains(argv, message) || argv[len(argv)-1] != "--prompt-interactive="+message {
				t.Errorf("%s launch with message %q = %q, %v; want it attached to --prompt-interactive", name, message, argv, err)
			}
		}
		argv, err := adapter.Launch(LaunchInput{ConversationID: qwenTestID, Profile: "safe", InitialMessage: `"quoted"`})
		if err != nil || !slices.Equal(argv[len(argv)-2:], []string{"-i", `"quoted"`}) {
			t.Errorf("%s launch with a quoted message = %q, %v; want it behind -i", name, argv, err)
		}
	}
}
