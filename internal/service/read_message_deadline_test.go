package service

import (
	"context"
	"errors"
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
