package agent

import "testing"

// R557: only SGR sequences survive; every other escape sequence and control
// character goes, as in StripTerminalText.
func TestStripTerminalTextKeepSGRKeepsOnlySGR(t *testing.T) {
	for in, want := range map[string]string{
		"\x1b[2mdim\x1b[0m":                            "\x1b[2mdim\x1b[0m",
		"\x1b[m\x1b[38;5;9m\x1b[4:3mx\n\ty":            "\x1b[m\x1b[38;5;9m\x1b[4:3mx\n\ty",
		"\x1b]8;;http://e.test\x1b\\link\x1b]8;;\x07":  "link",
		"\x0elqk\x0f\r\x00\x7f\u009b31m":               "lqk31m",
		"\x1b[2Ja\x1b[?25mb\x1b[>4;2mc\x1b[1 md\x1b(0": "abcd0",
		"\x1bP1$r0m\x1b\\a\x1b7b\x1b":                  "ab",
	} {
		if got := StripTerminalTextKeepSGR(in); got != want {
			t.Errorf("StripTerminalTextKeepSGR(%q) = %q, want %q", in, got, want)
		}
	}
}
