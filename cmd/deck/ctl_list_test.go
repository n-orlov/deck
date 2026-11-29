package main

import (
	"encoding/json"
	"testing"

	"github.com/n-orlov/deck/internal/store"
)

func TestCtlStatusSourceIsLiveOnlyForHookVerdicts(t *testing.T) {
	for source, want := range map[string]string{
		"hook": "live", "probe": "sampled", "movement": "sampled", "tmux": "sampled", "user": "sampled", "": "sampled",
	} {
		if got := ctlStatusSource(source); got != want {
			t.Errorf("ctlStatusSource(%q) = %q, want %q", source, got, want)
		}
	}
}

func TestCtlSessionViewJSONKeysAndNullConversation(t *testing.T) {
	view := newCtlSessionView(store.Session{ID: "i", Name: "n", Agent: "shell", Status: "idle", StatusSource: "hook", CreatedAt: 1500})
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"id", "name", "name_source", "agent", "status", "status_source", "cwd", "permission", "group", "conversation_id", "created_at"} {
		if _, ok := got[key]; !ok {
			t.Errorf("JSON lacks key %q: %s", key, raw)
		}
	}
	if len(got) != 11 {
		t.Errorf("JSON has %d keys, want exactly 11: %s", len(got), raw)
	}
	if got["conversation_id"] != nil {
		t.Errorf("conversation_id = %v, want null", got["conversation_id"])
	}
	if got["created_at"] != "1970-01-01T00:00:01.500Z" {
		t.Errorf("created_at = %v", got["created_at"])
	}
}
