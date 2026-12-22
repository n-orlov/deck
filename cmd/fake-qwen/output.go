package main

import (
	"fmt"
	"io"
)

// say, sayf and sayln write operator-facing text to w. A failed write to a
// terminal or pipe the operator has already closed has no recovery path, so the
// error is dropped here, in one place, rather than at every call site.
func say(w io.Writer, a ...any) { _, _ = fmt.Fprint(w, a...) }

func sayf(w io.Writer, format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) }

func sayln(w io.Writer, a ...any) { _, _ = fmt.Fprintln(w, a...) }
