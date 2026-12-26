package tui

import (
	"strings"

	"github.com/n-orlov/deck/internal/theme"
	"github.com/rivo/uniseg"
)

// The §11.4 form field (R509, R510, R511). One renderer takes a field's parts apart
// and lays them out once, as lines of role-tagged spans; the plain body the
// scroll sums measure and the styled body on screen are two readings of those
// same lines, so they cannot differ in a line or in a line's text.

// formField is one field of a form dialog, its parts kept apart: nothing here
// is ever split back out of a finished string.
type formField struct {
	label       string // the focus marker and the label, up to the value's column
	value       string // the value as drawn: an editor's view or a selection
	ghost       string // the ghost completion trailing the value (§11.7)
	placeholder string // shown instead of an empty value
	note        string // the options list and any other note after the value
	gap         string // the blanks before the note; "" is one, none with no value
	help        string // the line under the field
	focused     bool
	fixed       bool // the user cannot change the value here
	offered     bool // the value is still an offer (§11.11)
}

// formRole is what a span of a form line is, which decides how it is drawn.
type formRole int

const (
	roleSpace formRole = iota // gaps and hanging indents: the canvas only
	roleLabel
	roleValue
	roleFixed
	rolePlaceholder
	roleGhost
	roleNote
	roleHelp
	roleTitle
	roleHint
	roleText
	roleError
	roleFooter
)

// formRoleTokens are the roles drawn as one foreground colour. A changeable
// value and a focused label are composed by formBand instead, and the ghost
// and the footer legend by their own renderers.
var formRoleTokens = map[formRole]theme.Token{
	roleLabel:       theme.Hint,
	roleFixed:       theme.Text,
	rolePlaceholder: theme.Dimmed,
	roleNote:        theme.Dimmed,
	roleHelp:        theme.Dimmed,
	roleTitle:       theme.Title,
	roleHint:        theme.Hint,
	roleText:        theme.Text,
	roleError:       theme.Error,
}

type formSpan struct {
	text    string
	role    formRole
	offered bool
}

// formLine is one physical line of a form; focused marks the lines of the
// focused field's own row.
type formLine struct {
	spans   []formSpan
	focused bool
}

// plain is the line's text with no colour.
func (l formLine) plain() string {
	var b strings.Builder
	for _, s := range l.spans {
		b.WriteString(s.text)
	}
	return b.String()
}

// formHelpIndent is the indent of a help line and of every line it wraps to.
const formHelpIndent = "    "

// A hanging indent needs formIndentWidth cells of dialog and leaves at least
// formMinValueWidth of them after it. Every supported terminal width gives
// more; a dialog below it (best effort, §11.4) wraps to column 0.
const (
	formIndentWidth   = 40
	formMinValueWidth = 8
)

// dialogInnerWidth is the cells a dialog's content line has inside its box.
func (m Model) dialogInnerWidth() int {
	return max(m.dialogWidth()-4, 1)
}

// formFieldLines lays one field out: its row, then its help. A row too wide
// for the box wraps under the value's first column (R510).
func (m Model) formFieldLines(f formField) []formLine {
	var lines []formLine
	head := formSpan{text: f.label, role: roleLabel}
	for _, spans := range wrapHanging(head, f.rowBody(), m.dialogInnerWidth()) {
		lines = append(lines, formLine{spans: spans, focused: f.focused})
	}
	if f.help != "" {
		lines = append(lines, m.formHelpLines(f.help)...)
	}
	return lines
}

// formText is the plain text of lines, one per line: what a dialog's plain body
// holds for its fields.
func formText(lines []formLine) string {
	texts := make([]string, len(lines))
	for i, l := range lines {
		texts[i] = l.plain()
	}
	return strings.Join(texts, "\n")
}

// renderFormLines is formText's coloured reading, line for line.
func (m Model) renderFormLines(lines []formLine) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = m.renderFormLine(l)
	}
	return out
}

// noteGap is the blanks drawn between the row's value and its note.
func (f formField) noteGap(value string) string {
	if f.gap == "" && value != "" {
		return " "
	}
	return f.gap
}

// rowBody is everything after the label: the value (or its placeholder), the
// ghost completion and the note.
func (f formField) rowBody() []formSpan {
	role := roleValue
	if f.fixed {
		role = roleFixed
	}
	value := formSpan{text: f.value, role: role, offered: f.offered}
	if f.value == "" {
		value = formSpan{text: f.placeholder, role: rolePlaceholder}
	}
	body := []formSpan{value, {text: f.ghost, role: roleGhost}}
	if f.note != "" {
		body = append(body, formSpan{text: f.noteGap(value.text + f.ghost), role: roleSpace},
			formSpan{text: f.note, role: roleNote})
	}
	return body
}

// formHelpLines lays a help (or other explanatory) line out under a field,
// keeping the help indent on every line it wraps to.
func (m Model) formHelpLines(help string) []formLine {
	var lines []formLine
	head := formSpan{text: formHelpIndent, role: roleSpace}
	for _, spans := range wrapHanging(head, []formSpan{{text: help, role: roleHelp}}, m.dialogInnerWidth()) {
		lines = append(lines, formLine{spans: spans})
	}
	return lines
}

// formPlainLines is a whole-line text of one role (a title, an error),
// wrapped as every dialog line is.
func (m Model) formPlainLines(role formRole, text string) []formLine {
	var lines []formLine
	for _, l := range m.wrapDialogLines(text) {
		lines = append(lines, formLine{spans: []formSpan{{text: l, role: role}}})
	}
	return lines
}

// formGlyph is one grapheme cluster of a span with the escapes drawn around
// it (the editor's caret).
type formGlyph struct {
	text    string
	width   int
	space   bool // a place a line may break
	newline bool // the value's own line break
	role    formRole
	offered bool
}

// formGlyphReader is formGlyphs' state: the glyphs read so far, the escapes
// waiting for the next one, and whether reverse video is on.
type formGlyphReader struct {
	out     []formGlyph
	pending string
	reverse bool
}

// escape takes one escape sequence: reverse-off closes the glyph before it,
// anything else waits for the glyph after it.
func (r *formGlyphReader) escape(esc string) {
	if esc == "\x1b[27m" && len(r.out) > 0 {
		r.out[len(r.out)-1].text += esc
		r.reverse = false
		return
	}
	r.pending += esc
	r.reverse = r.reverse || esc == "\x1b[7m"
}

// glyph takes one grapheme cluster of the span s.
func (r *formGlyphReader) glyph(cluster string, s formSpan) {
	r.out = append(r.out, formGlyph{
		text: r.pending + cluster, width: stringWidth(cluster),
		space: cluster == " " && !r.reverse, role: s.role, offered: s.offered,
		newline: cluster == "\n" || cluster == "\r\n",
	})
	r.pending = ""
}

// formGlyphs splits a span into glyphs. A blank inside reverse video is the
// caret, never a break.
func formGlyphs(s formSpan) []formGlyph {
	var r formGlyphReader
	for i := 0; i < len(s.text); {
		if s.text[i] == 0x1b {
			esc := s.text[i : i+ansiEscapeLen(s.text, i)]
			i += len(esc)
			r.escape(esc)
			continue
		}
		cluster, _, _, _ := uniseg.FirstGraphemeClusterInString(s.text[i:], -1)
		i += len(cluster)
		r.glyph(cluster, s)
	}
	if r.pending != "" && len(r.out) > 0 {
		r.out[len(r.out)-1].text += r.pending
	}
	return r.out
}

// formWord is a run of non-blank glyphs and the blanks before it; newLine
// marks one that follows a line break in the value.
type formWord struct {
	sep, text []formGlyph
	newLine   bool
}

// formWords groups the spans' glyphs into words, which may run across spans
// (a typed path and its ghost completion are one word).
func formWords(spans []formSpan) []formWord {
	var words []formWord
	var cur formWord
	for _, s := range spans {
		for _, g := range formGlyphs(s) {
			if g.newline {
				words, cur = append(words, cur), formWord{newLine: true}
				continue
			}
			if !g.space {
				cur.text = append(cur.text, g)
				continue
			}
			if len(cur.text) > 0 {
				words = append(words, cur)
				cur = formWord{}
			}
			cur.sep = append(cur.sep, g)
		}
	}
	return append(words, cur)
}

func glyphsWidth(glyphs []formGlyph) int {
	w := 0
	for _, g := range glyphs {
		w += g.width
	}
	return w
}

// hangWriter fills lines of width cells, each after the first starting with
// hang blank cells.
type hangWriter struct {
	width, hang, used int
	cur               []formGlyph
	done              [][]formSpan
}

// wrapHanging lays head and body out in lines at most width cells wide: the
// first line starts with head, each following one with as many blank cells as
// head is wide. A word wider than a whole line is cut, never lost.
func wrapHanging(head formSpan, body []formSpan, width int) [][]formSpan {
	w := &hangWriter{width: width, hang: stringWidth(head.text)}
	if width < formIndentWidth || width-w.hang < formMinValueWidth {
		w.hang, body = 0, append([]formSpan{head}, body...)
	} else {
		w.push(formGlyphs(head)...)
	}
	for _, word := range formWords(body) {
		w.add(word)
	}
	return append(w.done, mergeGlyphs(w.cur))
}

func (w *hangWriter) push(glyphs ...formGlyph) {
	w.cur = append(w.cur, glyphs...)
	w.used += glyphsWidth(glyphs)
}

func (w *hangWriter) newLine() {
	w.done = append(w.done, mergeGlyphs(w.cur))
	w.cur, w.used = nil, 0
	for range w.hang {
		w.push(formGlyph{text: " ", width: 1, space: true, role: roleSpace})
	}
}

// add places one word, on the current line if it fits there.
func (w *hangWriter) add(word formWord) {
	if word.newLine {
		w.newLine()
	}
	sep, n := glyphsWidth(word.sep), glyphsWidth(word.text)
	switch {
	case w.used+sep+n <= w.width:
		w.push(word.sep...)
		w.push(word.text...)
	case len(word.text) == 0:
		// Trailing blanks that do not fit are dropped.
	case n <= w.width-w.hang && w.used > 0:
		w.newLine()
		w.push(word.text...)
	default:
		w.cut(word)
	}
}

// cut places a word no line can hold whole, glyph by glyph.
func (w *hangWriter) cut(word formWord) {
	if w.used+glyphsWidth(word.sep) < w.width {
		w.push(word.sep...)
	}
	for _, g := range word.text {
		if w.used+g.width > w.width && w.used > w.hang {
			w.newLine()
		}
		w.push(g)
	}
}

// mergeGlyphs joins neighbouring glyphs of one role back into spans.
func mergeGlyphs(glyphs []formGlyph) []formSpan {
	var spans []formSpan
	for _, g := range glyphs {
		if n := len(spans); n > 0 && spans[n-1].role == g.role && spans[n-1].offered == g.offered {
			spans[n-1].text += g.text
			continue
		}
		spans = append(spans, formSpan{text: g.text, role: g.role, offered: g.offered})
	}
	return spans
}

// banded reports whether a span sits on the `selection` band: a changeable
// value always (its block is exactly as wide as the value), the marker and
// label only on the focused field. Options, notes and the ghost stay outside.
func (l formLine) banded(s formSpan) bool {
	return s.role == roleValue || s.role == roleLabel && l.focused
}

// renderFormLine draws one form line in the theme's tokens.
func (m Model) renderFormLine(l formLine) string {
	var b strings.Builder
	for i := 0; i < len(l.spans); {
		if !l.banded(l.spans[i]) {
			b.WriteString(m.renderFormSpan(l.spans[i]))
			i++
			continue
		}
		label, value := "", ""
		for ; i < len(l.spans) && l.banded(l.spans[i]); i++ {
			if s := l.spans[i]; s.role == roleLabel {
				label += s.text
			} else {
				value += m.formValueText(s)
			}
		}
		b.WriteString(m.formBand(label, value))
	}
	return b.String()
}

// formBand is the one run of a form that sits on `selection`: the label in
// `hint` (focused field only) and the value in `title`.
func (m Model) formBand(label, value string) string {
	var segs []settingsRowSegment
	if label != "" {
		segs = append(segs, settingsRowSegment{Text: label, Tok: theme.Hint})
	}
	if value != "" {
		segs = append(segs, settingsRowSegment{Text: value, Tok: theme.Title})
	}
	return m.renderCreateRowSegments(segs)
}

// formValueText is a changeable value with its attributes: bold, and
// underlined while it is still an offer so that it differs from a value
// typing will not replace (§11.11). NO_COLOR adds neither.
func (m Model) formValueText(s formSpan) string {
	if !m.settings.Color {
		return s.text
	}
	text := "\x1b[1m" + s.text + "\x1b[22m"
	if s.offered {
		text = "\x1b[4m" + text + "\x1b[24m"
	}
	return text
}

// renderFormSpan draws a span that is not on the band.
func (m Model) renderFormSpan(s formSpan) string {
	switch s.role {
	case roleGhost:
		return m.renderCreateGhost(s.text)
	case roleFooter:
		return m.renderFormFooter(s.text)
	}
	if tok, ok := formRoleTokens[s.role]; ok {
		return m.colorToken(tok, s.text)
	}
	return s.text
}

// renderFormFooter colours an already-wrapped footer legend word by word: the
// key words in `key`, the rest in `hint`.
func (m Model) renderFormFooter(line string) string {
	fields := strings.Fields(line)
	for i, f := range fields {
		tok := theme.Hint
		if createFooterKeyTokens[f] {
			tok = theme.Key
		}
		fields[i] = m.colorToken(tok, f)
	}
	return strings.Join(fields, " ")
}

// formContentLine is fullBoxContentLine for a form dialog: the interior is
// painted `surface`, the ground §11.4's field style is drawn on, inside the
// same border on the canvas.
func (m Model) formContentLine(width int, text string) string {
	border := m.borderColor(theme.BorderFocus, m.box().vertical)
	return m.canvasBackground(theme.Background, border) +
		m.canvasBackground(theme.Surface, " ", m.padTrunc(text, max(width-4, 0)), " ") +
		m.canvasBackground(theme.Background, border)
}

// followScroll moves a scroll offset as little as it takes to show the lines
// [from, to) in a window of budget lines; a range taller than the window shows
// its start.
func followScroll(scroll, from, to, budget int) int {
	scroll = max(scroll, to-budget)
	return max(min(scroll, from), 0)
}
