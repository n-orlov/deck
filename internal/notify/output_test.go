package notify

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hookOutput is what Spawn records of a script that prints text, under a
// session that holds value.
func hookOutput(t *testing.T, value, text string, outCap int) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "printed")
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	req := baseRequest(script(t, "cat '"+file+"'"))
	req.SessionEnv = map[string]string{"PRIVATE_KEY": value}
	req.OutputCap = outCap
	res, err := Spawn(context.Background(), req)
	if err != nil || res.Failed() {
		t.Fatalf("Spawn = %+v, %v", res, err)
	}
	return res.Output
}

// SPEC §10.1: when the start of the output was dropped, nothing of a value cut
// there is kept, at whichever of its bytes the cut falls.
func TestSpawnKeepsNoPartOfAValueCutAtTheStartOfTheOutput(t *testing.T) {
	const (
		value  = "Zq7-Kp2mXv9_Rt4wLn8cJd3sHf6gBy1aUe5oTi0W"
		outCap = 200
		mask   = MaskedPlaceholder
	)
	for cut := 1; cut < len(value); cut++ {
		// The buffer keeps the last outCap+len(value) bytes, so this padding
		// puts the cut after the first cut bytes of the first copy. The two
		// later copies shrink when masked, so the cap alone drops nothing.
		pad := strings.Repeat(".", outCap+cut-2*len(value)-3)
		got := hookOutput(t, value, value+pad+value+value+"end", outCap)
		if want := mask + pad + mask + mask + "end"; got != want {
			t.Errorf("cut after %d bytes: output = %q, want %q", cut, got, want)
		}
	}
}

// SPEC §10.1: a value is also masked as JSON writes it inside a string.
func TestSpawnMasksAValueInItsJSONStringForm(t *testing.T) {
	const value = "first line of the key\n\tsay \"hi\" to C:\\dir <a&b>\ncafé \u2028 \U0001F511 \x01 last"
	goDefault, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var plain strings.Builder
	encoder := json.NewEncoder(&plain)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		t.Fatal(err)
	}
	for name, printed := range map[string]string{
		"Go":                      string(goDefault),
		"Go without HTML escapes": strings.TrimSuffix(plain.String(), "\n"),
		"ASCII only":              `"first line of the key\n\tsay \"hi\" to C:\\dir <a&b>\ncaf\u00e9 \u2028 \ud83d\udd11 \u0001 last"`,
		"upper-case hex":          `"first line of the key\n\tsay \"hi\" to C:\\dir \u003Ca\u0026b\u003E\ncaf\u00E9 \u2028 \uD83D\uDD11 \u0001 last"`,
		"literal separator":       "\"first line of the key\\n\\tsay \\\"hi\\\" to C:\\\\dir <a&b>\\ncafé \u2028 \U0001F511 \\u0001 last\"",
	} {
		t.Run(name, func(t *testing.T) {
			got := hookOutput(t, value, `{"msg":`+printed+`}`, 0)
			if want := `{"msg":"` + MaskedPlaceholder + `"}`; got != want {
				t.Errorf("output = %q, want %q", got, want)
			}
		})
	}
}

// SPEC §10.1: a value of several lines is also masked line by line, whatever
// line ending and indent the script prints it with.
func TestSpawnMasksAValueOfSeveralLinesLineByLine(t *testing.T) {
	const mask = MaskedPlaceholder
	const value = "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkq\nhkiG9w0BAQEFAASC\n-----END PRIVATE KEY-----"
	crlf := strings.ReplaceAll(value, "\n", "\r\n")
	lines := mask + "\n" + mask + "\n" + mask + "\n" + mask
	for name, tc := range map[string]struct{ value, printed, want string }{
		"with CRLF":          {value, crlf, mask},
		"a CRLF value as LF": {crlf, value, mask},
		"indented": {
			value,
			"key:\n    " + strings.ReplaceAll(value, "\n", "\n    "),
			"key:\n    " + strings.ReplaceAll(lines, "\n", "\n    "),
		},
		"indented in the value, not in the output": {
			"  line number one\n\tline number two", "line number one\nline number two", mask + "\n" + mask,
		},
		"indented with CRLF": {
			value,
			"\t" + strings.ReplaceAll(crlf, "\n", "\n\t"),
			"\t" + strings.ReplaceAll(lines, "\n", "\r\n\t"),
		},
		"one line of it, as JSON": {
			"head\nsay \"the word\" now", `{"line":"say \"the word\" now"}`, `{"line":"` + mask + `"}`,
		},
		"short lines, whole, with CRLF": {"ab\ncd", "got ab\r\ncd end", "got " + mask + " end"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := hookOutput(t, tc.value, tc.printed, 0); got != tc.want {
				t.Errorf("output = %q, want %q", got, tc.want)
			}
		})
	}
}

// SPEC §10.1: a line is masked on its own from 8 bytes without its indent; a
// whole value is masked at every length.
func TestSpawnMasksALineFromEightBytesAndAWholeValueAtEveryLength(t *testing.T) {
	const mask = MaskedPlaceholder
	for name, tc := range map[string]struct{ value, printed, want string }{
		"a line of 7 bytes":                    {"first line here\nseven77", "got seven77", "got seven77"},
		"a line of 7 bytes after its indent":   {"first line here\n    seven77", "got     seven77", "got     seven77"},
		"a line of 8 bytes":                    {"first line here\neight888", "got eight888", "got " + mask},
		"a line of 8 bytes after its indent":   {"first line here\n    eight888", "got eight888", "got " + mask},
		"a whole value of one byte":            {"~", "a ~ b", "a " + mask + " b"},
		"a whole value of one byte, as JSON":   {`"`, `a \" b`, "a " + mask + " b"},
		"a short value of several lines whole": {"x\ny", "a x\ny b", "a " + mask + " b"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := hookOutput(t, tc.value, tc.printed, 0); got != tc.want {
				t.Errorf("output = %q, want %q", got, tc.want)
			}
		})
	}
}
