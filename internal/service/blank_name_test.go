package service

import (
	"testing"
	"time"
)

func TestDerivedSessionName(t *testing.T) {
	now := time.Date(2025, 8, 20, 14, 43, 0, 0, time.UTC)
	cases := []struct {
		name  string
		cwd   string
		taken map[string]bool
		want  string
	}{
		{"plain", "/work/api", nil, "api-0820-1443"},
		{"trailing slash", "/work/api/", nil, "api-0820-1443"},
		{"dots kept", "/work/a.b", nil, "a.b-0820-1443"},
		{"first suffix", "/work/api", map[string]bool{"api-0820-1443": true}, "api-0820-1443-2"},
		{"first FREE suffix", "/work/api", map[string]bool{"api-0820-1443": true, "api-0820-1443-2": true, "api-0820-1443-4": true}, "api-0820-1443-3"},
		{"basename starting with # (R459)", "/work/#7", nil, "7-0820-1443"},
		{"basename of only # (R459)", "/work/##", nil, "session-0820-1443"},
		{"basename with control characters (R458)", "/work/a\x1b[2Jb\x07c", nil, "abc-0820-1443"},
		{"basename with an OSC title (R458)", "/work/\x1b]0;pwned\x07api", nil, "api-0820-1443"},
		{"other dir unaffected", "/work/web", map[string]bool{"api-0820-1443": true}, "web-0820-1443"},
	}
	for _, tc := range cases {
		if got := DerivedSessionName(tc.cwd, now, tc.taken); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	early := time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC)
	if got := DerivedSessionName("/w/p", early, nil); got != "p-0102-0304" {
		t.Errorf("zero padding: %q", got)
	}
}
