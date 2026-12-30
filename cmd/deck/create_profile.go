package main

import (
	"io"

	"github.com/n-orlov/deck/internal/config"
)

const createProfileFlag = "--create-profile"

// isCreateProfileRequest reports whether args is `deck --create-profile ...`.
func isCreateProfileRequest(args []string) bool {
	return len(args) >= 2 && args[1] == createProfileFlag
}

// runCreateProfileCommand is `deck --create-profile <name>` (SPEC §3.4): it
// creates the profile exactly as the answer `y` to a launch's question does,
// says so in one line and returns 0. It never asks and never opens the TUI,
// and a profile that already exists is left as it is. A missing or invalid
// name and a further argument are usage errors, exit 2, with nothing created.
func runCreateProfileCommand(args []string, getenv func(string) string, userHome func() (string, error), stdout, stderr io.Writer) int {
	if len(args) != 3 {
		sayf(stderr, "error: deck %s takes exactly one profile name, got %d arguments\n", createProfileFlag, len(args)-2)
		return 2
	}
	name := args[2]
	if err := config.ValidateProfileName(name); err != nil {
		sayln(stderr, err)
		return 2
	}
	exists, err := config.ProfileExists(getenv, userHome, name)
	if err != nil {
		sayln(stderr, "deck profile:", err)
		return 1
	}
	if exists {
		sayf(stdout, "deck: profile %q already exists\n", name)
		return 0
	}
	if err := config.CreateProfile(getenv, userHome, name); err != nil {
		sayln(stderr, "deck profile:", err)
		return 1
	}
	sayf(stdout, "deck: created profile %q\n", name)
	return 0
}
