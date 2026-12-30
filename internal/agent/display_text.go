package agent

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// eightBitEscapes maps the 8-bit (C1) forms of the escape introducers, and of
// ST, to their 7-bit spelling.
var eightBitEscapes = map[rune]string{
	0x90: "\x1bP", 0x98: "\x1bX", 0x9b: "\x1b[", 0x9c: "\x1b\\",
	0x9d: "\x1b]", 0x9e: "\x1b^", 0x9f: "\x1b_",
}

// intermediateEscape is an escape sequence with intermediate bytes, such as the
// charset designation `ESC ( B`.
var intermediateEscape = regexp.MustCompile("\x1b[ -/]+[0-~]")

// DisplayText is a stored text as the TUI draws it (SPEC §11): terminal escape
// sequences in their 7-bit and 8-bit forms are removed whole, as are C0 and C1
// controls other than newline and tab, invalid UTF-8 and the invisible format
// characters a harness title loses (SPEC §8). It is for drawing only; the
// stored text is never rewritten.
func DisplayText(s string) string {
	plain := StripTerminalText(intermediateEscape.ReplaceAllString(sevenBitEscapes(s), ""))
	return strings.Map(func(r rune) rune {
		if isFormatOverride(r) {
			return -1
		}
		return r
	}, plain)
}

// sevenBitEscapes rewrites every 8-bit escape introducer, encoded as UTF-8 or
// left as a bare byte, into its 7-bit form and leaves all else as it was.
func sevenBitEscapes(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			r = rune(s[i])
		}
		if seq, ok := eightBitEscapes[r]; ok {
			out.WriteString(seq)
		} else {
			out.WriteString(s[i : i+size])
		}
		i += size
	}
	return out.String()
}
