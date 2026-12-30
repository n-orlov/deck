package agent

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestReadTrustDialogReadsOptionsAndCursor (R522): the Claude and agy
// folder-trust dialogs give their labels in screen order and the one under the
// cursor, on either option.
func TestReadTrustDialogReadsOptionsAndCursor(t *testing.T) {
	claude := claudeTrustCapture(t, "waiting-trust-folder.txt")
	claudeYes := claudeTrustEdited(t, claude, "❯ No, exit", "  No, exit")
	claudeYes = claudeTrustEdited(t, claudeYes, "   Yes, I trust this folder", " ❯ Yes, I trust this folder")
	home := claudeTrustEdited(t, claude, "Yes, I trust this folder", "Yes, I trust this repository and my home folder")
	wrapped := claudeTrustEdited(t, claude, "Yes, I trust this folder", "Yes, I trust this repository and my\n   home folder")
	agyPane, err := os.ReadFile(filepath.Join("testdata", "probes", "agy", "waiting-trust.txt"))
	if err != nil {
		t.Fatal(err)
	}
	agyNo := claudeTrustEdited(t, string(agyPane), "> Yes, I trust this folder", "  Yes, I trust this folder")
	agyNo = claudeTrustEdited(t, agyNo, "  No, exit", "> No, exit")

	claudeOptions := []string{"No, exit", "Yes, I trust this folder"}
	agyOptions := []string{"Yes, I trust this folder", "No, exit"}
	for name, tc := range map[string]struct {
		adapter Adapter
		pane    string
		want    TrustDialog
	}{
		"claude on no":      {NewClaude(), claude, TrustDialog{claudeOptions, 0}},
		"claude on yes":     {NewClaude(), claudeYes, TrustDialog{claudeOptions, 1}},
		"claude 160":        {NewClaude(), claudeTrustCapture(t, "waiting-trust-folder-160.txt"), TrustDialog{claudeOptions, 0}},
		"claude CRLF":       {NewClaude(), strings.ReplaceAll(claude, "\n", "\r\n"), TrustDialog{claudeOptions, 0}},
		"claude other home": {NewClaude(), home, TrustDialog{[]string{"No, exit", "Yes, I trust this repository and my home folder"}, 0}},
		"claude wrapped":    {NewClaude(), wrapped, TrustDialog{[]string{"No, exit", "Yes, I trust this repository and my home folder"}, 0}},
		"agy on yes":        {Agy{}, string(agyPane), TrustDialog{agyOptions, 0}},
		"agy on no":         {Agy{}, agyNo, TrustDialog{agyOptions, 1}},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := ReadTrustDialog(tc.adapter, tc.pane)
			if !ok || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ReadTrustDialog = %+v, %v, want %+v", got, ok, tc.want)
			}
		})
	}
}

// TestReadTrustDialogRefusesOtherScreens (R522): another dialog, the older
// Claude wording, a quoted dialog, a dialog with no single cursor and a kind
// with no supported dialog give nothing.
func TestReadTrustDialogRefusesOtherScreens(t *testing.T) {
	claude := claudeTrustCapture(t, "waiting-trust-folder.txt")
	noCursor := claudeTrustEdited(t, claude, "❯ No, exit", "  No, exit")
	twoCursors := claudeTrustEdited(t, claude, "   Yes, I trust", " ❯ Yes, I trust")
	older := "Do you trust the files in this folder?\n\n ❯ 1. Yes, proceed\n   2. No, exit\n\n enter to confirm · esc to cancel\n"
	strayLine := claudeTrustEdited(t, claude, " ❯ No, exit", "   of something\n ❯ No, exit")
	agy := agyCapture(t, "waiting-trust.txt")
	agyNoQuestion := claudeTrustEdited(t, agy, "Do you trust the contents of this project?\n", "")
	agyOtherQuestion := claudeTrustEdited(t, agy, "of this project?", "of this project? Surely.")
	agyNoPermission := claudeTrustEdited(t, agy, "Antigravity CLI requires permission", "Antigravity CLI asks")
	agyWrappedOption := claudeTrustEdited(t, agy, "> Yes, I trust this folder", "> Yes, I trust\nthis folder")
	agyOtherOption := claudeTrustEdited(t, agy, "  No, exit", "  Never")
	quoted := "● The dialog reads:\n\n" + strings.TrimRight(claude, "\n") + "\n\n● That is all.\n\n" + claudeComposer
	for name, tc := range map[string]struct {
		adapter Adapter
		pane    string
	}{
		"claude permission":     {NewClaude(), claudeTrustCapture(t, "waiting-permission.txt")},
		"claude older wording":  {NewClaude(), older},
		"claude quoted":         {NewClaude(), quoted},
		"claude no cursor":      {NewClaude(), noCursor},
		"claude two cursors":    {NewClaude(), twoCursors},
		"claude stray line":     {NewClaude(), strayLine},
		"agy permission":        {Agy{}, claudeTrustCapture(t, "../agy/waiting-permission.txt")},
		"agy claude dialog":     {Agy{}, claude},
		"agy no question":       {Agy{}, agyNoQuestion},
		"agy other question":    {Agy{}, agyOtherQuestion},
		"agy no permission":     {Agy{}, agyNoPermission},
		"agy wrapped option":    {Agy{}, agyWrappedOption},
		"agy other option":      {Agy{}, agyOtherOption},
		"codex claude dialog":   {Codex{}, claude},
		"copilot claude dialog": {Copilot{}, claude},
	} {
		t.Run(name, func(t *testing.T) {
			if got, ok := ReadTrustDialog(tc.adapter, tc.pane); ok {
				t.Fatalf("ReadTrustDialog = %+v, want none", got)
			}
		})
	}
}
