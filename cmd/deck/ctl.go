package main

import (
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/n-orlov/deck/internal/config"
)

// ctlFlag is the argument that turns a launch into a scripting call: `deck
// [<profile>] -ctl <verb> ...` (SPEC §3.4). A profile name cannot start with
// "-", so it is never read as a profile.
const ctlFlag = "-ctl"

// ctlInvocation is what a ctl verb receives once the dispatcher has settled
// the profile: the resolved, existing profile name and the verb's own
// arguments (everything after the verb word).
type ctlInvocation struct {
	profile string
	verb    string
	alias   string // "deck new" when the legacy alias runs the verb: its diagnostics keep their legacy wording
	args    []string
	stdin   io.Reader
	stdout  io.Writer
	stderr  io.Writer
}

// ctlVerb is one `-ctl` verb. usage is printed for `-ctl <verb> --help`.
type ctlVerb struct {
	name    string
	summary string
	usage   string
	// valueOptions are the options that take their value from the next
	// argument (`--opt value`); that argument is a value even when it reads
	// --help or -h, so help detection steps over it.
	valueOptions []string
	// subUsage, when set, answers `--help` given after a subcommand with that
	// subcommand's own usage; ok is false when args name no subcommand.
	subUsage func(args []string) (usage string, ok bool)
	run      func(ctlInvocation) int
}

// ctlVerbs is the registry of verbs this build answers, keyed by name.
// `-ctl help` lists exactly these.
var ctlVerbs = map[string]ctlVerb{}

func registerCtlVerb(v ctlVerb) { ctlVerbs[v.name] = v }

func init() {
	registerCtlVerb(ctlVerb{
		name:    "help",
		summary: "print this usage",
		usage:   "",
		run:     runCtlHelp,
	})
}

// isCtlRequest reports whether args is `deck -ctl ...` or `deck <profile>
// -ctl ...`. It is checked before every other verb, so `deck new -ctl help`
// means the profile named `new`, not the `deck new` alias.
func isCtlRequest(args []string) bool {
	if len(args) >= 2 && args[1] == ctlFlag {
		return true
	}
	return len(args) >= 3 && args[2] == ctlFlag && !strings.HasPrefix(args[1], "-")
}

// runCtl answers a ctl request without opening the TUI. Usage errors (no
// verb, an unknown verb) are exit 2 and never depend on the profile; the
// profile is then validated by SPEC §3.4's one validator (exit 2) and must
// already exist (exit 1, nothing created, never a prompt, whatever stdin is).
func runCtl(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	positional, provided := "", false
	rest := args[2:]
	if args[1] != ctlFlag {
		positional, provided = args[1], true
		rest = args[3:]
	}
	verb, word, code := lookupCtlVerb(rest, stderr)
	if verb == nil {
		return code
	}
	profile, code := resolveCtlProfile(verb.name, positional, provided, stderr)
	if code != 0 {
		return code
	}
	inv := ctlInvocation{profile: profile, verb: verb.name, args: rest[1:], stdin: stdin, stdout: stdout, stderr: stderr}
	if word != "help" && wantsCtlHelp(inv.args, verb.valueOptions) {
		usage := verb.usage
		if verb.subUsage != nil {
			if sub, ok := verb.subUsage(inv.args); ok {
				usage = sub
			}
		}
		sayln(stdout, strings.TrimRight(usage, "\n"))
		return 0
	}
	return verb.run(inv)
}

// lookupCtlVerb finds the verb named by the first of rest (`--help` and `-h`
// name help). A missing or unknown verb is a usage error: verb is nil and code
// is 2, with the usage on stderr.
func lookupCtlVerb(rest []string, stderr io.Writer) (verb *ctlVerb, word string, code int) {
	if len(rest) == 0 {
		sayln(stderr, "deck -ctl: a verb is required")
		writeCtlUsage(stderr)
		return nil, "", 2
	}
	word = rest[0]
	if word == "--help" || word == "-h" {
		word = "help"
	}
	found, ok := ctlVerbs[word]
	if !ok {
		sayf(stderr, "deck -ctl: unknown verb %q\n", rest[0])
		writeCtlUsage(stderr)
		return nil, "", 2
	}
	return &found, word, 0
}

// resolveCtlProfile settles the profile a ctl call acts on: an invalid name is
// exit 2, a profile that does not exist yet is exit 1 (nothing is created).
func resolveCtlProfile(verb, positional string, provided bool, stderr io.Writer) (profile string, code int) {
	if err := validateResolvedProfile(positional, provided, os.Getenv); err != nil {
		sayf(stderr, "deck -ctl %s: %v\n", verb, err)
		return "", 2
	}
	profile = config.ResolveProfileName(positional, os.Getenv)
	exists, err := config.ProfileExists(os.Getenv, os.UserHomeDir, profile)
	if err != nil {
		sayf(stderr, "deck -ctl %s: %v\n", verb, err)
		return "", 1
	}
	if !exists {
		known, _ := config.KnownProfiles(os.Getenv, os.UserHomeDir)
		sayf(stderr, "deck -ctl %s: no profile %q (known: %s)\n", verb, profile, strings.Join(known, ", "))
		return "", 1
	}
	return profile, 0
}

// wantsCtlHelp reports whether a verb's own arguments ask for its usage: a
// --help or -h in option position. The argument after a value option is that
// option's value, and everything after a `--` is an operand, so neither asks.
func wantsCtlHelp(args, valueOptions []string) bool {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--":
			return false
		case a == "--help" || a == "-h":
			return true
		case slices.Contains(valueOptions, a):
			i++
		}
	}
	return false
}

// runCtlHelp prints the usage and the profile the call resolved to.
func runCtlHelp(inv ctlInvocation) int {
	writeCtlUsage(inv.stdout)
	sayf(inv.stdout, "\nActing on profile %q.\n", inv.profile)
	return 0
}

// writeCtlUsage lists the syntax and every verb this build answers.
func writeCtlUsage(w io.Writer) {
	names := make([]string, 0, len(ctlVerbs))
	for name := range ctlVerbs {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("usage: deck [<profile>] -ctl <verb> [arguments]\n")
	b.WriteString("  <profile> defaults to $DECK_PROFILE, else \"default\"; it must already exist.\n")
	b.WriteString("verbs:\n")
	for _, name := range names {
		fmt.Fprintf(&b, "  %-8s %s\n", name, ctlVerbs[name].summary)
	}
	b.WriteString("`deck [<profile>] -ctl <verb> --help` prints a verb's own usage.\n")
	say(w, b.String())
}
