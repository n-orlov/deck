package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// R522: the dialog's frame reads the same wherever the cursor is, differs for
// another folder path, and ignores what is under the key hint.
func TestTrustDialogFrameIgnoresOnlyTheCursor(t *testing.T) {
	read := func(path ...string) string {
		pane, err := os.ReadFile(filepath.Join(append([]string{"..", "..", "docs", "spikes", "captures"}, path...)...))
		if err != nil {
			t.Fatal(err)
		}
		return string(pane)
	}
	for name, tc := range map[string]struct {
		adapter  Adapter
		pane     string
		from, to string
		path     string
	}{
		"claude": {NewClaude(), read("claude", "waiting-trust-folder.txt"),
			" ❯ No, exit\n   Yes, I trust this folder", "   No, exit\n ❯ Yes, I trust this folder", "/home/dev/work/project"},
		"agy": {Agy{}, read("agy", "waiting-trust.txt"),
			"> Yes, I trust this folder\n  No, exit", "  Yes, I trust this folder\n> No, exit", "/awork"},
	} {
		t.Run(name, func(t *testing.T) {
			if !ReadsTrustDialog(tc.adapter) {
				t.Fatal("the adapter reads no trust dialog")
			}
			frame := TrustDialogFrame(tc.adapter, tc.pane)
			moved := strings.Replace(tc.pane, tc.from, tc.to, 1)
			if moved == tc.pane || !strings.Contains(frame, tc.path) {
				t.Fatalf("frame = %q, moved = %q", frame, moved)
			}
			if TrustDialogFrame(tc.adapter, moved) != frame || TrustDialogFrame(tc.adapter, tc.pane+"\na footer") != frame {
				t.Fatal("moving the cursor or a line under the hint changed the frame")
			}
			if TrustDialogFrame(tc.adapter, strings.Replace(tc.pane, tc.path, "/elsewhere", 1)) == frame {
				t.Fatal("another folder path reads as the same dialog")
			}
		})
	}
	if ReadsTrustDialog(NewShell()) || TrustDialogFrame(NewShell(), "anything") != "" {
		t.Fatal("a kind with no supported dialog was read")
	}
}
