package tui

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/hookrecv"
	"github.com/n-orlov/deck/internal/store"
)

// R529 (#222): a StopFailure whose error_type holds an OSC 52 sequence (in its
// 7-bit and 8-bit forms, with a DEL) puts none of its control characters in the
// footer of the row, in its detail view or in the event log.
func TestHookReasonIsDrawnWithoutControlCharacters(t *testing.T) {
	const errorType = "\u009d52;c;ZXZpbA==\u009c\x1b]52;c;ZXZpbA==\a\x7f_z"
	const cleaned = "52;c;ZXZpbA==]52;c;ZXZpbA==_z"
	quoted, err := json.Marshal(errorType)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	db, err := store.OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "row-1", Name: "row-1", CWD: "/work", Agent: "claude", CapturedPath: "/bin",
		Status: "running", StatusSource: "user", StatusAt: 1, CreatedAt: 1,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	raw := `{"hook_event_name":"StopFailure","error_type":` + string(quoted) + `}`
	if _, err := hookrecv.Receive(context.Background(), db, []byte(raw), "row-1", "", 20); err != nil {
		t.Fatalf("receive: %v", err)
	}
	session, err := db.GetSession(context.Background(), "row-1")
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	model := New(db, config.Settings{}, "")
	model.width, model.height = 220, 40
	model.sessions = []store.Session{session}
	model.selected = rowCursor(0)

	footer := model.footerLine()
	detail, _ := model.Update(key("i"))
	opened, load := model.Update(key("E"))
	if load == nil {
		t.Fatal("E issued no event log read")
	}
	loaded, _ := opened.(Model).Update(load())

	for what, view := range map[string]string{
		"footer":      footer,
		"detail view": detail.(Model).View(),
		"event log":   loaded.(Model).View(),
	} {
		if !strings.Contains(view, cleaned) {
			t.Errorf("%s does not show the cleaned reason: %q", what, view)
		}
		assertNoControlCharacters(t, what, view)
	}
}
