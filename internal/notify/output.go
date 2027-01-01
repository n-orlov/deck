package notify

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf16"
)

// A hook's captured output is whatever the script printed, so a value can be in
// it re-encoded or re-laid-out, and the tail buffer can have cut one in two
// (SPEC §10.1). This file is what the output gets beyond Redact.

// minLineBytes is the shortest line, without its indent, of a value of several
// lines that is masked on its own: shorter ones are ordinary text such as "}".
const minLineBytes = 8

// outputForms lists every spelling under which an env value is masked in a
// hook's output: the value, both line endings of one of several lines, each of
// its lines of minLineBytes or more without the indent, and all of those as
// JSON writes them inside a string.
func outputForms(sessionEnvs ...map[string]string) []string {
	var forms []string
	for _, value := range scrubValues(sessionEnvs...) {
		for _, spelling := range lineSpellings(value) {
			forms = append(forms, spelling)
			for style := range jsonStyles {
				forms = append(forms, jsonString(spelling, style))
			}
		}
	}
	slices.Sort(forms)
	return slices.Compact(forms)
}

// lineSpellings is value itself and, when it has several lines, the value with
// LF and with CRLF and each line long enough to be masked on its own. A line is
// listed without its indent and its line ending, so it is found in the output
// whatever indent and line ending it is printed with.
func lineSpellings(value string) []string {
	spellings := []string{value}
	if !strings.Contains(value, "\n") {
		return spellings
	}
	lf := strings.ReplaceAll(value, "\r\n", "\n")
	spellings = append(spellings, lf, strings.ReplaceAll(lf, "\n", "\r\n"))
	for line := range strings.SplitSeq(lf, "\n") {
		if line = strings.TrimLeft(strings.TrimSuffix(line, "\r"), " \t"); len(line) >= minLineBytes {
			spellings = append(spellings, line)
		}
	}
	return spellings
}

// The choices JSON encoders make differently when they write a string; a style
// is any set of them.
const (
	jsonHTML       = 1 << iota // <, > and & as \uXXXX (Go's default)
	jsonSeparators             // U+2028 and U+2029 as \uXXXX (Go)
	jsonASCII                  // every character beyond ASCII as \uXXXX (Python's default)
	jsonUpper                  // upper-case hex digits
	jsonStyles                 // the number of styles
)

// jsonShort are the characters JSON has a two-byte escape for.
var jsonShort = map[rune]string{
	'"': `\"`, '\\': `\\`, '\n': `\n`, '\r': `\r`, '\t': `\t`, '\b': `\b`, '\f': `\f`,
}

// jsonString is text as an encoder of this style writes it between the quotes
// of a JSON string.
func jsonString(text string, style int) string {
	var out strings.Builder
	for _, r := range text {
		switch short, ok := jsonShort[r]; {
		case ok:
			out.WriteString(short)
		case jsonHex(r, style):
			writeHexEscape(&out, r, style)
		default:
			out.WriteRune(r)
		}
	}
	return out.String()
}

// jsonHex reports whether an encoder of this style writes r, which has no
// two-byte escape, as \uXXXX.
func jsonHex(r rune, style int) bool {
	switch r {
	case '<', '>', '&':
		return style&jsonHTML != 0
	case '\u2028', '\u2029':
		return style&(jsonSeparators|jsonASCII) != 0
	}
	return r < ' ' || (r > '~' && r != 0x7f && style&jsonASCII != 0)
}

// writeHexEscape writes r as \uXXXX, as a surrogate pair beyond the BMP.
func writeHexEscape(out *strings.Builder, r rune, style int) {
	format := `\u%04x`
	if style&jsonUpper != 0 {
		format = `\u%04X`
	}
	for _, unit := range utf16.AppendRune(nil, r) {
		fmt.Fprintf(out, format, unit)
	}
}

// redactOutput is Redact for a hook's captured output: every form of the env
// values is masked, and, when the start of the output was dropped, so is what
// is left of a form that was cut there.
func redactOutput(text string, forms []string, dropped bool) string {
	head := 0
	if dropped {
		head = cutHead(text, forms)
	}
	return redact(text, forms, head)
}

// cutHead is how many bytes at the start of text are the end of one of forms:
// the longest over all of them. An ordinary text that happens to begin like the
// end of a value is masked too, which loses a few bytes of a truncated output.
func cutHead(text string, forms []string) int {
	head := 0
	for _, form := range forms {
		head = max(head, suffixPrefix(form[1:], text))
	}
	return head
}

// suffixPrefix is the length of the longest suffix of tail that text begins
// with. It is the Knuth-Morris-Pratt match of text's start against tail, so a
// long value that repeats itself costs no more than any other (SPEC §10.3).
func suffixPrefix(tail, text string) int {
	pattern := text[:min(len(text), len(tail))]
	if pattern == "" {
		return 0
	}
	fail := make([]int, len(pattern))
	matched := 0
	// extend is the match length after one more byte, b.
	extend := func(b byte) {
		for matched > 0 && (matched == len(pattern) || pattern[matched] != b) {
			matched = fail[matched-1]
		}
		if pattern[matched] == b {
			matched++
		}
	}
	for i := 1; i < len(pattern); i++ {
		extend(pattern[i])
		fail[i] = matched
	}
	matched = 0
	for i := range len(tail) {
		extend(tail[i])
	}
	return matched
}
