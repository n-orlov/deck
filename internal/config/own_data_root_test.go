package config

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/n-orlov/deck/internal/update"
)

// layout is every location R523 names: what a deck resolves from its
// environment, including the files that sit beside them.
type layout struct {
	configFile, dataDir, stateDB, logDir, updateCache, installLock, themesDir string
}

func loadLayout(t *testing.T, env map[string]string, userHome func() (string, error), profile string) layout {
	t.Helper()
	settings, err := LoadFromProfile(environment(env), userHome, profile)
	if err != nil {
		t.Fatalf("LoadFromProfile(%v, %q): %v", env, profile, err)
	}
	return layout{
		configFile:  settings.Paths.ConfigFile,
		dataDir:     settings.Paths.DataDir,
		stateDB:     settings.Paths.StateDB,
		logDir:      settings.Paths.LogDir,
		updateCache: settings.Paths.UpdateCache,
		installLock: update.InstallLockPath(settings.Paths.UpdateCache),
		themesDir:   settings.ThemesDir,
	}
}

// isolatedLayout is the layout of DECK_HOME=root as an isolated root
// (SPEC §3.4): everything under root, a named profile nested below it, the
// update cache, its install lock and themes/ shared at the top.
func isolatedLayout(root, profile string) layout {
	own := root
	if profile != DefaultProfile {
		own = filepath.Join(root, "profiles", profile)
	}
	return layout{
		configFile:  filepath.Join(own, "config.toml"),
		dataDir:     own,
		stateDB:     filepath.Join(own, "state.db"),
		logDir:      filepath.Join(own, "log"),
		updateCache: filepath.Join(root, "update-check.json"),
		installLock: filepath.Join(root, "update-install.lock"),
		themesDir:   filepath.Join(root, "themes"),
	}
}

// TestDeckHomeNamingOwnDataRoot pins SPEC §3.4: a DECK_HOME equal (after
// cleaning) to the data root deck uses with DECK_HOME unset resolves every
// path as if it were unset; any other DECK_HOME, and every DECK_HOME when
// the home directory is needed for the comparison and cannot be found, is an
// isolated root.
func TestDeckHomeNamingOwnDataRoot(t *testing.T) {
	fixedHome := func() (string, error) { return "/oracle-home", nil }
	noHome := func() (string, error) { return "", errors.New("no home directory") }

	xdgModes := []struct {
		name     string
		env      map[string]string
		dataRoot string
	}{
		{name: "xdg unset", env: map[string]string{}, dataRoot: "/oracle-home/.local/share/deck"},
		{name: "xdg set", env: map[string]string{
			"XDG_DATA_HOME":   "/oracle-xdg-data",
			"XDG_CONFIG_HOME": "/oracle-xdg-config",
			"XDG_STATE_HOME":  "/oracle-xdg-state",
		}, dataRoot: "/oracle-xdg-data/deck"},
	}
	withDeckHome := func(env map[string]string, home string) map[string]string {
		merged := map[string]string{"DECK_HOME": home}
		for key, value := range env {
			merged[key] = value
		}
		return merged
	}

	for _, profile := range []string{DefaultProfile, "work"} {
		for _, xdg := range xdgModes {
			deckHomes := []struct {
				name  string
				value string
				equal bool
			}{
				{name: "equal", value: xdg.dataRoot, equal: true},
				{name: "equal with trailing slash", value: xdg.dataRoot + "/", equal: true},
				{name: "different", value: "/oracle-deck-home"},
			}
			for _, deckHome := range deckHomes {
				t.Run(profile+"/"+xdg.name+"/"+deckHome.name, func(t *testing.T) {
					got := loadLayout(t, withDeckHome(xdg.env, deckHome.value), fixedHome, profile)
					want := isolatedLayout(deckHome.value, profile)
					if deckHome.equal {
						want = loadLayout(t, xdg.env, fixedHome, profile)
					}
					if got != want {
						t.Fatalf("DECK_HOME=%q\n got %+v\nwant %+v", deckHome.value, got, want)
					}
				})
			}
		}
		// The value that would be equal if the home directory were known.
		root := "/oracle-home/.local/share/deck"
		t.Run(profile+"/no home directory", func(t *testing.T) {
			got := loadLayout(t, map[string]string{"DECK_HOME": root}, noHome, profile)
			if want := isolatedLayout(root, profile); got != want {
				t.Fatalf("DECK_HOME=%q\n got %+v\nwant %+v", root, got, want)
			}
		})
	}
}
