package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"testing"

	"github.com/n-orlov/deck/internal/store"
)

// R508: a unique message sent to a qwen session is in no prompt field of a
// stored event, the events that apply nothing included, and in no log line.
func TestHookStoresNoQwenPromptAnywhereUnderTheDataRoot(t *testing.T) {
	const message = "qwen-unique-message-7f3a9c51"
	captured, err := os.ReadFile("../../docs/spikes/captures/qwen/hook-payloads.json")
	if err != nil {
		t.Fatal(err)
	}
	var payloads map[string]map[string]any
	if err := json.Unmarshal(captured, &payloads); err != nil {
		t.Fatal(err)
	}
	f := newEventHookFixture(t, "qwen", "idle")
	submit := func(change map[string]any) string {
		payload := maps.Clone(payloads["UserPromptSubmit"])
		payload["prompt"], payload["submitted_prompt"] = message, message
		maps.Copy(payload, change)
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		return string(encoded)
	}
	run := func(payload, rowID, generation string) {
		t.Helper()
		t.Setenv("DECK_SESSION_ID", rowID)
		t.Setenv("DECK_LAUNCH_GENERATION", generation)
		var stderr bytes.Buffer
		runHookCommand(f.settings, bytes.NewReader([]byte(payload)), &stderr)
		if bytes.Contains(stderr.Bytes(), []byte(message)) {
			t.Fatalf("the hook printed the prompt: %s", stderr.String())
		}
	}
	applied := submit(map[string]any{"session_id": "conv-1"})
	run(applied, "row-1", "")
	// Ignored: an event deck records and never applies, a kind of notification
	// that is no status and an event deck does not subscribe to.
	run(submit(map[string]any{"session_id": "conv-1", "hook_event_name": "PostToolUse"}), "row-1", "")
	run(submit(map[string]any{"session_id": "conv-1", "hook_event_name": "Notification", "notification_type": "idle_prompt"}), "row-1", "")
	run(submit(map[string]any{"session_id": "conv-1", "hook_event_name": "PreToolUse"}), "row-1", "")
	// Mismatched: a conversation and row deck does not hold.
	run(submit(map[string]any{"session_id": "conv-unknown"}), "", "")

	db, err := store.Open(f.paths)
	if err != nil {
		t.Fatal(err)
	}
	// Superseded: a hook of a launch the row has moved past.
	if _, err := db.DB().Exec(`UPDATE sessions SET launch_lease_owner = 'launcher#current-launch' WHERE id = 'row-1'`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	run(applied, "row-1", "replaced-launch")

	db, err = store.Open(f.paths)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.DB().Query(`SELECT kind, payload FROM events WHERE payload <> ''`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	kinds := map[string]bool{}
	for rows.Next() {
		var kind, payload string
		if err := rows.Scan(&kind, &payload); err != nil {
			t.Fatal(err)
		}
		kinds[kind] = true
		if bytes.Contains([]byte(payload), []byte(message)) {
			t.Fatalf("the %s event holds the prompt: %s", kind, payload)
		}
	}
	for _, kind := range []string{"user_prompt_submitted", "post_tool_use", "notification", "user_prompt_submitted.superseded"} {
		if !kinds[kind] {
			t.Errorf("no %s event was stored; stored kinds are %v", kind, kinds)
		}
	}
	var orphans int
	if err := db.DB().QueryRow(`SELECT COUNT(*) FROM events WHERE session_id IS NULL AND kind = 'user_prompt_submitted'`).Scan(&orphans); err != nil || orphans != 1 {
		t.Errorf("orphan events = %d, %v; want 1", orphans, err)
	}
	// Every file of the data root, the logs and the database with its journal.
	root, err := os.OpenRoot(f.paths.Home)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	scanned := 0
	err = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		content, err := root.ReadFile(path)
		if err != nil {
			return err
		}
		scanned++
		if bytes.Contains(content, []byte(message)) {
			t.Errorf("%s holds the prompt", path)
		}
		return nil
	})
	if err != nil || scanned < 2 {
		t.Fatalf("scanned %d files, %v", scanned, err)
	}
}

// R508: a unique message sent to an agy session, which every agy payload
// carries as lastUserInput, is in no prompt field of a stored event, the
// ignored and mismatched ones included, and in no log line.
func TestHookStoresNoAgyPromptAnywhereUnderTheDataRoot(t *testing.T) {
	const message = "agy-unique-message-2b8e4d07"
	captured, err := os.ReadFile("../../docs/spikes/captures/agy/hook-payloads.json")
	if err != nil {
		t.Fatal(err)
	}
	var payloads map[string]map[string]any
	if err := json.Unmarshal(captured, &payloads); err != nil {
		t.Fatal(err)
	}
	f := newEventHookFixture(t, "agy", "idle")
	// conversation is both ids of the payload, unless change says otherwise.
	run := func(key, conversation string, change map[string]any, rowID, generation string) {
		t.Helper()
		payload := maps.Clone(payloads[key])
		if payload == nil {
			t.Fatalf("no captured payload %q", key)
		}
		payload["lastUserInput"] = message
		payload["conversationId"], payload["rootConversationId"] = conversation, conversation
		maps.Copy(payload, change)
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("DECK_SESSION_ID", rowID)
		t.Setenv("DECK_LAUNCH_GENERATION", generation)
		var stderr bytes.Buffer
		runHookCommand(f.settings, bytes.NewReader(encoded), &stderr)
		if bytes.Contains(stderr.Bytes(), []byte(message)) {
			t.Fatalf("the hook printed the prompt: %s", stderr.String())
		}
	}
	run("SessionStart", "conv-1", nil, "row-1", "")
	run("PreInvocation", "conv-1", nil, "row-1", "")
	// Ignored: a tool that ran with no dialog, a sub-agent's event and the two
	// events deck does not subscribe to.
	run("PostToolUse.run_command", "conv-1", nil, "row-1", "")
	run("PreInvocation", "conv-1", map[string]any{"conversationId": "conv-sub"}, "row-1", "")
	run("PreToolUse.run_command", "conv-1", nil, "row-1", "")
	run("PostInvocation", "conv-1", nil, "row-1", "")
	run("Stop", "conv-1", nil, "row-1", "")
	// Mismatched: a conversation and row deck does not hold.
	run("PreInvocation", "conv-unknown", nil, "", "")

	// Superseded: a hook of a launch the row has moved past.
	db, err := store.Open(f.paths)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB().Exec(`UPDATE sessions SET launch_lease_owner = 'launcher#current-launch' WHERE id = 'row-1'`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	run("PreInvocation", "conv-1", nil, "row-1", "replaced-launch")

	assertStoredWithoutPrompt(t, f, message, "session_start", "user_prompt_submitted", "post_tool_use", "stop", "user_prompt_submitted.superseded")
}

// assertStoredWithoutPrompt fails when message is in a stored payload or in any
// file of the data root (the logs and the database with its journal), when one
// of kinds was never stored, or when the unresolved hook left no orphan event.
func assertStoredWithoutPrompt(t *testing.T, f eventHookFixture, message string, kinds ...string) {
	t.Helper()
	db, err := store.Open(f.paths)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.DB().Query(`SELECT kind, payload FROM events WHERE payload <> ''`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	stored := map[string]bool{}
	for rows.Next() {
		var kind, payload string
		if err := rows.Scan(&kind, &payload); err != nil {
			t.Fatal(err)
		}
		stored[kind] = true
		if bytes.Contains([]byte(payload), []byte(message)) {
			t.Fatalf("the %s event holds the prompt: %s", kind, payload)
		}
	}
	for _, kind := range kinds {
		if !stored[kind] {
			t.Errorf("no %s event was stored; stored kinds are %v", kind, stored)
		}
	}
	var orphans int
	if err := db.DB().QueryRow(`SELECT COUNT(*) FROM events WHERE session_id IS NULL AND kind = 'user_prompt_submitted'`).Scan(&orphans); err != nil || orphans != 1 {
		t.Errorf("orphan events = %d, %v; want 1", orphans, err)
	}
	root, err := os.OpenRoot(f.paths.Home)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	scanned := 0
	err = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		content, err := root.ReadFile(path)
		if err != nil {
			return err
		}
		scanned++
		if bytes.Contains(content, []byte(message)) {
			t.Errorf("%s holds the prompt", path)
		}
		return nil
	})
	if err != nil || scanned < 2 {
		t.Fatalf("scanned %d files, %v", scanned, err)
	}
}
