package main

import "io"

// usageText is what `deck help` prints: every form of the command line
// (SPEC §3.4).
const usageText = `usage: deck [<profile>]                  open the TUI of a profile
       deck [<profile>] -ctl <verb> ...  run a scripting verb without the TUI
       deck [<profile>] -ctl help        list the scripting verbs
       deck new --agent <kind> ...       create a session without the TUI
       deck update [--check] [--version vX.Y.Z]
                                         install a newer release
       deck help | --help | -h           print this usage
       deck --version                    print the version
       deck --profiles                   list the profiles
       deck --create-profile <name>      create a profile

<profile> defaults to $DECK_PROFILE, else "default".
A profile named "help" or "update" is opened with DECK_PROFILE=<name> deck.
`

// isHelpRequest reports whether args asks for the top-level usage. The word
// `help` always selects the verb, as `update` does: a profile named `help` is
// reached with DECK_PROFILE=help, or with -ctl, which is checked before this.
func isHelpRequest(args []string) bool {
	if len(args) < 2 {
		return false
	}
	switch args[1] {
	case "help", "--help", "-h":
		return true
	}
	return false
}

// runHelpCommand prints the usage and returns 0; a further argument is a usage
// error, exit 2. It is answered before the config is loaded and before tmux is
// looked for, and it creates nothing.
func runHelpCommand(args []string, stdout, stderr io.Writer) int {
	if len(args) > 2 {
		sayf(stderr, "error: deck %s takes no argument, got %q\n", args[1], args[2])
		return 2
	}
	say(stdout, usageText)
	return 0
}
