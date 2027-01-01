package notify

import (
	"strings"
	"testing"
)

// What is left of a value cut in its JSON form, or of a line of it, is masked
// wherever the cut falls, also in the middle of an escape.
func TestRedactOutputMasksWhatIsLeftOfACutForm(t *testing.T) {
	const mask = MaskedPlaceholder
	const value = "first line of the key\nsay \"café\" to C:\\dir\nthe last line"
	forms := outputForms(map[string]string{"A": value})
	for _, form := range []string{value, jsonString(value, jsonASCII), "say \"café\" to C:\\dir"} {
		for cut := 1; cut < len(form); cut++ {
			got := redactOutput(form[cut:]+" rest", forms, true)
			if got != mask+" rest" {
				t.Errorf("%q cut after %d bytes = %q, want %q", form, cut, got, mask+" rest")
			}
		}
	}
	// An output that was not cut keeps a text that only ends like a value.
	if got := redactOutput("last line rest", forms, false); got != "last line rest" {
		t.Errorf("uncut output = %q, want it unchanged", got)
	}
}

// The head is merged with a value that starts inside it.
func TestRedactOutputMergesTheCutHeadWithAValueThatStartsInIt(t *testing.T) {
	forms := outputForms(map[string]string{"A": "abcdef", "B": "efgh"})
	if got, want := redactOutput("cdefgh end", forms, true), MaskedPlaceholder+" end"; got != want {
		t.Errorf("redactOutput = %q, want %q", got, want)
	}
}

// Finding the cut head stays linear for a long value that repeats itself.
func TestCutHeadOfALongRepeatingValue(t *testing.T) {
	const size = 1 << 20
	forms := []string{strings.Repeat("z", size) + "a"}
	if got := cutHead(strings.Repeat("z", size), forms); got != 0 {
		t.Errorf("cutHead = %d, want 0: no suffix of the value begins the text", got)
	}
	if got := cutHead("za"+strings.Repeat("z", size), forms); got != 2 {
		t.Errorf("cutHead = %d, want 2", got)
	}
}
