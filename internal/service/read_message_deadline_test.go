package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/agent"
)

// blockedReader is a transcript read stuck in a file operation: it ignores
// TranscriptInput.Done and returns only when released.
type blockedReader struct {
	release chan struct{}
	reply   string
}

func (r blockedReader) LastAssistantMessage(agent.TranscriptInput) (string, error) {
	<-r.release
	return r.reply, nil
}

// doneReader returns the reply at once unless Done is already closed.
type doneReader struct{}

func (doneReader) LastAssistantMessage(in agent.TranscriptInput) (string, error) {
	if in.Done != nil {
		select {
		case <-in.Done:
			return "", agent.ErrTranscriptReadStopped
		default:
		}
	}
	return "the reply", nil
}

// The wait's deadline releases the caller of a transcript read at expiry, even
// when the read itself is stuck, and the reply it later produces is never
// returned.
func TestReadTranscriptUnderReleasesAtTheDeadlineAndDropsLateEvidence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	reader := blockedReader{release: make(chan struct{}), reply: "late reply"}
	started := time.Now()
	text, err := readTranscriptUnder(ctx, reader, agent.TranscriptInput{Done: ctx.Done()})
	close(reader.release)
	if text != "" || !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > time.Second {
		t.Fatalf("got %q, %v after %s; want no text and the deadline error promptly", text, err, time.Since(started))
	}
}

// A read that returns after the context ended is dropped even when it won the
// race against Done; one inside the deadline is returned as before.
func TestReadTranscriptUnderNeverReturnsAReadThatFinishedAfterExpiry(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	text, err := readTranscriptUnder(ctx, doneReader{}, agent.TranscriptInput{Done: ctx.Done()})
	if text != "the reply" || err != nil {
		t.Fatalf("live context: got %q, %v", text, err)
	}
	cancel()
	text, err = readTranscriptUnder(ctx, doneReader{}, agent.TranscriptInput{Done: ctx.Done()})
	if text != "" || err == nil {
		t.Fatalf("expired context: got %q, %v; want no text and an error", text, err)
	}
}

// With the real Pi adapter, a read whose wait has already expired stops in
// the lookup and returns no reply although the transcript holds one; within
// the deadline the same read returns it.
func TestReadTranscriptUnderStopsTheRealPiLookupAtExpiry(t *testing.T) {
	const id = "5e6f7a8b-9c0d-4e1f-8a2b-4c5d6e7f8a9b"
	home := t.TempDir()
	dir := filepath.Join(home, ".pi", "agent", "sessions", "--work-proj--")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 600; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("2026-%05d_other.jsonl", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	body := `{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"the reply"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "2026-99999_"+id+".jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	live := context.Background()
	in := agent.TranscriptInput{Done: live.Done(), Home: home, CWD: "/work/proj", ConversationID: id}
	if text, err := readTranscriptUnder(live, agent.NewPi(), in); text != "the reply" || err != nil {
		t.Fatalf("live context: got %q, %v", text, err)
	}
	expired, cancel := context.WithTimeout(context.Background(), -time.Second)
	defer cancel()
	in.Done = expired.Done()
	if text, err := readTranscriptUnder(expired, agent.NewPi(), in); text != "" || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expired context: got %q, %v; want no text and the deadline error", text, err)
	}
}
