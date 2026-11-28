package hookrecv

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestWithoutPromptTextKeepsOnlyTheLength(t *testing.T) {
	const secret = "hunter2 \"quoted\"\nsecond line"
	raw := []byte(`{"hook_event_name":"UserPromptSubmit","prompt":` + mustJSON(t, secret) + `,"session_id":"abc"}`)
	got := withoutPromptText(raw)
	if strings.Contains(string(got), "hunter2") || strings.Contains(string(got), "second line") {
		t.Fatalf("stored payload %s still holds the prompt text", got)
	}
	var fields map[string]string
	if err := json.Unmarshal(got, &fields); err != nil {
		t.Fatalf("stored payload %s is not JSON: %v", got, err)
	}
	if fields["session_id"] != "abc" || fields["hook_event_name"] != "UserPromptSubmit" {
		t.Fatalf("stored payload %s lost its other fields", got)
	}
	if want := "[prompt withheld: 28 bytes]"; fields["prompt"] != want {
		t.Fatalf("prompt = %q, want %q", fields["prompt"], want)
	}
}

func TestWithoutPromptTextLeavesOtherPayloadsAsTheyArrived(t *testing.T) {
	for _, raw := range []string{
		`{"hook_event_name":"Stop","session_id":"abc"}`,
		`{"hook_event_name":"UserPromptSubmit","prompt":5}`,
		`not json`,
	} {
		if got := string(withoutPromptText([]byte(raw))); got != raw {
			t.Errorf("withoutPromptText(%s) = %s, want it unchanged", raw, got)
		}
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}
