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
		usage: `usage: deck [<profile>] -ctl install-skill [--agent KIND]... [--project [DIR]] [--print] [--json]
Installs the agent skill bundled in this binary, SKILL.md, which teaches an agent
running inside deck to start, drive and watch sibling sessions with -ctl.
User-global targets, skills/deck/SKILL.md under: claude $CLAUDE_CONFIG_DIR else
~/.claude; codex $CODEX_HOME else ~/.codex; pi ~/.pi/agent; copilot $COPILOT_HOME
else ~/.copilot. With no --agent each agent whose home directory exists is
installed and the others are reported skipped-no-home. A named --agent whose home
is missing is exit 1. KIND is claude, codex, pi or copilot; shell is not a target.
--project [DIR] writes into a repository instead (DIR, default the git root of the
current directory), for the selected agents, all four with no --agent:
  .claude/skills/deck/SKILL.md   .agents/skills/deck/SKILL.md (codex's repo dir)
  .pi/skills/deck/SKILL.md       .github/skills/deck/SKILL.md
and nothing into the user-global homes. Outside a repository with no DIR, exit 2.
--print writes the stamped SKILL.md to stdout and installs nothing. It starts with
the skill's frontmatter (name: deck) whose metadata: block holds deck_version,
this binary's version, and deck_hash, sha256: and the hex digest of the body, which
is everything after the frontmatter.
--json prints an array of {"agent","path","action"}; action is installed,
unchanged, refused-modified or skipped-no-home.
  exit 1  a named agent's home directory is missing, or a file could not be written
  exit 2  a usage error: an unknown option or agent, shell, no repository for --project
  exit 8  an existing SKILL.md differs from the bundled one and was left untouched`,
		run: runCtlInstallSkill,
	})
}

// ctlInstallSkillArgs is the parsed command line of `-ctl install-skill`.
type ctlInstallSkillArgs struct {
	print      bool
	json       bool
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
	switch arg := args[i]; arg {
	case "--print":
		a.print = true
	case "--json":
		a.json = true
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
	for _, t := range targets {
		action, c, cause := t.install()
		if action != "" {
			results = append(results, ctlSkillResult{Agent: t.agent, Path: t.path, Action: action})
		}
		if cause != "" {
			causes = append(causes, cause)
		}
		if code == 0 {
			code = c
		}
	}
	return results, code, causes, nil
}

// skillTarget is one SKILL.md to write. missingHome marks a user-global target
// whose agent home does not exist, and named whether the user asked for it.
type skillTarget struct {
	agent       string
	path        string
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
		targets = append(targets, skillTarget{agent: agent, path: skill.ProjectPath(root, agent)})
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

// install writes the target and returns the action taken, the exit code it
// earns and, for a failure, its one-line cause (the action is then empty). An
// existing copy is left alone: identical is unchanged, anything else is
// refused-modified.
func (t skillTarget) install() (action string, code int, cause string) {
	if t.missingHome {
		if t.named {
			return "skipped-no-home", ctlExitFailure, t.agent + " has no home directory for " + t.path
		}
		return "skipped-no-home", 0, ""
	}
	want := skill.Stamped(buildVersion())
	have, err := os.ReadFile(t.path)
	switch {
	case err == nil && string(have) == want:
		return "unchanged", 0, ""
	case err == nil:
		return "refused-modified", ctlExitModified, ""
	case !errors.Is(err, os.ErrNotExist):
		return "", ctlExitFailure, "cannot read " + t.path
	}
	if err := writeSkillFile(t.path, want); err != nil {
		return "", ctlExitFailure, "cannot write " + t.path
	}
	return "installed", 0, ""
}

// writeSkillFile writes content at path through a temporary file and a rename,
// creating its directories.
func writeSkillFile(path, content string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".SKILL.md.*")
	if err != nil {
		return err
	}
	_, werr := tmp.WriteString(content)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return nil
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
