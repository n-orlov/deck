package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// R493: deck does not assign an agy conversation id, so its rows offer neither
// a conversation lock nor fresh-once: the resume-mode chooser refuses to open,
// also for a row that already has an id.
func TestAgyRowOffersNoConversationLockOrFreshOnce(t *testing.T) {
	model := NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorAndRegistry(
		openStoreForLastCreateAgent(t), config.Settings{}, "", nil, nil, nil, nil, nil, nil,
		func(context.Context, string, string) (store.Session, error) {
			t.Error("a resume mode was persisted for an agy row")
			return store.Session{}, nil
		}, nil, allKindsRegistry(),
	)
	model.sessions = []store.Session{{ID: "s1", Name: "alpha", Agent: "agy", Status: "running", ConversationID: "conv-1", ResumeState: "auto"}}
	model.selected = rowCursor(0)

	got, _ := model.Update(key("i"))
	model = got.(Model)
	got, _ = model.Update(key("c"))
	model = got.(Model)
	if model.pinning {
		t.Fatal("the resume-mode chooser opened on an agy row")
	}
	if want := "agy has no conversation id to lock or restart fresh"; !strings.Contains(model.attachError, want) {
		t.Fatalf("attach error = %q, want it to say %q", model.attachError, want)
	}
}
