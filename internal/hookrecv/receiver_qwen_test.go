package hookrecv

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"testing"

	"github.com/n-orlov/deck/internal/store"
)

// qwenPayload is one captured Qwen hook payload of
// docs/spikes/captures/qwen/hook-payloads.json, with the fields of change over
// it for a case the captures do not hold.
func qwenPayload(t *testing.T, key string, change map[string]any) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../docs/spikes/captures/qwen/hook-payloads.json")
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

// qwenHookRow is one qwen row, "row-1", that the captured payloads resolve to.
type qwenHookRow struct {
	t  *testing.T
	db *store.Store
	at int64
}

const qwenCapturedSession = "78ed913b-e135-4ab0-b15d-9f8a7ee2710f"

func newQwenHookRow(t *testing.T, conversationID, status string) *qwenHookRow {
	t.Helper()
	db := newHookStore(t)
	createHookSession(t, db, "row-1", "qwen", conversationID)
	if _, err := db.DB().Exec(`UPDATE sessions SET status = ?, status_reason = 'before', status_source = 'hook', status_at = 2 WHERE id = 'row-1'`, status); err != nil {
		t.Fatal(err)
	}
	return &qwenHookRow{t: t, db: db, at: 100}
}

func (r *qwenHookRow) receive(raw []byte) Result {
	r.t.Helper()
	r.at++
	result, err := Receive(context.Background(), r.db, raw, "row-1", "", r.at)
	if err != nil {
		r.t.Fatal(err)
	}
	return result
}

func (r *qwenHookRow) row() store.Session {
	r.t.Helper()
	row, err := r.db.GetSession(context.Background(), "row-1")
	if err != nil {
		r.t.Fatal(err)
	}
	return row
}

func (r *qwenHookRow) assertRow(status, reason string) {
	r.t.Helper()
	if row := r.row(); row.Status != status || row.StatusReason != reason {
		r.t.Fatalf("row = %q/%q, want %q/%q", row.Status, row.StatusReason, status, reason)
	}
}

// qwenCase is one payload received by a row at from; a case that changes
// nothing wants from and the reason the row already had.
type qwenCase struct {
	name, key, from, status, reason, kind string
	change                                map[string]any
}

func runQwenCases(t *testing.T, cases []qwenCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := newQwenHookRow(t, qwenCapturedSession, tc.from)
			change := map[string]any{"session_id": qwenCapturedSession}
			maps.Copy(change, tc.change)
			result := row.receive(qwenPayload(t, tc.key, change))
			if result.SessionID != "row-1" || result.Kind != tc.kind {
				t.Fatalf("result = %#v, want kind %q", result, tc.kind)
			}
			row.assertRow(tc.status, tc.reason)
			var kind string
			if err := row.db.DB().QueryRow(`SELECT kind FROM events WHERE session_id = 'row-1' ORDER BY seq DESC LIMIT 1`).Scan(&kind); err != nil || kind != tc.kind {
				t.Fatalf("stored event = %q, %v; want %q", kind, err, tc.kind)
			}
		})
	}
}

// R491, row 1: SessionStart lands on idle.
func TestQwenSessionStartIsIdle(t *testing.T) {
	runQwenCases(t, []qwenCase{
		{name: "startup", key: "SessionStart.startup", from: "starting", status: "idle", reason: "startup", kind: "session_start"},
		{name: "resume", key: "SessionStart.resume", from: "starting", status: "idle", reason: "resume", kind: "session_start"},
		{name: "clear", key: "SessionStart.clear", from: "running", status: "idle", reason: "clear", kind: "session_start"},
	})
}

// R491, row 2: UserPromptSubmit is running.
func TestQwenUserPromptSubmitIsRunning(t *testing.T) {
	runQwenCases(t, []qwenCase{
		{name: "from idle", key: "UserPromptSubmit", from: "idle", status: "running", kind: "user_prompt_submitted"},
	})
}

// R491, row 3: PermissionRequest and a permission_prompt Notification wait.
func TestQwenPermissionHooksWait(t *testing.T) {
	runQwenCases(t, []qwenCase{
		{name: "permission request", key: "PermissionRequest.run_shell_command", from: "running", status: "waiting", reason: "run_shell_command", kind: "permission_request"},
		{name: "question request", key: "PermissionRequest.ask_user_question", from: "running", status: "waiting", reason: "ask_user_question", kind: "permission_request"},
		{name: "permission notification", key: "Notification.permission_prompt", from: "running", status: "waiting", reason: "permission_prompt", kind: "notification"},
	})
}

// R491, row 4: PostToolUse turns a waiting row to running and changes no other.
func TestQwenPostToolUseOnlyEndsWaiting(t *testing.T) {
	const key = "PostToolUse.run_shell_command"
	runQwenCases(t, []qwenCase{
		{name: "waiting", key: key, from: "waiting", status: "running", reason: "run_shell_command", kind: "post_tool_use"},
		{name: "running", key: key, from: "running", status: "running", reason: "before", kind: "post_tool_use"},
		{name: "idle", key: key, from: "idle", status: "idle", reason: "before", kind: "post_tool_use"},
		{name: "error", key: key, from: "error", status: "error", reason: "before", kind: "post_tool_use"},
	})
}

// R491, row 5: idle_prompt and every other notification type are no status.
func TestQwenOtherNotificationsChangeNothing(t *testing.T) {
	const key = "Notification.idle_prompt"
	runQwenCases(t, []qwenCase{
		{name: "idle_prompt while waiting", key: key, from: "waiting", status: "waiting", reason: "before", kind: "notification"},
		{name: "idle_prompt while idle", key: key, from: "idle", status: "idle", reason: "before", kind: "notification"},
		{name: "elicitation_dialog", key: key, from: "running", status: "running", reason: "before", kind: "notification", change: map[string]any{"notification_type": "elicitation_dialog"}},
		{name: "unknown type", key: key, from: "running", status: "running", reason: "before", kind: "notification", change: map[string]any{"notification_type": "auth_success"}},
	})
}

// R491: idle_prompt also fires in the middle of a turn, which stays running.
func TestQwenIdlePromptDuringATurnLeavesTheRowRunning(t *testing.T) {
	row := newQwenHookRow(t, qwenCapturedSession, "idle")
	row.receive(qwenPayload(t, "UserPromptSubmit", nil))
	result := row.receive(qwenPayload(t, "Notification.idle_prompt", nil))
	if result.Status != "" {
		t.Fatalf("idle_prompt offers the status %q", result.Status)
	}
	row.assertRow("running", "")
}

// R491, row 6: Stop is idle.
func TestQwenStopIsIdle(t *testing.T) {
	runQwenCases(t, []qwenCase{
		{name: "from running", key: "Stop", from: "running", status: "idle", kind: "stop"},
	})
}

// R491, row 7: StopFailure is error with the payload's error as the reason,
// never error_details, and the next UserPromptSubmit ends it.
func TestQwenStopFailureIsErrorUntilTheNextPrompt(t *testing.T) {
	const session = "bf826beb-a972-4744-a06b-122388ede245"
	row := newQwenHookRow(t, session, "running")
	result := row.receive(qwenPayload(t, "StopFailure", nil))
	if result.Status != "error" || result.Reason != "unknown" || result.Kind != "stop_failure" {
		t.Fatalf("result = %#v", result)
	}
	row.assertRow("error", "unknown")
	row.receive(qwenPayload(t, "UserPromptSubmit", map[string]any{"session_id": session}))
	row.assertRow("running", "")
}

// R491, rows 8 and 9: SessionEnd with reason clear is recorded and the row
// lives on; any other reason stops it.
func TestQwenSessionEndStopsUnlessItIsAClear(t *testing.T) {
	row := newQwenHookRow(t, qwenCapturedSession, "idle")
	result := row.receive(qwenPayload(t, "SessionEnd", map[string]any{"reason": "clear"}))
	if !result.InSession || result.Kind != "session_end" {
		t.Fatalf("result = %#v, want an in-session end", result)
	}
	row.assertRow("idle", "before")
	runQwenCases(t, []qwenCase{
		{name: "exit", key: "SessionEnd", from: "idle", status: "stopped", reason: "prompt_input_exit", kind: "session_end"},
		{name: "resume", key: "SessionEnd", from: "running", status: "stopped", reason: "resume", kind: "session_end", change: map[string]any{"reason": "resume"}},
		{name: "other", key: "SessionEnd", from: "waiting", status: "stopped", reason: "other", kind: "session_end", change: map[string]any{"reason": "other"}},
	})
}

// R491: after /clear the row follows the new session id, and the next hooks of
// that conversation reach it by id.
func TestQwenClearMovesTheRowToTheNewSessionID(t *testing.T) {
	row := newQwenHookRow(t, qwenCapturedSession, "idle")
	row.receive(qwenPayload(t, "SessionEnd", map[string]any{"reason": "clear"}))
	row.receive(qwenPayload(t, "SessionStart.clear", nil))
	const cleared = "9d84c946-f0f9-47c3-976e-3f018df8d837"
	if got := row.row().ConversationID; got != cleared {
		t.Fatalf("conversation id = %q, want %q", got, cleared)
	}
	row.assertRow("idle", "clear")
	row.receive(qwenPayload(t, "UserPromptSubmit", map[string]any{"session_id": cleared}))
	row.assertRow("running", "")
}

// The rules above are qwen's own: the same payloads keep their shared meaning
// on a claude row.
func TestQwenRulesStayOnQwenRows(t *testing.T) {
	db := newHookStore(t)
	createHookSession(t, db, "row-1", "claude", qwenCapturedSession)
	for i, tc := range []struct {
		raw          []byte
		status, kind string
	}{
		{qwenPayload(t, "UserPromptSubmit", nil), "running", "user_prompt_submitted"},
		{qwenPayload(t, "Notification.permission_prompt", map[string]any{"notification_type": "elicitation_dialog"}), "waiting", "notification"},
		{qwenPayload(t, "SessionEnd", map[string]any{"reason": "resume"}), "waiting", "session_end"},
	} {
		result, err := Receive(context.Background(), db, tc.raw, "row-1", "", int64(100+i))
		if err != nil {
			t.Fatal(err)
		}
		row, err := db.GetSession(context.Background(), "row-1")
		if err != nil || row.Status != tc.status || result.Kind != tc.kind {
			t.Fatalf("step %d: row %q, result %#v, %v; want %q %q", i, row.Status, result, err, tc.status, tc.kind)
		}
	}
}

// PostToolUse is qwen's: on a row of any other kind it is an unsupported event
// that stores nothing and leaves the row as it was, resolved either by the
// conversation id or by the injected row id.
func TestPostToolUseIsUnsupportedOnEveryOtherKind(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []string{"claude", "codex", "copilot", "pi", "shell"} {
		for _, sessionID := range []string{qwenCapturedSession, "another-conversation"} {
			t.Run(kind+"/"+sessionID, func(t *testing.T) {
				db := newHookStore(t)
				createHookSession(t, db, "row-1", kind, qwenCapturedSession)
				if _, err := db.DB().Exec(`UPDATE sessions SET status = 'waiting' WHERE id = 'row-1'`); err != nil {
					t.Fatal(err)
				}
				events := func() (count int) {
					t.Helper()
					if err := db.DB().QueryRow(`SELECT COUNT(*) FROM events`).Scan(&count); err != nil {
						t.Fatal(err)
					}
					return count
				}
				before, err := db.GetSession(ctx, "row-1")
				if err != nil {
					t.Fatal(err)
				}
				stored := events()
				raw := qwenPayload(t, "PostToolUse.run_shell_command", map[string]any{"session_id": sessionID})
				result, err := Receive(ctx, db, raw, "row-1", "", 100)
				if err == nil || err.Error() != `unsupported hook event "PostToolUse"` || result != (Result{}) {
					t.Fatalf("result = %#v, %v; want the unsupported event error", result, err)
				}
				if got := events(); got != stored {
					t.Fatalf("%d events stored, want none", got-stored)
				}
				after, err := db.GetSession(ctx, "row-1")
				if err != nil || !reflect.DeepEqual(after, before) {
					t.Fatalf("row changed: %#v, %v; want %#v", after, err, before)
				}
			})
		}
	}
}

// A harness that sends `error` as an object (Copilot) is still decoded.
func TestErrorTextReadsOnlyAString(t *testing.T) {
	for raw, want := range map[string]string{`"unknown"`: "unknown", `{"message":"x"}`: "", ``: ""} {
		if got := errorText(json.RawMessage(raw)); got != want {
			t.Errorf("errorText(%q) = %q, want %q", raw, got, want)
		}
	}
}

// R508: submitted_prompt is withheld like prompt.
func TestWithoutPromptTextWithholdsQwensSubmittedPrompt(t *testing.T) {
	for raw, want := range map[string]string{
		`{"prompt":"typed!","submitted_prompt":"words!!"}`: `{"prompt":"[prompt withheld: 6 bytes]","submitted_prompt":"[prompt withheld: 7 bytes]"}`,
		`{"submitted_prompt":"words!!"}`:                   `{"submitted_prompt":"[prompt withheld: 7 bytes]"}`,
		`{"submitted_prompt":null,"other":"kept"}`:         `{"submitted_prompt":null,"other":"kept"}`,
	} {
		if got := string(withoutPromptText([]byte(raw))); got != want {
			t.Errorf("withoutPromptText(%s) = %s, want %s", raw, got, want)
		}
	}
}
