package agent

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ComposerReader is the optional interface of an adapter that can read what
// its composer holds. A rename push into such an adapter sends its Enter only
// once the composer holds the typed command, and is kept due until it lands
// (SPEC §8 "Pushing a rename").
type ComposerReader interface {
	// Composer returns the typed text of the composer on screen (the pane's
	// text with its SGR sequences), one trimmed entry per screen line. A hint
	// the harness draws there is not typed text. ok is false when no composer
	// is on the screen or a dialog has the keyboard.
	Composer(screen string) (lines []string, ok bool)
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
// break at a space, which is then on neither line, or inside a word.
func ComposerHolds(lines []string, command string) ComposerHolding {
	rest, typed := command, false
	for _, line := range lines {
		if line == "" {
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

// splitStyled reads a captured screen into its plain lines and, for each, the
// text that was typed: without what is drawn faint or bright black, and
// without the cursor cell that opens such a hint.
func splitStyled(screen string) (plain, typed []string) {
	var p pen
	for _, line := range strings.Split(screen, "\n") {
		cells := p.cells(line)
		var all, own strings.Builder
		for i, c := range cells {
			all.WriteRune(c.r)
			if !isHint(cells, i) {
				own.WriteRune(c.r)
			}
		}
		plain = append(plain, all.String())
		typed = append(typed, own.String())
	}
	return plain, typed
}

// isHint reports a cell of a hint: a faint one, or the cursor standing on the
// hint's first character.
func isHint(cells []cell, i int) bool {
	if cells[i].faint {
		return true
	}
	return cells[i].inverse && i+1 < len(cells) && cells[i+1].faint
}

// cells reads one line as `capture-pane -e` writes it, carrying the pen over
// to the next one. Other escape and control sequences are skipped.
func (p *pen) cells(line string) []cell {
	var out []cell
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
