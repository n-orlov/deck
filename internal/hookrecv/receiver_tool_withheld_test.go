package hookrecv

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

const toolMarker = "tool-marker-5d0c91e7"

// R518.1 (#213): a marker in each of tool_input, tool_response, toolCall.args
// and result of a qwen or agy PostToolUse is nowhere in the events table, and
// the tool's name is kept: applied, superseded and unresolved hooks alike.
func TestPostToolUseStoresNoToolInputOrOutput(t *testing.T) {
	tool := map[string]any{"command": "<" + toolMarker + ">"}
	marked := map[string]any{"tool_input": tool, "tool_response": tool, "result": toolMarker}
	with := func(change map[string]any, name string) map[string]any {
		change["toolCall"] = map[string]any{"id": "call-1", "name": name, "args": tool}
		for key, value := range marked {
			change[key] = value
		}
		return change
	}
	kinds := []struct {
		kind, name, row string
		payload         []byte
		unresolved      []byte
	}{
		{"qwen", "run_shell_command", "conv-1",
			qwenPayload(t, "PostToolUse.run_shell_command", with(map[string]any{"session_id": "conv-1"}, "run_shell_command")),
			qwenPayload(t, "PostToolUse.run_shell_command", with(map[string]any{"session_id": "conv-unknown"}, "run_shell_command"))},
		{"agy", "run_command", agyCapturedConversation,
			agyPayload(t, "PostToolUse.run_command", with(map[string]any{}, "run_command")),
			agyPayload(t, "PostToolUse.run_command", with(map[string]any{"conversationId": "conv-unknown", "rootConversationId": "conv-unknown"}, "run_command"))},
	}
	for _, tc := range kinds {
		t.Run(tc.kind, func(t *testing.T) {
			db := newHookStore(t)
			createHookSession(t, db, "row-1", tc.kind, tc.row)
			receive := func(raw []byte, rowID, generation string, at int64) {
				_, err := Receive(context.Background(), db, raw, rowID, generation, at)
				if err != nil && rowID != "" {
					t.Fatal(err)
				}
			}
			receive(tc.payload, "row-1", "", 100)
			if _, err := db.DB().Exec(`UPDATE sessions SET launch_lease_owner = 'launcher#current' WHERE id = 'row-1'`); err != nil {
				t.Fatal(err)
			}
			receive(tc.payload, "row-1", "replaced", 101)
			receive(tc.unresolved, "", "", 102)

			rows, err := db.DB().Query(`SELECT kind, reason, payload FROM events WHERE kind LIKE 'post_tool_use%'`)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			stored := 0
			for rows.Next() {
				var kind, reason, payload string
				if err := rows.Scan(&kind, &reason, &payload); err != nil {
					t.Fatal(err)
				}
				stored++
				assertToolNameOnly(t, kind, payload, tc.name)
			}
			if stored != 3 {
				t.Errorf("%d post_tool_use events stored, want applied, superseded and orphan", stored)
			}
			var leaked int
			if err := db.DB().QueryRow(`SELECT COUNT(*) FROM events WHERE instr(coalesce(payload,'') || coalesce(reason,'') || kind, ?) > 0`, toolMarker).Scan(&leaked); err != nil || leaked != 0 {
				t.Errorf("%d events hold the marker, %v", leaked, err)
			}
		})
	}
}

// assertToolNameOnly fails when the stored payload holds the marker or lost the
// tool's name (tool_name for qwen, toolCall.name for agy).
func assertToolNameOnly(t *testing.T, kind, payload, name string) {
	t.Helper()
	if strings.Contains(payload, toolMarker) {
		t.Errorf("the %s event holds tool content: %s", kind, payload)
	}
	var fields struct {
		ToolName string `json:"tool_name"`
		ToolCall struct {
			Name string `json:"name"`
		} `json:"toolCall"`
	}
	if err := json.Unmarshal([]byte(payload), &fields); err != nil {
		t.Fatalf("stored %s payload %s is not JSON: %v", kind, payload, err)
	}
	if fields.ToolCall.Name != name {
		t.Errorf("the %s event's toolCall.name = %q, want %q", kind, fields.ToolCall.Name, name)
	}
	if strings.Contains(payload, `"tool_name"`) && fields.ToolName != name {
		t.Errorf("the %s event's tool_name = %q, want %q", kind, fields.ToolName, name)
	}
}

// R518.1: each withheld value records its length; a payload that is not an
// object, or whose toolCall is not one, is left as it arrived.
func TestWithoutToolContentKeepsOnlyTheLength(t *testing.T) {
	for raw, want := range map[string]string{
		`{"result":"ab","tool_name":"x"}`:            `{"result":"[tool data withheld: 4 bytes]","tool_name":"x"}`,
		`{"toolCall":{"args":{"a":1},"name":"<x>"}}`: `{"toolCall":{"args":"[tool data withheld: 7 bytes]","name":"<x>"}}`,
		`{"toolCall":"x","tool_input":null}`:         `{"toolCall":"x","tool_input":"[tool data withheld: 4 bytes]"}`,
		`{"toolCall":{"name":"x"}}`:                  `{"toolCall":{"name":"x"}}`,
		`not json`:                                   `not json`,
	} {
		if got := string(withoutToolContent([]byte(raw))); got != want {
			t.Errorf("withoutToolContent(%s) = %s, want %s", raw, got, want)
		}
	}
}
