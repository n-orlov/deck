package service

import "testing"

func TestPaneTailDropsTrailingBlankRowsAndKeepsTheLastRows(t *testing.T) {
	body := []byte("a\nb\nc\nd\n\n   \n\n")
	for _, c := range []struct {
		lines int
		want  string
	}{{0, "a\nb\nc\nd"}, {2, "c\nd"}, {10, "a\nb\nc\nd"}} {
		if got := paneTail(body, c.lines); got != c.want {
			t.Errorf("paneTail(lines=%d) = %q, want %q", c.lines, got, c.want)
		}
	}
	if got := paneTail([]byte("\n\n"), 0); got != "" {
		t.Errorf("blank pane = %q, want empty", got)
	}
}
