package service

import (
	"context"
	"errors"
	"testing"
	"time"
)

type lapsedContext struct{ context.Context }

func (lapsedContext) Deadline() (time.Time, bool) { return time.Now().Add(-time.Second), true }

// R556: once the send's time is over no step before the typing lets the message
// through, one that went well included, and its own cause stays readable.
func TestSendExpired(t *testing.T) {
	live := context.Background()
	over, cancel := context.WithCancel(live)
	cancel()
	// The deadline has passed by the clock; the timer has not fired.
	lapsed := lapsedContext{live}
	for _, tc := range []struct {
		name    string
		ctx     context.Context
		err     error
		expired bool
	}{
		{"in time", live, nil, false},
		{"a refusal in time", live, ErrDialogOnPane, false},
		{"too late", over, nil, true},
		{"a refusal too late", over, ErrDialogOnPane, true},
		{"past the deadline", lapsed, nil, true},
		{"a failure past the deadline", lapsed, context.DeadlineExceeded, true},
	} {
		got := sendExpired(tc.ctx, tc.err)
		if errors.Is(got, ErrSendExpired) != tc.expired || tc.err != nil && !errors.Is(got, tc.err) || !tc.expired && tc.err == nil && got != nil {
			t.Errorf("%s: %v, want expired = %v with the cause %v", tc.name, got, tc.expired, tc.err)
		}
	}
}

// R556: the screen is the capture's last rows, and it keeps the style that the
// rows above it left open.
func TestScreenRows(t *testing.T) {
	for _, tc := range []struct {
		name, capture, want string
		height              int
	}{
		{"cut", "a\nb\nc\nd\n", "c\nd\n", 2},
		{"blank rows are rows", "a\n\nc\n\n", "c\n\n", 2},
		{"no rows above", "a\nb\n", "a\nb\n", 2},
		{"fewer rows than the screen", "a\n", "a\n", 5},
		{"a style left open", "\x1b[2ma\nb\n", "\x1b[2mb\n", 1},
		{"a style closed again", "\x1b[2ma\x1b[0m\nb\n", "b\n", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := screenRows(tc.capture, tc.height); got != tc.want {
				t.Errorf("screenRows(%q, %d) = %q, want %q", tc.capture, tc.height, got, tc.want)
			}
		})
	}
}
