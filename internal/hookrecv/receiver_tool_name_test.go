package hookrecv

import (
	"context"
	"strings"
	"testing"
)

// R518.3 (#215): the reason and the stored payload hold the tool name without
// its C0, DEL and C1 characters, for applied and unresolved hooks alike.
func TestToolNameIsStrippedOfControlCharacters(t *testing.T) {
	const raw = `{"hook_event_name":"PermissionRequest","session_id":"conv-1",` +
		`"tool_name":"a\u0000b\tc\nd` + "\x7f" + `e` + "\u0080\u009f" + `f` + "\x9b" + `g h"}`
	const cleaned = "abcde" + "f�g h"
	db := newHookStore(t)
	createHookSession(t, db, "row-1", "codex", "conv-1")
	result, err := Receive(context.Background(), db, []byte(raw), "row-1", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if result.Reason != cleaned {
		t.Errorf("reason = %q, want %q", result.Reason, cleaned)
	}
	if _, err := Receive(context.Background(), db, []byte(strings.Replace(raw, "conv-1", "conv-unknown", 1)), "", "", 101); err == nil {
		t.Fatal("unresolved hook was accepted")
	}
	var events int
	if err := db.DB().QueryRow(`SELECT COUNT(*) FROM events WHERE kind = 'permission_request' AND reason = ? AND json_extract(payload, '$.tool_name') = ?`,
		cleaned, cleaned).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if events != 2 {
		t.Errorf("%d events hold the cleaned name in reason and payload, want 2", events)
	}
}

// A payload whose tool names are clean, or that holds none, is stored byte for
// byte; one that is not an object is left alone.
func TestCleanToolNamePayloadIsStoredAsItArrived(t *testing.T) {
	for _, raw := range []string{
		`{"tool_name": "Bash", "b": 1, "a": "<x>"}`,
		`{"tool_name": null, "toolCall": {"name": "run_command"}}`,
		`{"toolCall": "text"}`,
		`{"toolCall": null}`,
		`[1]`,
	} {
		if got := string(withCleanToolName([]byte(raw))); got != raw {
			t.Errorf("stored %s as %s", raw, got)
		}
	}
}
