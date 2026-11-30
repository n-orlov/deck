package main

import (
	"os"

	"github.com/n-orlov/deck/internal/skill"
)

// skillAutoUpdater is the TUI's start-up auto-update of the deck skill (R457):
// it rewrites an unmodified, stale copy at a user-global target and at a
// project target under the cwd's git root, and never creates one.
func skillAutoUpdater() skill.AutoUpdateResult {
	user, _ := os.UserHomeDir()
	cwd, _ := os.Getwd()
	return skill.AutoUpdate(skill.AutoUpdateOptions{Version: buildVersion(), User: user, Getenv: os.Getenv, Cwd: cwd})
}
