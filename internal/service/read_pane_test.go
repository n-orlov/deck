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

// R557: a styled capture is cut like a plain one; the style open at the cut is
// set again and a style left open is reset.
func TestStyledTailKeepsTheStyleAcrossTheCut(t *testing.T) {
	text := "\x1b[1mgone\x1b[0m \x1b[2mdim\nstill\nlast\x1b[0m\x1b[41m\n\x1b[49m\n   \n\x1b[0m\n"
	for _, c := range []struct {
		lines int
		want  string
	}{
		{0, "\x1b[1mgone\x1b[0m \x1b[2mdim\nstill\nlast\x1b[0m\x1b[41m\x1b[0m"},
		{2, "\x1b[2mstill\nlast\x1b[0m\x1b[41m\x1b[0m"},
		{9, "\x1b[1mgone\x1b[0m \x1b[2mdim\nstill\nlast\x1b[0m\x1b[41m\x1b[0m"},
	} {
		if got := styledTail(text, c.lines); got != c.want {
			t.Errorf("styledTail(lines=%d) = %q, want %q", c.lines, got, c.want)
		}
	}
	if got := styledTail("a\x1b[m\n\x1b[44m   \x1b[m\n", 0); got != "a\x1b[m" {
		t.Errorf("closed style = %q, want nothing added", got)
	}
	if got := styledTail("\x1b[44m \x1b[0m\n\n", 0); got != "" {
		t.Errorf("blank pane = %q, want empty", got)
	}
}
