package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/n-orlov/deck/internal/skill"
)

// ctlExitModified is install-skill's exit code for a target whose existing
// SKILL.md deck refuses to replace.
const ctlExitModified = 8

func init() {
	registerCtlVerb(ctlVerb{
		name:    "install-skill",
		summary: "install the generic deck agent skill bundled in this binary into agent skill directories",
		usage: `usage: deck [<profile>] -ctl install-skill [--agent KIND]... [--project [DIR]] [--force] [--check] [--print] [--json]
Installs the agent skill bundled in this binary, SKILL.md, which teaches an agent
running inside deck to start, drive and watch sibling sessions with -ctl.
User-global targets, skills/deck/SKILL.md under: claude $CLAUDE_CONFIG_DIR else
~/.claude; codex $CODEX_HOME else ~/.codex; pi ~/.pi/agent; copilot $COPILOT_HOME
else ~/.copilot. With no --agent each agent whose home directory exists is
installed and the others are reported skipped-no-home. A named --agent whose home
is missing is exit 1. KIND is claude, codex, pi or copilot; shell is not a target.
--project [DIR] writes into a repository instead (DIR, default the git root of the
current directory), for the selected agents, all four with no --agent:
  .claude/skills/deck/SKILL.md   .codex/skills/deck/SKILL.md
  .pi/skills/deck/SKILL.md       .github/skills/deck/SKILL.md
and nothing into the user-global homes. Outside a repository with no DIR, exit 2.
When a directory between the repository root and one of those files (the agent
directory, skills, deck) is a symlink, --project writes nothing at all, names the
link and exits 1, also with --force or --check. DIR itself and the user-global
targets may be reached through symlinks.
--print writes the stamped SKILL.md to stdout and installs nothing. It starts with
the skill's frontmatter (name: deck) whose metadata: block holds deck_version,
this binary's version, deck_hash, sha256: and the hex digest of the body, which is
everything after the frontmatter, and deck_front_hash, the same digest of the
frontmatter without the metadata: block.
An existing copy is replaced only while unmodified: its body still hashes to the
deck_hash of its own stamp and its frontmatter, the metadata: block aside, is what
deck wrote. Such a copy that differs from this binary's is replaced and reported
updated; one that is identical is unchanged and not rewritten; one edited by hand,
in the body or the frontmatter, or without a stamp, is refused-modified (exit 8)
and left untouched.
An existing SKILL.md is read, links followed, only when it is a regular file of
at most 1 MiB. Any other one (a device, a FIFO, a larger file) cannot be read: it
is not written, also with --force, and the exit is 1.
--force replaces a modified copy too (reported updated).
--check writes nothing: it reports each target as unchanged (current), stale (an
unmodified older copy), refused-modified (edited) or absent (no file), and exits 8
when any target is stale or modified, else 0.
--json prints an array of {"agent","path","action"}; action is installed,
unchanged, updated, refused-modified, skipped-no-home, and with --check also
stale or absent.
  exit 1  a named agent's home directory is missing, a file could not be read
          or written, or a directory on a --project path is a symlink
  exit 2  a usage error: an unknown option or agent, shell, no repository for --project
  exit 8  an existing SKILL.md was edited and left untouched, or with --check is stale or edited`,
		run: runCtlInstallSkill,
	})
}

// ctlInstallSkillArgs is the parsed command line of `-ctl install-skill`.
type ctlInstallSkillArgs struct {
	print      bool
	json       bool
	force      bool
	check      bool
	agents     []string
	project    bool
	projectDir string
}

// parseCtlInstallSkillArgs reads install-skill's options.
func parseCtlInstallSkillArgs(args []string) (ctlInstallSkillArgs, error) {
	var out ctlInstallSkillArgs
	for i := 0; i < len(args); i++ {
		next, err := out.take(args, i)
		if err != nil {
			return out, err
		}
		i = next
	}
	return out, nil
}

// take reads the option at args[i] and returns the index of its last word.
func (a *ctlInstallSkillArgs) take(args []string, i int) (int, error) {
	if a.setSwitch(args[i]) {
		return i, nil
	}
	switch arg := args[i]; arg {
	case "--agent":
		value, next, err := optionValue(args, i)
		if err != nil {
			return i, err
		}
		return next, a.addAgent(value)
	case "--project":
		a.project = true
		if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			a.projectDir = args[i+1]
			return i + 1, nil
		}
	default:
		if strings.HasPrefix(arg, "-") {
			return i, errors.New("unknown option " + arg)
		}
		return i, errors.New("install-skill takes no arguments, got " + arg)
	}
	return i, nil
}

// setSwitch sets the boolean option named by arg and reports whether it is one.
func (a *ctlInstallSkillArgs) setSwitch(arg string) bool {
	flag := map[string]*bool{"--print": &a.print, "--json": &a.json, "--force": &a.force, "--check": &a.check}[arg]
	if flag != nil {
		*flag = true
	}
	return flag != nil
}

// optionValue is the value of the option at args[i] and the index it ends at.
func optionValue(args []string, i int) (value string, next int, err error) {
	if i+1 >= len(args) {
		return "", i, errors.New(args[i] + " needs a value")
	}
	return args[i+1], i + 1, nil
}

// addAgent records one --agent value, refusing an unknown kind and `shell`.
func (a *ctlInstallSkillArgs) addAgent(kind string) error {
	if !skill.IsAgent(kind) {
		return errors.New("--agent " + kind + " is not a skill target (want claude, codex, pi or copilot)")
	}
	for _, have := range a.agents {
		if have == kind {
			return nil
		}
	}
	a.agents = append(a.agents, kind)
	return nil
}

// selected is the agents to install for: the named ones, else all of them.
func (a ctlInstallSkillArgs) selected() []string {
	if len(a.agents) > 0 {
		return a.agents
	}
	return skill.Agents
}

// ctlSkillResult is one line of the report, and one element of --json.
type ctlSkillResult struct {
	Agent  string `json:"agent"`
	Path   string `json:"path"`
	Action string `json:"action"`
}

func runCtlInstallSkill(inv ctlInvocation) int {
	args, err := parseCtlInstallSkillArgs(inv.args)
	if err != nil {
		return ctlFail(inv, ctlExitUsage, "%v", err)
	}
	if args.print {
		say(inv.stdout, skill.Stamped(buildVersion()))
		return 0
	}
	results, code, causes, err := installSkillTargets(args)
	if err != nil {
		return ctlFail(inv, ctlExitUsage, "%v", err)
	}
	reportSkillResults(inv, args.json, results)
	for _, cause := range causes {
		ctlFail(inv, code, "%s", cause)
	}
	return code
}

// installSkillTargets resolves the targets and writes each one. causes are the
// one-line reasons a target failed; a non-nil error is a usage error and nothing
// was written.
func installSkillTargets(args ctlInstallSkillArgs) (results []ctlSkillResult, code int, causes []string, err error) {
	var targets []skillTarget
	if args.project {
		targets, err = projectSkillTargets(args)
	} else {
		targets, err = globalSkillTargets(args)
	}
	if err != nil {
		return nil, 0, nil, err
	}
	results = make([]ctlSkillResult, 0, len(targets))
	if refused := linkedCauses(targets); len(refused) > 0 {
		return results, ctlExitFailure, refused, nil
	}
	for _, t := range targets {
		action, c, cause := t.install(args)
		if action != "" {
			results = append(results, ctlSkillResult{Agent: t.agent, Path: t.path, Action: action})
		}
		if cause != "" {
			causes = append(causes, cause)
		}
		code = worseSkillExit(code, c)
	}
	return results, code, causes, nil
}

// worseSkillExit is the exit of two targets' codes, independent of their order:
// a failure (1) outranks a stale or edited copy (8), which outranks success.
func worseSkillExit(a, b int) int {
	if a == ctlExitFailure || b == ctlExitFailure {
		return ctlExitFailure
	}
	return max(a, b)
}

// linkedCauses names the symlinked directories on the targets'
// paths. Any of them refuses the whole command before a file is written.
func linkedCauses(targets []skillTarget) []string {
	var causes []string
	for _, t := range targets {
		if t.link != "" {
			causes = append(causes, "nothing written: "+skill.LinkError(t.link).Error())
		}
	}
	return causes
}

// skillTarget is one SKILL.md to write. missingHome marks a user-global target
// whose agent home does not exist, and named whether the user asked for it. link
// is the symlinked directory on a project target's path, when there is one.
type skillTarget struct {
	agent       string
	path        string
	link        string
	missingHome bool
	named       bool
}

// globalSkillTargets is the user-global target of every selected agent.
func globalSkillTargets(args ctlInstallSkillArgs) ([]skillTarget, error) {
	user, err := os.UserHomeDir()
	if err != nil {
		return nil, errors.New("cannot find the home directory: " + err.Error())
	}
	var targets []skillTarget
	for _, agent := range args.selected() {
		home := skill.Home(agent, user, os.Getenv)
		info, statErr := os.Stat(home)
		targets = append(targets, skillTarget{
			agent:       agent,
			path:        skill.GlobalPath(home),
			missingHome: statErr != nil || !info.IsDir(),
			named:       len(args.agents) > 0,
		})
	}
	return targets, nil
}

// projectSkillTargets is the repository target of every selected agent.
func projectSkillTargets(args ctlInstallSkillArgs) ([]skillTarget, error) {
	root, err := projectRoot(args.projectDir)
	if err != nil {
		return nil, err
	}
	var targets []skillTarget
	for _, agent := range args.selected() {
		link, _ := skill.ProjectLink(root, agent)
		targets = append(targets, skillTarget{agent: agent, path: skill.ProjectPath(root, agent), link: link})
	}
	return targets, nil
}

// projectRoot is DIR when given, else the git root of the current directory.
func projectRoot(dir string) (string, error) {
	if dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return "", err
		}
		if info, statErr := os.Stat(abs); statErr != nil || !info.IsDir() {
			return "", errors.New("--project " + dir + " is not a directory")
		}
		return abs, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	root, ok := skill.GitRoot(cwd)
	if !ok {
		return "", errors.New("--project needs a DIR outside a git repository")
	}
	return root, nil
}

// skillState is what a target's SKILL.md is, measured against the bundled copy.
type skillState int

const (
	skillAbsent     skillState = iota // no file
	skillCurrent                      // byte-identical to the bundled, stamped copy
	skillStale                        // unmodified since deck wrote it, but by another version or body
	skillModified                     // edited by hand, or never stamped by deck
	skillUnreadable                   // the file exists and skill.ReadInstalled refuses it
)

// state classifies the target's file against want.
func (t skillTarget) state(want string) skillState {
	have, err := skill.ReadInstalled(t.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return skillAbsent
	case err != nil:
		return skillUnreadable
	case have == want:
		return skillCurrent
	case skill.Unmodified(have):
		return skillStale
	}
	return skillModified
}

// skillOutcome is what install does for a state: the action it reports, the
// exit code, and whether it writes.
type skillOutcome struct {
	action string
	code   int
	write  bool
}

// outcomeFor is the outcome of a state. --check never writes: an absent copy is
// `absent` (nothing to update), a stale one `stale`; a stale and a modified copy
// are both exit 8. Without it a stale copy is replaced as `updated`, and a
// modified one only with --force.
func (a ctlInstallSkillArgs) outcomeFor(state skillState) skillOutcome {
	switch {
	case state == skillCurrent:
		return skillOutcome{action: "unchanged"}
	case state == skillUnreadable:
		return skillOutcome{code: ctlExitFailure}
	case a.check:
		return map[skillState]skillOutcome{
			skillAbsent:   {action: "absent"},
			skillStale:    {action: "stale", code: ctlExitModified},
			skillModified: {action: "refused-modified", code: ctlExitModified},
		}[state]
	case state == skillAbsent:
		return skillOutcome{action: "installed", write: true}
	case state == skillStale || a.force:
		return skillOutcome{action: "updated", write: true}
	}
	return skillOutcome{action: "refused-modified", code: ctlExitModified}
}

// install brings the target up to date and returns the action taken, the exit
// code it earns and, for a failure, its one-line cause (the action is then
// empty). A copy deck wrote and nobody edited is replaced by a newer one; a
// copy that was edited is refused unless --force.
func (t skillTarget) install(args ctlInstallSkillArgs) (action string, code int, cause string) {
	if t.missingHome {
		if t.named {
			return "skipped-no-home", ctlExitFailure, t.agent + " has no home directory for " + t.path
		}
		return "skipped-no-home", 0, ""
	}
	want := skill.Stamped(buildVersion())
	state := t.state(want)
	out := args.outcomeFor(state)
	if state == skillUnreadable {
		return "", out.code, "cannot read " + t.path
	}
	if out.write && skill.WriteFile(t.path, want) != nil {
		return "", ctlExitFailure, "cannot write " + t.path
	}
	return out.action, out.code, ""
}

// reportSkillResults prints the results as one JSON array, or one line each.
func reportSkillResults(inv ctlInvocation, asJSON bool, results []ctlSkillResult) {
	if asJSON {
		out, _ := json.Marshal(results)
		sayf(inv.stdout, "%s\n", out)
		return
	}
	for _, r := range results {
		sayf(inv.stdout, "%s\t%s\t%s\n", r.Action, r.Agent, r.Path)
	}
}
