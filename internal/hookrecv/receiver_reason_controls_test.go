package hookrecv

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode"
)

// reasonField is one of the six payload values a hook's stored reason or
// payload takes besides the tool name (R529, #222): the row it is sent to, the
// event around it, and an ordinary value of it.
type reasonField struct {
	name, agent, origin, payload, field, value string
}

var reasonFields = []reasonField{
	{name: "source", agent: "claude", payload: `{"hook_event_name": "SessionStart", "session_id": "conv-1", "source": %s}`, field: "source", value: "startup"},
	{name: "notification_type", agent: "claude", payload: `{"hook_event_name": "Notification", "session_id": "conv-1", "notification_type": %s}`, field: "notification_type", value: "permission_prompt"},
	{name: "error_type", agent: "claude", payload: `{"hook_event_name": "StopFailure", "session_id": "conv-1", "error_type": %s}`, field: "error_type", value: "rate_limit"},
	{name: "reason", agent: "claude", payload: `{"hook_event_name": "SessionEnd", "session_id": "conv-1", "reason": %s}`, field: "reason", value: "logout"},
	{name: "stopReason", agent: "copilot", origin: "agentStop", payload: `{"sessionId": "conv-1", "stopReason": %s}`, field: "stopReason", value: "max_tokens"},
	{name: "qwen error", agent: "qwen", payload: `{"hook_event_name": "StopFailure", "session_id": "conv-1", "error": %s}`, field: "error", value: "server_error"},
}

// raw is the field's payload holding value.
func (f reasonField) raw(t *testing.T, value string) []byte {
	t.Helper()
	quoted, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return []byte(strings.Replace(f.payload, "%s", string(quoted), 1))
}

// hookRecord is what one delivery left behind: the row and its newest event.
type hookRecord struct {
	status, statusReason, eventReason, payload string
	result                                     Result
}

// deliver sends raw to a new row of the field's kind.
func (f reasonField) deliver(t *testing.T, raw []byte) hookRecord {
	t.Helper()
	db := newHookStore(t)
	createHookSession(t, db, "row-1", f.agent, "conv-1")
	var got hookRecord
	var err error
	got.result, err = ReceiveFrom(context.Background(), db, raw, Origin{SessionID: "row-1", Event: f.origin}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.DB().QueryRow(`SELECT status, COALESCE(status_reason, '') FROM sessions WHERE id = 'row-1'`).
		Scan(&got.status, &got.statusReason); err != nil {
		t.Fatal(err)
	}
	if err := db.DB().QueryRow(`SELECT COALESCE(reason, ''), payload FROM events WHERE session_id = 'row-1' ORDER BY seq DESC LIMIT 1`).
		Scan(&got.eventReason, &got.payload); err != nil {
		t.Fatal(err)
	}
	return got
}

// storedValue is the string a stored payload holds under key.
func storedValue(t *testing.T, payload, key string) string {
	t.Helper()
	var fields map[string]any
	if err := json.Unmarshal([]byte(payload), &fields); err != nil {
		t.Fatalf("stored payload %q: %v", payload, err)
	}
	value, ok := fields[key].(string)
	if !ok {
		t.Fatalf("stored payload %q holds no string %q", payload, key)
	}
	return value
}

func TestHookReasonFieldsAreStrippedOfControlCharacters(t *testing.T) {
	controls := []struct{ name, sequence, left string }{
		{"escape sequence", "\x1b]777;deck-marker\a", "]777;deck-marker"},
		{"C1 control", "\u009b31m", "31m"},
	}
	for _, f := range reasonFields {
		for _, c := range controls {
			t.Run(f.name+"/"+c.name, func(t *testing.T) {
				got := f.deliver(t, f.raw(t, f.value+c.sequence))
				want := f.value + c.left
				for what, value := range map[string]string{
					"result reason":  got.result.Reason,
					"event reason":   got.eventReason,
					"stored payload": storedValue(t, got.payload, f.field),
				} {
					if value != want {
						t.Errorf("%s = %q, want %q", what, value, want)
					}
				}
				if strings.ContainsFunc(got.statusReason, unicode.IsControl) {
					t.Errorf("row reason = %q", got.statusReason)
				}
				// A notification type deck does not know stays unknown: cleaning
				// it does not make it the permission prompt it resembles.
				if f.field == "notification_type" {
					if got.status != "starting" {
						t.Errorf("row status = %q, want it unchanged", got.status)
					}
				} else if got.statusReason != want {
					t.Errorf("row reason = %q, want %q", got.statusReason, want)
				}

				// A hook no row answers to is preserved, and cleaned the same.
				db := newHookStore(t)
				if _, err := ReceiveFrom(context.Background(), db, f.raw(t, f.value+c.sequence), Origin{Event: f.origin}, 100); err == nil {
					t.Fatal("unresolved hook was accepted")
				}
				var reason, payload string
				if err := db.DB().QueryRow(`SELECT COALESCE(reason, ''), payload FROM events WHERE session_id IS NULL`).
					Scan(&reason, &payload); err != nil {
					t.Fatal(err)
				}
				if strings.ContainsFunc(reason, unicode.IsControl) {
					t.Errorf("orphan reason = %q", reason)
				}
				if value := storedValue(t, payload, f.field); value != want {
					t.Errorf("orphan payload = %q, want %q", value, want)
				}
			})
		}
	}
}

// R529: a payload without control characters is stored as it arrived, and the
// last assistant message keeps its line breaks.
func TestCleanHookPayloadIsStoredAsItArrived(t *testing.T) {
	type row struct {
		f     reasonField
		value string
	}
	var rows []row
	for _, f := range reasonFields {
		rows = append(rows, row{f, f.value + " <a> & \"b\""})
	}
	rows = append(rows, row{reasonField{
		name: "last_assistant_message", agent: "claude", field: "last_assistant_message",
		payload: `{"session_id": "conv-1", "last_assistant_message": %s, "hook_event_name": "Stop"}`,
	}, "one\ntwo\r\n\tthree"})
	for _, tc := range rows {
		t.Run(tc.f.name, func(t *testing.T) {
			raw := tc.f.raw(t, tc.value)
			got := tc.f.deliver(t, raw)
			if got.payload != string(raw) {
				t.Errorf("stored %s as %s", raw, got.payload)
			}
			if tc.f.field == "last_assistant_message" && got.result.Message != tc.value {
				t.Errorf("message = %q, want %q", got.result.Message, tc.value)
			}
		})
	}
}

// R529: what a SessionEnd means is read from its reason as it came. `clear`
// with a control character in it is not `clear`, so the row stops, for Claude
// and for Qwen's own rule alike.
func TestSessionEndReasonIsDecidedFromTheRawValue(t *testing.T) {
	for _, agent := range []string{"claude", "qwen"} {
		for _, value := range []string{"clear\x1b", "\u009bclear", "cle\aar"} {
			f := reasonField{agent: agent, payload: `{"hook_event_name": "SessionEnd", "session_id": "conv-1", "reason": %s}`}
			got := f.deliver(t, f.raw(t, value))
			if got.status != "stopped" || got.result.InSession {
				t.Errorf("%s %q: status = %q, in session = %v, want stopped", agent, value, got.status, got.result.InSession)
			}
			if got.statusReason != "clear" {
				t.Errorf("%s %q: row reason = %q, want clear", agent, value, got.statusReason)
			}
		}
	}
}
