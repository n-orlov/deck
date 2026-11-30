package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/skill"
)

// staleSkill is a copy deck wrote with an older body and nobody edited.
func staleSkill() string {
	front := strings.TrimSuffix(skill.Stamped("v0.0.1"), skill.Body())
	old := "An older body of the deck skill.\n"
	return strings.Replace(front, skill.Hash(), skill.HashOf(old), 1) + old
}

// editedSkill is a copy whose body was edited after deck wrote it.
func editedSkill() string { return skill.Stamped("v0.0.1") + "my own line\n" }

type skillStartEnv struct {
	user, root string
	updater    func() skill.AutoUpdateResult
}

func newSkillStartEnv(t *testing.T) skillStartEnv {
	t.Helper()
	user, root := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	opts := skill.AutoUpdateOptions{Version: "v9.9.9", User: user, Getenv: func(string) string { return "" }, Cwd: root}
	return skillStartEnv{user: user, root: root, updater: func() skill.AutoUpdateResult { return skill.AutoUpdate(opts) }}
}

func (e skillStartEnv) globalPath() string {
	return skill.GlobalPath(skill.Home("claude", e.user, func(string) string { return "" }))
}

func (e skillStartEnv) projectPath() string { return skill.ProjectPath(e.root, "codex") }

func writeSkillCopy(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readSkillCopy(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// startSkillModel starts a model with the updater wired: it runs the command
// Init schedules for the auto-update and feeds the answer back through Update.
func startSkillModel(t *testing.T, e skillStartEnv, auto bool) Model {
	t.Helper()
	m := New(nil, config.Settings{SkillAutoUpdate: auto, NoteTimeout: 0}, "").WithSkillAutoUpdater(e.updater)
	m.width, m.height = 120, 30
	if m.Init() == nil {
		t.Fatal("Init returned no command")
	}
	cmd := m.skillAutoUpdateCmd()
	if cmd == nil {
		return m
	}
	next, _ := m.Update(cmd())
	return next.(Model)
}

func TestSkillAutoUpdateRewritesStaleCopiesAndShowsOneNote(t *testing.T) {
	e := newSkillStartEnv(t)
	writeSkillCopy(t, e.globalPath(), staleSkill())
	writeSkillCopy(t, e.projectPath(), staleSkill())

	m := startSkillModel(t, e, true)

	want := skill.Stamped("v9.9.9")
	for _, path := range []string{e.globalPath(), e.projectPath()} {
		if got := readSkillCopy(t, path); got != want {
			t.Errorf("%s was not rewritten to the bundled skill:\n%s", path, got)
		}
	}
	if note := m.footerNote(); note != "updated the deck skill (2 copies)" {
		t.Errorf("footer note = %q, want one note naming the 2 rewritten copies", note)
	}
}

func TestSkillAutoUpdateLeavesModifiedAndAbsentCopiesAlone(t *testing.T) {
	e := newSkillStartEnv(t)
	edited := editedSkill()
	writeSkillCopy(t, e.globalPath(), edited)

	m := startSkillModel(t, e, true)

	if got := readSkillCopy(t, e.globalPath()); got != edited {
		t.Errorf("a modified copy was touched:\n%s", got)
	}
	for _, path := range []string{e.projectPath(), skill.ProjectPath(e.root, "claude"), skill.GlobalPath(filepath.Join(e.user, ".codex"))} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("auto-update created %s (stat err %v)", path, err)
		}
	}
	if note := m.footerNote(); note != "" {
		t.Errorf("footer note = %q, want none when nothing was rewritten", note)
	}
}

func TestSkillAutoUpdateOffDoesNothing(t *testing.T) {
	e := newSkillStartEnv(t)
	stale := staleSkill()
	writeSkillCopy(t, e.globalPath(), stale)
	writeSkillCopy(t, e.projectPath(), stale)

	m := startSkillModel(t, e, false)

	for _, path := range []string{e.globalPath(), e.projectPath()} {
		if got := readSkillCopy(t, path); got != stale {
			t.Errorf("%s changed with [skill] auto_update = false:\n%s", path, got)
		}
	}
	if note := m.footerNote(); note != "" {
		t.Errorf("footer note = %q, want none with auto_update = false", note)
	}
}

func TestSkillAutoUpdateUnwritableTargetIsANoteAndTheTUIStarts(t *testing.T) {
	e := newSkillStartEnv(t)
	stale := staleSkill()
	writeSkillCopy(t, e.globalPath(), stale)
	dir := filepath.Dir(e.globalPath())
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o750) })

	m := startSkillModel(t, e, true)

	if got := readSkillCopy(t, e.globalPath()); got != stale {
		t.Errorf("an unwritable copy changed:\n%s", got)
	}
	if note := m.footerNote(); !strings.HasPrefix(note, "could not update the deck skill at ") {
		t.Errorf("footer note = %q, want a could-not-update note", note)
	}
	if view := m.View(); view == "" {
		t.Error("the TUI drew no frame after a failed update")
	}
}
