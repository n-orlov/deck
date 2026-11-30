package skill

import (
	"os"
	"path/filepath"
)

// Agents are the agent kinds the skill can be installed for, in report order.
// `shell` is not one of them: a plain shell has no skills directory.
var Agents = []string{"claude", "codex", "pi", "copilot"}

// IsAgent reports whether kind is one of Agents.
func IsAgent(kind string) bool {
	for _, a := range Agents {
		if a == kind {
			return true
		}
	}
	return false
}

// file is the skill's path under an agent's skills directory.
var file = filepath.Join("skills", Name, "SKILL.md")

// Home is the user-global home directory of an agent's CLI: the directory
// whose existence says the agent is installed. Claude, Codex and Copilot honour
// $CLAUDE_CONFIG_DIR, $CODEX_HOME and $COPILOT_HOME; Pi's is ~/.pi/agent. user
// is the user's home directory.
func Home(agent, user string, getenv func(string) string) string {
	switch agent {
	case "claude":
		return envOr(getenv("CLAUDE_CONFIG_DIR"), filepath.Join(user, ".claude"))
	case "codex":
		return envOr(getenv("CODEX_HOME"), filepath.Join(user, ".codex"))
	case "copilot":
		return envOr(getenv("COPILOT_HOME"), filepath.Join(user, ".copilot"))
	case "pi":
		return filepath.Join(user, ".pi", "agent")
	}
	return ""
}

func envOr(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

// GlobalPath is where the skill lives under an agent's user-global home.
func GlobalPath(home string) string { return filepath.Join(home, file) }

// projectDirs is the directory, under a repository root, each agent CLI reads
// project skills from. Codex reads a repository's `.agents/skills` (its own
// documentation), not `.codex/skills`, so that is where deck writes for it.
var projectDirs = map[string]string{
	"claude":  ".claude",
	"codex":   ".agents",
	"pi":      ".pi",
	"copilot": ".github",
}

// ProjectPath is where the skill lives for an agent inside the repository at
// root.
func ProjectPath(root, agent string) string {
	return filepath.Join(root, projectDirs[agent], file)
}

// GitRoot is the nearest directory at or above dir that holds a `.git` entry
// (a directory, or the file a worktree has), and false when there is none.
func GitRoot(dir string) (string, bool) {
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}
