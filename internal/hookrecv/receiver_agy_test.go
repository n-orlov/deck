package hookrecv

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"strings"
	"testing"
)

// The conversation of most captured agy payloads, and that of the captured
// question dialog's.
const (
	agyCapturedConversation = "48f6497e-f46b-45c7-8372-7ff6eeaa639c"
	agyOtherConversation    = "35f49226-a3bc-4b39-97fa-161b105652e0"
)

// agyPayload is one captured Antigravity hook payload of
// docs/spikes/captures/agy/hook-payloads.json, with the fields of change over
// it for a case the captures do not hold.
func agyPayload(t *testing.T, key string, change map[string]any) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../docs/spikes/captures/agy/hook-payloads.json")
	if err != nil {
		t.Fatal(err)
	}
	var captured map[string]map[string]any
	if err := json.Unmarshal(raw, &captured); err != nil {
		t.Fatal(err)
	}
	if captured[key] == nil {
		t.Fatalf("no captured payload %q", key)
	}
	payload := maps.Clone(captured[key])
	maps.Copy(payload, change)
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

// newAgyHookRow is one agy row, "row-1", that the captured payloads resolve to.
func newAgyHookRow(t *testing.T, conversationID, status string) *qwenHookRow {
	t.Helper()
	db := newHookStore(t)
	createHookSession(t, db, "row-1", "agy", conversationID)
	if _, err := db.DB().Exec(`UPDATE sessions SET status = ?, status_reason = 'before', status_source = 'hook', status_at = 2 WHERE id = 'row-1'`, status); err != nil {
		t.Fatal(err)
	}
	return &qwenHookRow{t: t, db: db, at: 100}
}

func assertAgyConversation(t *testing.T, row *qwenHookRow, want string) {
	t.Helper()
	if got := row.row().ConversationID; got != want {
		t.Fatalf("conversation id = %q, want %q", got, want)
	}
}

func assertLastEventKind(t *testing.T, row *qwenHookRow, want string) {
	t.Helper()
	var kind string
	if err := row.db.DB().QueryRow(`SELECT kind FROM events WHERE session_id = 'row-1' ORDER BY seq DESC LIMIT 1`).Scan(&kind); err != nil || kind != want {
		t.Fatalf("stored event = %q, %v; want %q", kind, err, want)
	}
}

// R496: SessionStart records the conversation id and changes no status.
func TestAgySessionStartRecordsTheConversationAndNoStatus(t *testing.T) {
	for _, status := range []string{"starting", "idle", "running", "waiting"} {
		t.Run(status, func(t *testing.T) {
			row := newAgyHookRow(t, "", status)
			result := row.receive(agyPayload(t, "SessionStart", nil))
			if result.SessionID != "row-1" || result.Kind != "session_start" || result.Status != "" {
				t.Fatalf("result = %#v, want a session_start with no status", result)
			}
			row.assertRow(status, "before")
			assertAgyConversation(t, row, agyCapturedConversation)
			assertLastEventKind(t, row, "session_start")
		})
	}
}

// R496: PreInvocation is running.
func TestAgyPreInvocationIsRunning(t *testing.T) {
	for _, status := range []string{"starting", "idle", "waiting", "error"} {
		t.Run(status, func(t *testing.T) {
			row := newAgyHookRow(t, agyCapturedConversation, status)
			result := row.receive(agyPayload(t, "PreInvocation", nil))
			if result.Kind != "user_prompt_submitted" || result.Status != "running" {
				t.Fatalf("result = %#v", result)
			}
			row.assertRow("running", "")
			assertLastEventKind(t, row, "user_prompt_submitted")
		})
	}
}

// R496: Stop is idle.
func TestAgyStopIsIdle(t *testing.T) {
	for _, status := range []string{"running", "waiting"} {
		t.Run(status, func(t *testing.T) {
			row := newAgyHookRow(t, agyCapturedConversation, status)
			result := row.receive(agyPayload(t, "Stop", nil))
			if result.Kind != "stop" || result.Status != "idle" {
				t.Fatalf("result = %#v", result)
			}
			row.assertRow("idle", "")
			assertLastEventKind(t, row, "stop")
		})
	}
}

// R496: PostToolUse turns a waiting row to running and leaves any other row
// unchanged.
func TestAgyPostToolUseOnlyEndsWaiting(t *testing.T) {
	for _, tc := range []struct{ key, conversation, from, status, reason string }{
		{"PostToolUse.run_command", agyCapturedConversation, "waiting", "running", "run_command"},
		{"PostToolUse.ask_question", agyOtherConversation, "waiting", "running", "ask_question"},
		{"PostToolUse.run_command", agyCapturedConversation, "running", "running", "before"},
		{"PostToolUse.run_command", agyCapturedConversation, "idle", "idle", "before"},
		{"PostToolUse.run_command", agyCapturedConversation, "starting", "starting", "before"},
		{"PostToolUse.run_command", agyCapturedConversation, "error", "error", "before"},
	} {
		t.Run(tc.key+" on "+tc.from, func(t *testing.T) {
			row := newAgyHookRow(t, tc.conversation, tc.from)
			result := row.receive(agyPayload(t, tc.key, nil))
			if result.Kind != "post_tool_use" {
				t.Fatalf("result = %#v", result)
			}
			row.assertRow(tc.status, tc.reason)
			assertLastEventKind(t, row, "post_tool_use")
		})
	}
}

// R496: a payload whose conversationId differs from its rootConversationId
// belongs to a sub-agent and changes nothing: not the status, not the row's
// conversation id and no event.
func TestAgySubAgentPayloadChangesNothing(t *testing.T) {
	sub := map[string]any{"conversationId": "b7a0c1d2-0000-4000-8000-000000000001"}
	for _, key := range []string{"SessionStart", "PreInvocation", "PostToolUse.run_command", "Stop"} {
		for _, status := range []string{"idle", "waiting"} {
			t.Run(key+" on "+status, func(t *testing.T) {
				row := newAgyHookRow(t, agyCapturedConversation, status)
				before := row.row()
				result := row.receive(agyPayload(t, key, sub))
				if result != (Result{}) {
					t.Fatalf("result = %#v, want the zero result", result)
				}
				if after := row.row(); !reflect.DeepEqual(after, before) {
					t.Fatalf("row changed: %#v, want %#v", after, before)
				}
				var events int
				if err := row.db.DB().QueryRow(`SELECT COUNT(*) FROM events`).Scan(&events); err != nil || events != 0 {
					t.Fatalf("%d events stored, %v; want none", events, err)
				}
			})
		}
	}
}

// R496: after /clear, the next prompt's new id becomes the row's id, from its
// SessionStart or, should that be missed, from its PreInvocation; and the hooks
// after it reach the row by that id.
func TestAgyNextPromptAfterClearMovesTheRowToTheNewConversation(t *testing.T) {
	fresh := map[string]any{"conversationId": agyOtherConversation, "rootConversationId": agyOtherConversation}
	for name, keys := range map[string][]string{
		"SessionStart first": {"SessionStart", "PreInvocation"},
		"PreInvocation only": {"PreInvocation"},
	} {
		t.Run(name, func(t *testing.T) {
			row := newAgyHookRow(t, agyCapturedConversation, "idle")
			for _, key := range keys {
				row.receive(agyPayload(t, key, fresh))
			}
			assertAgyConversation(t, row, agyOtherConversation)
			row.assertRow("running", "")
			// With no row id in the pane, only the conversation id can find it.
			result, err := Receive(context.Background(), row.db, agyPayload(t, "Stop", fresh), "", "", 200)
			if err != nil || result.SessionID != "row-1" {
				t.Fatalf("result = %#v, %v", result, err)
			}
			row.assertRow("idle", "")
		})
	}
}

// R496: a resumed conversation sends no SessionStart, and its first
// PreInvocation works the same: running, on the row's conversation.
func TestAgyResumedConversationStartsWithPreInvocation(t *testing.T) {
	for name, conversation := range map[string]string{"the row's id": agyCapturedConversation, "a row with no id": ""} {
		t.Run(name, func(t *testing.T) {
			row := newAgyHookRow(t, conversation, "starting")
			row.receive(agyPayload(t, "PreInvocation", nil))
			row.assertRow("running", "")
			assertAgyConversation(t, row, agyCapturedConversation)
		})
	}
}

// R496: only a SessionStart and a PreInvocation name the pane's conversation; a
// late Stop or PostToolUse of an earlier one does not move the row back.
func TestAgyStopAndPostToolUseDoNotMoveTheConversation(t *testing.T) {
	for _, key := range []string{"Stop", "PostToolUse.run_command"} {
		row := newAgyHookRow(t, agyOtherConversation, "idle")
		row.receive(agyPayload(t, key, nil))
		assertAgyConversation(t, row, agyOtherConversation)
	}
}

// A hook of a launch the row has replaced is recorded and neither applied nor
// followed.
func TestAgyHookOfAReplacedLaunchChangesNothing(t *testing.T) {
	row := newAgyHookRow(t, agyOtherConversation, "idle")
	if _, err := row.db.DB().Exec(`UPDATE sessions SET launch_lease_owner = 'launcher#current' WHERE id = 'row-1'`); err != nil {
		t.Fatal(err)
	}
	result, err := Receive(context.Background(), row.db, agyPayload(t, "PreInvocation", nil), "row-1", "replaced", 100)
	if err != nil || !result.Superseded {
		t.Fatalf("result = %#v, %v", result, err)
	}
	row.assertRow("idle", "before")
	assertAgyConversation(t, row, agyOtherConversation)
}

// Deck never subscribes PreToolUse or PostInvocation, and agy's events are
// agy's alone: each stores nothing and leaves the row as it was.
func TestAgyUnsubscribedEventsAndOtherKindsStoreNothing(t *testing.T) {
	cases := []struct{ kind, key string }{
		{"agy", "PreToolUse.run_command"},
		{"agy", "PostInvocation"},
		{"claude", "PreInvocation"},
		{"qwen", "PostToolUse.run_command"},
		{"shell", "Stop"},
	}
	for _, tc := range cases {
		t.Run(tc.kind+" "+tc.key, func(t *testing.T) {
			db := newHookStore(t)
			createHookSession(t, db, "row-1", tc.kind, agyCapturedConversation)
			before, err := db.GetSession(context.Background(), "row-1")
			if err != nil {
				t.Fatal(err)
			}
			result, err := Receive(context.Background(), db, agyPayload(t, tc.key, nil), "row-1", "", 100)
			event, _, _ := strings.Cut(tc.key, ".")
			if err == nil || err.Error() != `unsupported hook event "`+event+`"` || result != (Result{}) {
				t.Fatalf("result = %#v, %v; want the unsupported event error", result, err)
			}
			var events int
			if err := db.DB().QueryRow(`SELECT COUNT(*) FROM events`).Scan(&events); err != nil || events != 0 {
				t.Fatalf("%d events stored, %v; want none", events, err)
			}
			after, err := db.GetSession(context.Background(), "row-1")
			if err != nil || !reflect.DeepEqual(after, before) {
				t.Fatalf("row changed: %#v, %v; want %#v", after, err, before)
			}
		})
	}
}

// R508: lastUserInput is withheld like prompt, and a tool call that is not an
// object names no tool.
func TestAgyLastUserInputIsWithheldAndAnOddToolCallHasNoName(t *testing.T) {
	got := string(withoutPromptText([]byte(`{"lastUserInput":"words!!","hookEventName":"Stop"}`)))
	if want := `{"hookEventName":"Stop","lastUserInput":"[prompt withheld: 7 bytes]"}`; got != want {
		t.Errorf("stored payload = %s, want %s", got, want)
	}
	for raw, want := range map[string]string{`{"name":"run_command"}`: "run_command", `"x"`: "", ``: ""} {
		if got := agyToolName(json.RawMessage(raw)); got != want {
			t.Errorf("agyToolName(%q) = %q, want %q", raw, got, want)
		}
	}
}

// R498: PostToolUse on a running row changes no status, yet is newer evidence
// than a pane sample taken before it, so it advances hook_at.
func TestAgyPostToolUseOnRunningAdvancesTheHookClock(t *testing.T) {
	for status, want := range map[string]int64{"running": 101, "idle": 0} {
		row := newAgyHookRow(t, agyCapturedConversation, status)
		row.receive(agyPayload(t, "PostToolUse.run_command", nil))
		if got := row.row(); got.HookAt != want || got.StatusAt != 2 || got.StatusReason != "before" {
			t.Errorf("%s: hook_at %d status_at %d reason %q, want hook_at %d and no other change", status, got.HookAt, got.StatusAt, got.StatusReason, want)
		}
	}
}
