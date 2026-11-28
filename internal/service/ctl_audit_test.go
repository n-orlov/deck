package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

func TestDigestMessageIsByteLengthAndTwelveHexDigitsOfSHA256(t *testing.T) {
	message := "héllo, wörld"
	sum := sha256.Sum256([]byte(message))
	got := DigestMessage(message)
	if got.Bytes != len(message) || got.Bytes == len([]rune(message)) {
		t.Fatalf("Bytes = %d, want the byte length %d", got.Bytes, len(message))
	}
	if want := hex.EncodeToString(sum[:])[:12]; got.SHA256 != want || len(got.SHA256) != 12 {
		t.Fatalf("SHA256 = %q, want %q", got.SHA256, want)
	}
}

func TestRecordCtlWritesOneEventAndOneAuditLineAndNeverTheText(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	clock, _ := config.NewClock("2025-01-02T03:04:05Z", "")
	paths := config.Paths{Home: home, LogDir: filepath.Join(home, "log"), StateDB: filepath.Join(home, "state.db")}
	db, err := store.Open(paths)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	logger, err := audit.New(paths, clock)
	if err != nil {
		t.Fatal(err)
	}
	session, err := db.CreateSession(ctx, store.CreateSessionInput{ID: "ctl-audit", Name: "audited", CWD: home, Agent: "shell", CapturedPath: "/bin", Status: "idle", StatusSource: "test", StatusAt: 1, CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	svc := Service{Store: db, Audit: logger, Clock: clock}
	text := "never-written-secret-text"
	if err := svc.RecordCtl(ctx, session.ID, "send", &text); err != nil {
		t.Fatal(err)
	}
	if err := svc.RecordCtl(ctx, session.ID, "stop", nil); err != nil {
		t.Fatal(err)
	}
	events, err := db.ListEvents(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]store.Event{}
	for _, event := range events {
		if strings.HasPrefix(event.Kind, "ctl.") {
			if _, dup := kinds[event.Kind]; dup {
				t.Fatalf("two %q events", event.Kind)
			}
			kinds[event.Kind] = event
		}
	}
	digest := DigestMessage(text)
	var payload audit.MessageDigest
	if err := json.Unmarshal([]byte(kinds["ctl.send"].Payload), &payload); err != nil || payload != digest {
		t.Fatalf("ctl.send payload = %q (%v), want %+v", kinds["ctl.send"].Payload, err, digest)
	}
	if stop, ok := kinds["ctl.stop"]; !ok || stop.Payload != "" || stop.SessionID != session.ID {
		t.Fatalf("ctl.stop event = %+v, %v, want one with no payload", stop, ok)
	}
	log, err := os.ReadFile(logger.Path())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(log)), "\n")
	var sent struct {
		Event     string               `json:"event"`
		SessionID string               `json:"session_id"`
		Message   *audit.MessageDigest `json:"message"`
	}
	var ctlLines int
	for _, line := range lines {
		if strings.Contains(line, `"event":"ctl.`) {
			ctlLines++
		}
		if strings.Contains(line, `"event":"ctl.send"`) {
			if err := json.Unmarshal([]byte(line), &sent); err != nil {
				t.Fatal(err)
			}
		}
		if strings.Contains(line, `"event":"ctl.stop"`) && strings.Contains(line, `"message"`) {
			t.Fatalf("the ctl.stop line carries a message: %s", line)
		}
	}
	if ctlLines != 2 || sent.SessionID != session.ID || sent.Message == nil || *sent.Message != digest {
		t.Fatalf("audit ctl lines = %d, send line = %+v, want 2 and digest %+v", ctlLines, sent, digest)
	}
	if strings.Contains(string(log), text) {
		t.Fatalf("the audit log holds the message text: %s", log)
	}
	for _, event := range events {
		if strings.Contains(event.Payload+event.Reason, text) {
			t.Fatalf("event %+v holds the message text", event)
		}
	}
}

func TestRecordCtlRefusesAnIncompleteService(t *testing.T) {
	if err := (Service{}).RecordCtl(context.Background(), "x", "stop", nil); err == nil {
		t.Fatal("RecordCtl on an empty service succeeded")
	}
}
