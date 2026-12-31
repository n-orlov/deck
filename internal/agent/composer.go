package agent

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// ComposerReader is the optional interface of an adapter that can read what
// its composer holds. A rename push into such an adapter sends its Enter only
// once the composer holds the typed command, and is kept due until it lands
// (SPEC §8 "Pushing a rename").
type ComposerReader interface {
	// Composer returns the typed text of the composer on screen (the pane's
	// text with its SGR sequences), one entry per screen line, "" for an empty
	// one. What the harness draws there (a frame, a prompt glyph, a hint) is not
	// typed text, and whatever else stands there is. ok is false when no
	// composer is on the screen or a dialog has the keyboard.
	Composer(screen string) (lines []string, ok bool)
}

// SizedComposerReader is the optional interface of a ComposerReader whose
// composer has no frame to show how wide it is, so the pane's width has to tell
// the cursor's row from a typed line break.
type SizedComposerReader interface {
	// ComposerOfWidth is Composer on a pane width columns wide, 0 if unknown.
	ComposerOfWidth(screen string, width int) (lines []string, ok bool)
}

// ReadComposer asks reader what its composer holds on a pane width columns
// wide, 0 if unknown.
func ReadComposer(reader ComposerReader, screen string, width int) ([]string, bool) {
	if sized, ok := reader.(SizedComposerReader); ok {
		return sized.ComposerOfWidth(screen, width)
	}
	return reader.Composer(screen)
}

// withoutCursorRow drops the empty row the cursor stands on after text that
// fills its line, margin columns of a row taking no text. Under a shorter line,
// or on a pane of unknown width, an empty row is a typed line break.
func withoutCursorRow(lines []string, width, margin int) []string {
	last := len(lines) - 1
	if width <= 0 || last < 1 || lines[last] != "" || lines[last-1] == "" {
		return lines
	}
	if ansi.StringWidth(lines[last-1])+margin < width {
		return lines
	}
	return lines[:last]
}

// ComposerHolding says how what a composer holds compares with a command.
type ComposerHolding int

const (
	// ComposerEmpty holds no typed text.
	ComposerEmpty ComposerHolding = iota
	// ComposerPart holds the beginning of the command and no more.
	ComposerPart
	// ComposerCommand holds exactly the command, line wrapping aside.
	ComposerCommand
	// ComposerOther holds other text.
	ComposerOther
)

// ComposerHolds compares the lines of a composer with command. A line may
// break at a space, which may then be on neither line, or inside a word. An
// empty line beside text is a line break somebody typed, so other text.
func ComposerHolds(lines []string, command string) ComposerHolding {
	rest, typed, blank := command, false, false
	for _, line := range lines {
		if line == "" {
			blank = true
			continue
		}
		if typed {
			rest = strings.TrimLeft(rest, " ")
		}
		if !strings.HasPrefix(rest, line) {
			return ComposerOther
		}
		rest, typed = rest[len(line):], true
	}
	switch {
	case !typed:
		return ComposerEmpty
	case blank:
		return ComposerOther
	case strings.TrimSpace(rest) == "":
		return ComposerCommand
	}
	return ComposerPart
}

// cell is one drawn character and the two attributes that tell a hint from
// typed text.
type cell struct {
	r              rune
	faint, inverse bool
}

// pen is the SGR state the composer reading follows.
type pen struct{ faint, grey, inverse bool }

// styledLine is one screen line, a cell for each character.
type styledLine []cell

// styledLines reads a captured screen into its lines.
func styledLines(screen string) []styledLine {
	var p pen
	var out []styledLine
	for _, line := range strings.Split(screen, "\n") {
		out = append(out, p.cells(line))
	}
	return out
}

// plainLines are the lines without their styles.
func plainLines(styled []styledLine) []string {
	var out []string
	for _, line := range styled {
		out = append(out, line.text(func(int) bool { return true }))
	}
	return out
}

func (l styledLine) text(keep func(i int) bool) string {
	var out strings.Builder
	for i, c := range l {
		if keep(i) {
			out.WriteRune(c.r)
		}
	}
	return out.String()
}

// typed is the text that was typed: without what is drawn faint or bright
// black, without the cursor cell that opens such a hint, and without the
// cursor standing after the text. A line of spaces is an empty one.
func (l styledLine) typed() string {
	if last := len(l) - 1; last >= 0 && l[last].inverse && l[last].r == ' ' {
		l = l[:last]
	}
	text := l.text(func(i int) bool { return !isHint(l, i) })
	if strings.TrimSpace(text) == "" {
		return ""
	}
	return text
}

// afterGlyph is a prompt line without its glyph and the one space after it.
func (l styledLine) afterGlyph() styledLine {
	if len(l) > 1 && l[1].r == ' ' {
		return l[2:]
	}
	return l[min(1, len(l)):]
}

func (l styledLine) trimLeft() styledLine {
	for len(l) > 0 && l[0].r == ' ' {
		l = l[1:]
	}
	return l
}

func (l styledLine) trimRight() styledLine {
	for len(l) > 0 && l[len(l)-1].r == ' ' {
		l = l[:len(l)-1]
	}
	return l
}

// withoutIndent is the line without up to columns leading spaces.
func (l styledLine) withoutIndent(columns int) styledLine {
	for ; columns > 0 && len(l) > 0 && l[0].r == ' '; columns-- {
		l = l[1:]
	}
	return l
}

// unboxed is a box's line without its two side borders and the padding inside
// them. ok is false for a line that does not have both.
func (l styledLine) unboxed() (styledLine, bool) {
	l = l.trimRight()
	last := len(l) - 1
	if last < 1 || l[0].r != '│' || l[last].r != '│' {
		return nil, false
	}
	return l[1:last].trimLeft().trimRight(), true
}

// isHint reports a cell of a hint: a faint one, or the cursor standing on the
// hint's first character.
func isHint(cells styledLine, i int) bool {
	if cells[i].faint {
		return true
	}
	return cells[i].inverse && i+1 < len(cells) && cells[i+1].faint
}

// cells reads one line as `capture-pane -e` writes it, carrying the pen over
// to the next one. Other escape and control sequences are skipped.
func (p *pen) cells(line string) styledLine {
	var out styledLine
	for i := 0; i < len(line); {
		if line[i] == 0x1b {
			end := min(skipEscape(line, i), len(line))
			p.apply(line[i:end])
			i = end
			continue
		}
		r, size := utf8.DecodeRuneInString(line[i:])
		i += size
		if r == 0xa0 {
			r = ' '
		}
		if r >= 0x20 || r == '\t' {
			out = append(out, cell{r: r, faint: p.faint || p.grey, inverse: p.inverse})
		}
	}
	return out
}

// apply takes one escape sequence into the pen; only SGR changes it.
func (p *pen) apply(seq string) {
	body, csi := strings.CutPrefix(seq, "\x1b[")
	body, sgr := strings.CutSuffix(body, "m")
	if !csi || !sgr {
		return
	}
	params := strings.Split(body, ";")
	for i := 0; i < len(params); i++ {
		code, _ := strconv.Atoi(params[i])
		if code == 38 || code == 48 {
			i += p.extended(code, params[i+1:])
			continue
		}
		p.set(code)
	}
}

// extended reads a 256-colour or true-colour parameter list and reports how
// many parameters it took. Only foreground bright black is a hint's colour.
func (p *pen) extended(code int, rest []string) int {
	length := 2
	if len(rest) > 0 && rest[0] == "2" {
		length = 4
	}
	length = min(length, len(rest))
	if code == 38 {
		p.grey = slices.Equal(rest[:length], []string{"5", "8"})
	}
	return length
}

// penCodes are the SGR codes that change the pen, apart from the colours.
var penCodes = map[int]func(*pen){
	0:  func(p *pen) { *p = pen{} },
	2:  func(p *pen) { p.faint = true },
	22: func(p *pen) { p.faint = false },
	7:  func(p *pen) { p.inverse = true },
	27: func(p *pen) { p.inverse = false },
	90: func(p *pen) { p.grey = true },
}

func (p *pen) set(code int) {
	if change, ok := penCodes[code]; ok {
		change(p)
		return
	}
	if (code >= 30 && code <= 39) || (code >= 91 && code <= 97) {
		p.grey = false
	}
}
