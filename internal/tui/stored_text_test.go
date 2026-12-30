package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// hostileText is a stored text carrying an OSC sequence in 7-bit and in 8-bit
// form (encoded and as bare bytes), U+202E, U+2066 and two other controls. Drawn
// clean it reads tag+"ABCDEFG".
func hostileText(tag string) string {
	return tag + "A\x1b]0;osc-seven\x07B\u009d0;osc-eight\u009cC\x9d0;osc-bare\x9cD\u202eE\u2066F\x01\u0085G"
}

// TestStoredTextIsDrawnCleanAndStoredUnchanged is R545 (#229): the five places
// that draw stored text show none of its escapes, controls or format
// characters, and the columns keep the original bytes.
func TestStoredTextIsDrawnCleanAndStoredUnchanged(t *testing.T) {
	db := openEventLogTestStore(t)
	ctx := context.Background()
	created, err := db.CreateSession(ctx, store.CreateSessionInput{
		ID: "s1", Name: "hostile", CWD: "/tmp", CapturedPath: "/usr/bin", Agent: "claude", Status: "running", StatusSource: "hook", StatusAt: 1, CreatedAt: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	lastMessage := hostileText("msg") + "\nsecond-line"
	statusReason, payload := hostileText("why"), hostileText("load")
	if err := db.UpdateSessionStatus(ctx, store.StatusUpdateInput{
		SessionID: created.ID, Status: "waiting", Source: "hook", At: 2, EventKind: "notification",
		Reason: statusReason, Payload: payload, LastMessage: lastMessage,
	}); err != nil {
		t.Fatal(err)
	}
	session, err := db.GetSession(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}

	model := New(db, config.Settings{}, "")
	model.width, model.height = 240, 100
	model.sessions = []store.Session{session}
	model.selected = rowCursor(0)

	list := model.View()
	detail := model
	detail.detail = true
	log := model
	log.eventLogOpen = true
	loaded := log.loadEventLog().(eventLogLoaded)
	log.eventLogRows, log.eventLogErr = loaded.events, loaded.err
	detailView, logView := detail.View(), log.View()

	for _, place := range []struct{ name, view, want string }{
		{"last message", detailView, "msgABCDEFG"},
		{"last message keeps its newline", detailView, "second-line"},
		{"event reason", logView, "whyABCDEFG"},
		{"event payload", logView, "loadABCDEFG"},
		{"status reason in the list", list, "waiting · whyABCDEFG"},
		{"status reason in the detail view", detailView, "whyABCDEFG"},
	} {
		if !strings.Contains(place.view, place.want) {
			t.Errorf("%s: view lacks %q:\n%q", place.name, place.want, place.view)
		}
	}
	for name, view := range map[string]string{"list": list, "detail": detailView, "event log": logView} {
		for _, bad := range []string{"\x1b]", "osc-seven", "osc-eight", "osc-bare", "\x07", "\x01", "\x9d0", "\u009d", "\u009c", "\u0085", "\u202e", "\u2066"} {
			if strings.Contains(view, bad) {
				t.Errorf("%s view draws %q:\n%q", name, bad, view)
			}
		}
	}

	after, err := db.GetSession(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.LastMessage != lastMessage || after.StatusReason != statusReason {
		t.Fatalf("stored session text changed: last message %q, status reason %q", after.LastMessage, after.StatusReason)
	}
	events, err := db.ListEvents(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Kind == "notification" {
			if event.Reason != statusReason || event.Payload != payload {
				t.Fatalf("stored event text changed: reason %q, payload %q", event.Reason, event.Payload)
			}
			return
		}
	}
	t.Fatalf("no notification event stored: %+v", events)
}
