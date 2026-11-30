package main

import (
	"errors"
	"strings"

	"github.com/n-orlov/deck/internal/skill"
)

func init() {
	registerCtlVerb(ctlVerb{
		name:    "install-skill",
		summary: "print the generic deck agent skill bundled in this binary (--print)",
		usage: `usage: deck [<profile>] -ctl install-skill --print
--print writes the bundled agent skill, SKILL.md, to stdout and installs nothing.
It starts with the skill's frontmatter (name: deck) whose metadata: block holds
deck_version, this binary's version, and deck_hash, sha256: and the hex digest of
the body, which is everything after the frontmatter. The skill teaches an agent
running inside deck to start, drive and watch sibling sessions with -ctl.
  exit 2  a usage error, such as an unknown option`,
		run: runCtlInstallSkill,
	})
}

// ctlInstallSkillArgs is the parsed command line of `-ctl install-skill`.
type ctlInstallSkillArgs struct {
	print bool
}

// parseCtlInstallSkillArgs reads install-skill's options.
func parseCtlInstallSkillArgs(args []string) (ctlInstallSkillArgs, error) {
	var out ctlInstallSkillArgs
	for _, arg := range args {
		switch {
		case arg == "--print":
			out.print = true
		case strings.HasPrefix(arg, "-"):
			return out, errors.New("unknown option " + arg)
		default:
			return out, errors.New("install-skill takes no arguments, got " + arg)
		}
	}
	return out, nil
}

func runCtlInstallSkill(inv ctlInvocation) int {
	args, err := parseCtlInstallSkillArgs(inv.args)
	if err != nil {
		return ctlFail(inv, ctlExitUsage, "%v", err)
	}
	if !args.print {
		return ctlFail(inv, ctlExitUsage, "--print is required: this build only prints the bundled skill")
	}
	say(inv.stdout, skill.Stamped(buildVersion()))
	return 0
}
