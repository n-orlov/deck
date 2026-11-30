package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSkillAutoUpdateSettingDefaultFileAndRoundTrip pins R457's key: [skill]
// auto_update is on when absent, takes the file's value, rejects a non-boolean,
// and survives a settings save of another key.
func TestSkillAutoUpdateSettingDefaultFileAndRoundTrip(t *testing.T) {
	def, err := LoadFrom(environment(map[string]string{"DECK_HOME": t.TempDir()}), fakeHome)
	if err != nil || !def.SkillAutoUpdate {
		t.Fatalf("default Settings.SkillAutoUpdate = %v, %v; want on", def.SkillAutoUpdate, err)
	}
	dirOff := writeConfigFile(t, "[skill]\nauto_update = false\n")
	off, err := LoadFrom(environment(map[string]string{"DECK_HOME": dirOff}), fakeHome)
	if err != nil || off.SkillAutoUpdate {
		t.Fatalf("[skill] auto_update = false gave Settings.SkillAutoUpdate = %v, %v", off.SkillAutoUpdate, err)
	}
	// The top-level auto_update (the release updater) is a different key.
	other, err := LoadFrom(environment(map[string]string{"DECK_HOME": writeConfigFile(t, "auto_update = false\n")}), fakeHome)
	if err != nil || !other.SkillAutoUpdate {
		t.Fatalf("top-level auto_update = false gave SkillAutoUpdate = %v, %v; want on", other.SkillAutoUpdate, err)
	}
	if _, err := loadEventHookBody(t, "[skill]\nauto_update = maybe\n"); err == nil || !strings.Contains(err.Error(), "skill.auto_update") {
		t.Fatalf("a non-boolean [skill] auto_update gave %v, want an error naming the key", err)
	}
	path := filepath.Join(dirOff, "config.toml")
	cfg, err := loadConfigFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Bookmarks = true
	if err := WriteConfigFile(path, cfg); err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(path)
	if !strings.Contains(string(body), "[skill]\nauto_update = false") {
		t.Fatalf("a settings save lost the [skill] table:\n%s", body)
	}
}
