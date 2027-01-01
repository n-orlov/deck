package agent

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxHarnessNameRunes bounds an adopted harness title (SPEC §8 "Adopting a
// harness name"): the longest name any supported harness accepts for itself.
const MaxHarnessNameRunes = 200

// Per-harness limits on a name deck pushes into a running harness.
const (
	copilotNameMaxRunes = 100
	claudeNameMaxRunes  = 200
)

// namePrefixes are the decorations a harness puts in front of its title: the
// Claude Code activity glyph, its spinner frames and Pi's `π - ` product
// prefix. They are display chrome, never part of the name.
var namePrefixes = []string{"✳", "✶", "✻", "✽", "✢", "·", "⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏", "π -", "π–", "π—"}

// SanitiseHarnessName turns a title a harness reported into a name deck may
// store, or "" when nothing usable is left (SPEC §8). The title is untrusted
// input: terminal escape sequences and C0/C1 control characters are removed,
// whitespace runs collapse to one space, a leading glyph prefix is stripped
// and the result is cut to MaxHarnessNameRunes. "" means no adoption.
func SanitiseHarnessName(raw string) string {
	cleaned := collapseSpace(stripControl(stripEscapes(raw)))
	for {
		next := stripNamePrefix(TrimLeadingHash(cleaned))
		if next == cleaned {
			break
		}
		cleaned = next
	}
	return truncateRunes(cleaned, MaxHarnessNameRunes)
}

// TrimLeadingHash is the stored form of a session name: surrounding space and
// every leading `#` removed (SPEC §8, R459), because `#<n>` is how ctl and the
// scripts built on it address a session by id and a name must never read as
// one. "" when nothing but `#` and space was there, so the caller's blank-name
// rule applies.
func TrimLeadingHash(name string) string {
	return strings.TrimSpace(strings.TrimLeftFunc(name, func(r rune) bool { return r == '#' || unicode.IsSpace(r) }))
}

// stripEscapes removes CSI, OSC/DCS/APC/PM/SOS strings and two-byte ESC
// sequences, whole, so no parameter text is left behind as part of the name.
func stripEscapes(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); {
		if s[i] != 0x1b {
			out.WriteByte(s[i])
			i++
			continue
		}
		i = skipEscape(s, i)
	}
	return out.String()
}

// skipEscape returns the index after the escape sequence that starts at s[i].
func skipEscape(s string, i int) int {
	if i+1 >= len(s) {
		return i + 1
	}
	switch s[i+1] {
	case '[':
		return skipCSI(s, i+2)
	case ']', 'P', 'X', '^', '_':
		return skipString(s, i+2)
	}
	return i + 2
}

// skipCSI skips parameter and intermediate bytes up to and including the final byte.
func skipCSI(s string, i int) int {
	for i < len(s) {
		c := s[i]
		i++
		if c >= 0x40 && c <= 0x7e {
			break
		}
	}
	return i
}

// skipString skips a string-terminated sequence (OSC and friends) to BEL or ST.
func skipString(s string, i int) int {
	for i < len(s) {
		if s[i] == 0x07 {
			return i + 1
		}
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
			return i + 2
		}
		i++
	}
	return i
}

// sgrSequence is a CSI sequence that sets colour or style (SGR): parameters of
// digits, ";" and ":" ended by "m", with no private marker or intermediate byte.
var sgrSequence = regexp.MustCompile("^\x1b\\[[0-9;:]*m$")

// StripTerminalTextKeepSGR is StripTerminalText with the SGR sequences of s
// kept, for `read --pane --ansi` (SPEC §3.4): every other escape sequence and
// control character goes as it does there.
func StripTerminalTextKeepSGR(s string) string {
	var out strings.Builder
	for {
		start := strings.IndexByte(s, 0x1b)
		if start < 0 {
			out.WriteString(StripTerminalText(s))
			return out.String()
		}
		out.WriteString(StripTerminalText(s[:start]))
		end := skipEscape(s, start)
		if sgrSequence.MatchString(s[start:end]) {
			out.WriteString(s[start:end])
		}
		s = s[end:]
	}
}

// stripControl drops C0, DEL and C1 controls and invalid UTF-8, turning the
// whitespace controls (tab, newline, CR) into a space first.
func stripControl(s string) string {
	var out strings.Builder
	for _, r := range s {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			out.WriteByte(' ')
		case r == utf8.RuneError, unicode.IsControl(r), isFormatOverride(r):
		default:
			out.WriteRune(r)
		}
	}
	return out.String()
}

// isFormatOverride is a bidi control, zero-width or other invisible format
// character, which can disguise a name in a list the user reads: U+200B-200F,
// U+202A-202E, U+2060-2064 (word joiner and invisible operators), U+2066-2069,
// U+00AD (soft hyphen), U+061C (Arabic letter mark), U+180E (Mongolian vowel
// separator), U+FEFF and the tag block U+E0000-E007F.
func isFormatOverride(r rune) bool {
	for _, span := range formatOverrideRanges {
		if r >= span[0] && r <= span[1] {
			return true
		}
	}
	return false
}

// formatOverrideRanges are the inclusive rune ranges isFormatOverride names.
var formatOverrideRanges = [...][2]rune{
	{0x200b, 0x200f}, {0x202a, 0x202e}, {0x2060, 0x2064}, {0x2066, 0x2069},
	{0x00ad, 0x00ad}, {0x061c, 0x061c}, {0x180e, 0x180e}, {0xfeff, 0xfeff},
	{0xe0000, 0xe007f},
}

// NameComparisonForm is a name as the collision check compares it: escapes,
// controls and invisible format characters removed and whitespace collapsed,
// but neither prefix-stripped nor truncated, so a "-2" suffix always changes it.
func NameComparisonForm(name string) string {
	return collapseSpace(stripControl(stripEscapes(name)))
}

func collapseSpace(s string) string { return strings.Join(strings.Fields(s), " ") }

// stripNamePrefix removes leading glyph-prefix decorations, repeatedly.
func stripNamePrefix(s string) string {
	for {
		trimmed := s
		for _, prefix := range namePrefixes {
			if rest, ok := strings.CutPrefix(s, prefix); ok && prefixEnds(rest) {
				trimmed = strings.TrimSpace(rest)
				break
			}
		}
		if trimmed == s {
			return s
		}
		s = trimmed
	}
}

// prefixEnds reports whether a glyph is a whole prefix: followed by a space,
// or by nothing. A glyph glued to a word ("*args") is part of the title.
func prefixEnds(rest string) bool { return rest == "" || rest[0] == ' ' }

func truncateRunes(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:limit]))
}

// SanitisePushName returns the name deck may push into a running agent of
// kind: the harness-name sanitiser, then the harness's own limits (Copilot
// 1-100 runes with no `"`, Claude at most 200 runes). ok is false when
// nothing is left, because a blank name is never passed to a harness.
func SanitisePushName(kind, name string) (string, bool) {
	clean := collapseSpace(stripControl(stripEscapes(name)))
	switch kind {
	case "copilot":
		clean = truncateRunes(strings.ReplaceAll(clean, `"`, "'"), copilotNameMaxRunes)
	case "claude":
		clean = truncateRunes(clean, claudeNameMaxRunes)
	default:
		clean = truncateRunes(clean, MaxHarnessNameRunes)
	}
	return clean, clean != ""
}

// nameFlagSpelled returns `-n` or `--name` when arg spells the launch-name
// flag in any form a CLI parser reads as one: bare, `--name=<x>`, `-n=<x>` or
// the attached short form `-nFOO`. It returns "" for every other argument.
func nameFlagSpelled(arg string) string {
	if arg == "--name" || strings.HasPrefix(arg, "--name=") {
		return "--name"
	}
	if strings.HasPrefix(arg, "-n") {
		return "-n"
	}
	return ""
}

// CleanName is a name with terminal escape sequences, C0/C1 control
// characters and invisible format characters removed (tab, newline and CR
// become a space), and nothing else changed: no collapsing, no cut, no `#`
// rule. It is how ctl prints any name, cwd or group a row holds, so a value
// stored before names were sanitised cannot reach a terminal (SPEC §3.4, R458).
func CleanName(s string) string { return stripControl(stripEscapes(s)) }

// StripEscapes removes terminal escape sequences (CSI, OSC, DCS and the other
// string forms, two-byte escapes) whole, parameter text included, and leaves
// every other byte as it was. A name field's paste runs through it before the
// line editor drops control characters, so a pasted `ESC[31m` cannot leave its
// `[31m` behind in the name (SPEC §3.2, R458).
func StripEscapes(s string) string { return stripEscapes(s) }

// StoredName is the form a user-supplied session name is stored in (SPEC §3.2,
// §8, R458, R459): CleanName, then TrimLeadingHash. "" when nothing is left, so
// the caller's blank-name rule applies.
func StoredName(name string) string { return TrimLeadingHash(CleanName(name)) }

// StripTerminalText is a block of agent text made safe to print to a terminal:
// escape sequences (CSI, OSC, DCS and the other string forms, two-byte
// escapes) and every control character except newline and tab are removed,
// invalid UTF-8 included. Everything else, the text's own newlines and tabs
// above all, is kept (SPEC §3.4, R458). A carriage return is dropped: it would
// let a line overwrite the one before it.
func StripTerminalText(s string) string {
	var out strings.Builder
	for _, r := range stripEscapes(s) {
		if r == '\n' || r == '\t' || (r != utf8.RuneError && !unicode.IsControl(r)) {
			out.WriteRune(r)
		}
	}
	return out.String()
}
