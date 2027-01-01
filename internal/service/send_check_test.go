package service

import (
	"context"
	"errors"
	"testing"
)

// R556: once the send's time is over no step before the typing lets the message
// through, one that went well included, and its own cause stays readable.
func TestSendExpired(t *testing.T) {
	live := context.Background()
	over, cancel := context.WithCancel(live)
	cancel()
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
	} {
		got := sendExpired(tc.ctx, tc.err)
		if errors.Is(got, ErrSendExpired) != tc.expired || tc.err != nil && !errors.Is(got, tc.err) || !tc.expired && tc.err == nil && got != nil {
			t.Errorf("%s: %v, want expired = %v with the cause %v", tc.name, got, tc.expired, tc.err)
		}
	}
}
