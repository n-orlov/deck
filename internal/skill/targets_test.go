package skill

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHomeHonoursOverridesAndDefaults(t *testing.T) {
	none := func(string) string { return "" }
	over := func(k string) string { return "/o/" + k }
	for agent, want := range map[string]string{
		"claude": "/u/.claude", "codex": "/u/.codex", "copilot": "/u/.copilot", "pi": "/u/.pi/agent",
	} {
		if got := Home(agent, "/u", none); got != want {
			t.Errorf("%s: Home = %q, want %q", agent, got, want)
		}
	}
	for agent, want := range map[string]string{
		"claude": "/o/CLAUDE_CONFIG_DIR", "codex": "/o/CODEX_HOME", "copilot": "/o/COPILOT_HOME", "pi": "/u/.pi/agent",
	} {
		if got := Home(agent, "/u", over); got != want {
			t.Errorf("%s: Home with overrides = %q, want %q", agent, got, want)
		}
	}
	if got := Home("shell", "/u", none); got != "" {
		t.Errorf("shell has a home %q", got)
	}
}

func TestIsAgentRefusesShell(t *testing.T) {
	for _, a := range Agents {
		if !IsAgent(a) {
			t.Errorf("%s is not an agent", a)
		}
	}
	if IsAgent("shell") || IsAgent("") {
		t.Error("shell or empty is an agent")
	}
}

func TestProjectPathPerAgent(t *testing.T) {
	for agent, want := range map[string]string{
		"claude": ".claude/skills/deck/SKILL.md", "codex": ".agents/skills/deck/SKILL.md",
		"pi": ".pi/skills/deck/SKILL.md", "copilot": ".github/skills/deck/SKILL.md",
	} {
		if got := ProjectPath("/r", agent); got != filepath.Join("/r", want) {
			t.Errorf("%s: %q", agent, got)
		}
	}
}

func TestGitRootWalksUpAndStopsAtNone(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(nested, 0o750); err != nil {
		t.Fatal(err)
	}
	if got, ok := GitRoot(nested); !ok || got != root {
		t.Errorf("GitRoot = %q, %v, want %q", got, ok, root)
	}
	if _, ok := GitRoot(t.TempDir()); ok {
		t.Error("a directory outside any repository has a git root")
	}
}
