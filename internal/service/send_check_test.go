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
