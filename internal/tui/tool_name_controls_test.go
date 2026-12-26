package tui

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/hookrecv"
	"github.com/n-orlov/deck/internal/store"
)

var sgrSequence = regexp.MustCompile("\x1b\\[[0-9;:]*m")

// R518.3 (#215): a hook whose tool name holds an OSC 52 sequence (in its 7-bit
// and 8-bit forms, with a DEL) puts none of its control characters in the
// footer of the row it made or in the event log, reason and payload columns
// alike; for `tool_name` and for agy's `toolCall.name`.
func TestHookToolNameControlCharactersReachNeitherFooterNorEventLog(t *testing.T) {
	const name = "\u009d52;c;ZXZpbA==\u009c\x1b]52;c;ZXZpbA==\a\x7f_z"
	const cleaned = "52;c;ZXZpbA==]52;c;ZXZpbA==_z"
	quoted, err := json.Marshal(name)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ agent, status, raw, footer string }{
		{"claude", "running", `{"tool_name":` + string(quoted) + `,"hook_event_name":"PermissionRequest"}`, "waiting"},
		{"agy", "waiting", `{"toolCall":{"name":` + string(quoted) + `},"hookEventName":"PostToolUse"}`, "running"},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			home := t.TempDir()
			db, err := store.OpenPath(home, filepath.Join(home, "state.db"))
			if err != nil {
				t.Fatalf("open store: %v", err)
			}
			t.Cleanup(func() { _ = db.Close() })
			if _, err := db.CreateSession(context.Background(), store.CreateSessionInput{
				ID: "row-1", Name: "row-1", CWD: "/work", Agent: tc.agent, CapturedPath: "/bin",
				Status: tc.status, StatusSource: "user", StatusAt: 1, CreatedAt: 1,
			}); err != nil {
				t.Fatalf("create session: %v", err)
			}
			if _, err := hookrecv.Receive(context.Background(), db, []byte(tc.raw), "row-1", "", 20); err != nil {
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
			if !strings.Contains(footer, tc.footer) || !strings.Contains(footer, cleaned) {
				t.Errorf("footer does not show %s with the cleaned name: %q", tc.footer, footer)
			}
			assertNoControlCharacters(t, "footer", footer)

			updated, cmd := model.Update(key("E"))
			model = updated.(Model)
			updated, _ = model.Update(cmd())
			eventLog := updated.(Model).View()
			if !strings.Contains(eventLog, cleaned) {
				t.Errorf("event log does not show the cleaned name: %q", eventLog)
			}
			assertNoControlCharacters(t, "event log", eventLog)
		})
	}
}

// assertNoControlCharacters fails for any control character of rendered text
// but its line breaks and deck's own colour sequences.
func assertNoControlCharacters(t *testing.T, what, rendered string) {
	t.Helper()
	for _, r := range sgrSequence.ReplaceAllString(rendered, "") {
		if r != '\n' && unicode.IsControl(r) {
			t.Errorf("%s holds the control character %U: %q", what, r, rendered)
			return
		}
	}
}
