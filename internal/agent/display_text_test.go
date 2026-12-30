package agent

import "testing"

func TestDisplayTextRemovesEscapesControlsAndFormatCharacters(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"plain text, newline and tab kept", "a b\n\tc é ” ✳", "a b\n\tc é ” ✳"},
		{"7-bit OSC ended by BEL", "a\x1b]0;title\x07b", "ab"},
		{"7-bit OSC ended by ST", "a\x1b]8;;http://x\x1b\\b", "ab"},
		{"8-bit OSC and CSI", "a\u009d0;title\u009cb\u009b31mc", "abc"},
		{"8-bit OSC as bare bytes", "a\x9d0;title\x9cb\x9b31mc", "abc"},
		{"8-bit DCS, SOS, PM and APC", "a\u0090q\u009cb\u0098s\u009cc\u009ep\u009cd\u009fq\u009ce", "abcde"},
		{"charset designation", "a\x1b(Bb\x1b[mc", "abc"},
		{"C0, DEL and C1 controls", "a\x00\x01\x07\x08\r\x0b\x0c\x7fb\u0080\u0085c\x80d", "abcd"},
		{"format characters", "a\u200b\u200f\u202a\u202e\u2060\u2064\u2066\u2069\u00ad\u061c\u180e\ufeff\U000e0041b", "ab"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := DisplayText(tc.in); got != tc.want {
				t.Fatalf("DisplayText(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
