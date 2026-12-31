package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestEditedLinesEditsTheTypedLine(t *testing.T) {
	typing, lines := editedLines(strings.NewReader("ab\x15cdé\x7fe\r/rename x\n"))
	var changes, entered []string
	for open := true; open; {
		select {
		case text := <-typing:
			changes = append(changes, text)
		case line, more := <-lines:
			if open = more; more {
				entered = append(entered, line)
			}
		}
	}
	if !reflect.DeepEqual(entered, []string{"cde", "/rename x"}) {
		t.Fatalf("entered = %q", entered)
	}
	if !reflect.DeepEqual(changes, []string{"", "", ""}) {
		t.Fatalf("changes = %q", changes)
	}
}

func TestScreenComposerWrapsWhatIsTyped(t *testing.T) {
	s := &screen{typed: "/rename alpha bravo"}
	if got, want := s.composer(20), []string{"❯ /rename alpha b", "  ravo"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("composer = %q, want %q", got, want)
	}
}
