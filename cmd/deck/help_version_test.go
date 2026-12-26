package main

import (
	"context"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

// helpFirstLine opens the `?` overlay of the model deck itself builds, in an
// 80x24 frame and before any scrolling, and returns its first line of text.
func helpFirstLine(t *testing.T) string {
	t.Helper()
	for _, kv := range tempDeckEnv(t) {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	logger, err := audit.New(settings.Paths, settings.Clock)
	if err != nil {
		t.Fatal(err)
	}
	registry := newAgentRegistry()
	client := tmux.Client{Socket: settings.Socket}
	svc := newSessionService(db, settings, logger, client, registry, "deck")
	var model tea.Model = newDeckModel(db, settings, svc, client, registry, func(context.Context) error { return nil })
	model, _ = model.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	model, _ = model.Update(tea.KeyMsg(tea.Key{Type: tea.KeyRunes, Runes: []rune("?")}))
	view := ansi.Strip(model.View())
	for _, line := range strings.Split(view, "\n") {
		if text := strings.Trim(line, " │╭╮┌┐─|+-"); text != "" {
			return text
		}
	}
	t.Fatalf("the help overlay has no text:\n%s", view)
	return ""
}

// printedVersion is what `deck version` prints, without its newline.
func printedVersion(t *testing.T) string {
	t.Helper()
	code, stdout, stderr := runWithEnv(t, nil, "version")
	if code != 0 {
		t.Fatalf("deck version: exit %d %q", code, stderr)
	}
	return strings.TrimSuffix(stdout, "\n")
}

// TestHelpOverlayNamesTheRunningVersion (R513): the overlay's first line names
// what `deck version` prints, for a release build and for a development one.
func TestHelpOverlayNamesTheRunningVersion(t *testing.T) {
	cases := []struct {
		name, version, revision, want string
	}{
		{"release", "v9.8.7", "", "v9.8.7"},
		{"development", "dev", "0123456789abcdef0123", "dev-0123456789ab"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			oldVersion, oldRead := version, readBuildInfo
			t.Cleanup(func() { version, readBuildInfo = oldVersion, oldRead })
			version = c.version
			readBuildInfo = func() (*debug.BuildInfo, bool) {
				return &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: c.revision}}}, true
			}
			printed := printedVersion(t)
			if want := "deck " + c.want + " " + runtime.GOOS + "/" + runtime.GOARCH; printed != want {
				t.Fatalf("deck version printed %q, want %q", printed, want)
			}
			if first := helpFirstLine(t); first != "deck help ("+printed+")" {
				t.Fatalf("the help overlay's first line is %q, want it to name %q", first, printed)
			}
		})
	}
}
