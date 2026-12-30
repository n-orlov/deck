package tui

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"
	"github.com/n-orlov/deck/internal/theme"
)

// §11.3 panel chrome: rounded borders, one column of padding, a single seam
// between the sidebar and the preview, and the DECK_ASCII fallback. This
// file only draws — the shape it draws comes from ComputeLayout (§11.2,
// layout.go); there is exactly one geometry implementation, and this file
// consumes it rather than re-deriving widths.

// boxGlyphs is the one border style used throughout (SPEC §11.3: "no
// mixing"), with the documented ASCII fallback for terminals that need it.
type boxGlyphs struct {
	topLeft, topRight, bottomLeft, bottomRight string
	horizontal, vertical                       string
	// seamTop and seamBottom are the T-junctions where the preview's own
	// border meets the sidebar's border above/below it in side-by-side
	// mode, so the top and bottom edges read as one continuous border
	// with a marked seam rather than a corner butting into a straight
	// line.
	seamTop, seamBottom string
}

func (m Model) box() boxGlyphs {
	if m.settings.ASCII {
		return boxGlyphs{"+", "+", "+", "+", "-", "|", "+", "+"}
	}
	return boxGlyphs{"╭", "╮", "╰", "╯", "─", "│", "┬", "┴"}
}

// borderColor renders a border glyph run in tok's colour (SPEC requirement
// 19/42/44: "the focused surface's border uses the focus colour"). Task 021
// generalised settings.go's settingsBorderColor pattern to every panel this
// file draws: originally the sidebar (the main view's one focusable region
// — a dialog replaces the whole screen rather than sharing it with the
// sidebar, so there was never a moment where an unfocused sidebar border
// needed a *different* colour) always passed theme.BorderFocus and the
// preview always passed theme.Border. Task 063/II-44 adds interactive
// mode as the ONE other place focus can live in the main view: while
// m.interactive is true every keystroke forwards to the live pane the
// preview renders instead of driving the sidebar, so the two panels swap
// which token they draw in — see previewFocused/sidebarBorderToken/
// previewBorderToken below, which every sidebar*Line/preview*Line function
// now calls instead of a hardcoded token. fullBoxTop/fullBoxBottom/
// fullBoxContentLine keep taking an explicit focused bool because they
// draw both roles depending on caller (the stacked layout's sidebar box
// vs. its preview box, both now driven by the same previewFocused split;
// every framedDialog, which is always the one interactive surface once
// open and always passes focused=true regardless of m.interactive).
func (m Model) borderColor(tok theme.Token, s string) string {
	return m.colorToken(tok, s)
}

// previewFocused reports whether the preview panel, rather than the
// sidebar, currently owns the main view's one unit of keyboard focus (SPEC
// requirement 44). Interactive mode (m.interactive, task 061 onward) is
// the ONLY way that ever happens — outside it the sidebar is unconditionally
// the main view's one focusable region (requirement 42's own reasoning,
// which is also why `tab` stays unbound there).
func (m Model) previewFocused() bool {
	return m.interactive
}

// sidebarBorderToken/previewBorderToken resolve the two panels' own border
// token from previewFocused, so every sidebar*Line/preview*Line function
// below draws whichever token currently applies instead of one hardcoded
// at task-021 time (before interactive mode existed, focus could never
// leave the sidebar in the main view).
func (m Model) sidebarBorderToken() theme.Token {
	if m.previewFocused() {
		return theme.Border
	}
	return theme.BorderFocus
}

func (m Model) previewBorderToken() theme.Token {
	if m.previewFocused() {
		return theme.BorderFocus
	}
	return theme.Border
}

// mainViewOverlayActive reports whether some overlay currently owns the
// keyboard while mainView keeps rendering underneath it (task 025's `t`
// theme picker and task 123's `/` filter text field, per their own file
// comments -- theme_picker.go: "the real sidebar/preview panels (mainView)
// keep rendering throughout"; filter.go: "mainView keeps rendering ...
// filtering never replaces View()"). Both intercept every keystroke before
// it reaches either panel's own bindings (see the dispatch order in
// tui.go's Update), so while either is active neither the sidebar nor the
// preview panel is the one actually holding focus, even though both still
// render on screen. Every other overlay (m.help, m.creating, m.settingsOpen,
// m.eventLogOpen, ...) replaces View() outright (see View()'s early-return
// chain), so mainView -- and this seam -- never renders under them at all.
func (m Model) mainViewOverlayActive() bool {
	return m.themePicking || m.filtering
}

// seamBorderToken resolves the single shared column between the sidebar
// and the preview panel (SPEC requirement 57's amendment: the seam and its
// ┬/┭ T-junctions read as focused whenever EITHER panel is -- unlike
// sidebarBorderToken/previewBorderToken, which each report their own
// panel's mutually-exclusive focus state, the seam sits on the boundary
// between both and belongs to whichever side currently holds focus. The
// one case neither side does -- some overlay atop mainView owns the
// keyboard instead (mainViewOverlayActive) -- is the one case the seam
// reads as plain border, matching a dialog's own unfocused border
// elsewhere in this package. Only this one column and its T-junctions use
// this rule; the rest of the preview's own border (and all of the
// sidebar's) keeps using previewBorderToken/sidebarBorderToken exactly as
// before -- glyph ownership (the preview draws every seam glyph) is
// unchanged.
func (m Model) seamBorderToken() theme.Token {
	if m.mainViewOverlayActive() {
		return theme.Border
	}
	return theme.BorderFocus
}

// sidebarSelectionToken is the sidebar's selected-row background token
// (SPEC requirement 42/44): `selection` while the sidebar itself holds
// focus, `selection_idle` — the existing token internal/theme/token.go:19
// already declares, no new token needed — while focus has moved to the
// preview via interactive mode. Mirrors settings.go's
// settingsSelectionToken, which resolves the identical two-token split for
// the settings takeover's own pair of focusable lists.
func (m Model) sidebarSelectionToken() theme.Token {
	if m.previewFocused() {
		return theme.SelectionIdle
	}
	return theme.Selection
}

// ellipsis is the marker used when content is truncated to fit a panel's
// content width. Cell-aware truncation (never splitting a wide glyph) is
// task 019; this is the plain byte/rune truncation task 014 needs to keep
// every panel's right edge column-aligned today.
func (m Model) ellipsis() string {
	return m.glyph("…", "...")
}

// cellWidth is the terminal display width of one rune (0 for combining/
// control runes, 1 for ordinary and ambiguous-width runes such as box-
// drawing glyphs, 2 for East-Asian-Wide runes) — the same notion of width
// a real terminal uses to lay out cells, so every panel/sidebar column
// budget in this file is spent in display cells rather than rune count
// (task 019, SPEC requirement 24: "no wide cell is ever split").
func cellWidth(r rune) int {
	return runewidth.RuneWidth(r)
}

// ansiEscapeLen returns the number of bytes, starting at s[i] (which must
// be the ESC byte 0x1b), occupied by a terminal control sequence, so
// stringWidth/truncateToWidth can skip it as zero display columns while
// still copying every one of its bytes through untouched — a captured
// `tmux capture-pane -e` row's SGR colour codes (review finding: "escape
// bytes counted as columns") must never spend panel columns the way a
// printable rune does, or the border after them shears by exactly the
// escape's byte length. Recognises the two forms deck's coloured/status
// pane bytes actually use: CSI (ESC '[' parameter bytes... one final byte)
// and OSC (ESC ']' ... terminated by BEL or ESC '\'). Any other escape is
// treated as ESC plus the one rune after it, so a sequence this scanner
// does not specifically know still advances by a whole rune rather than
// looping forever on it.
func ansiEscapeLen(s string, i int) int {
	if i >= len(s) || s[i] != 0x1b {
		return 0
	}
	if i+1 >= len(s) {
		return 1
	}
	switch s[i+1] {
	case '[':
		return csiEscapeLen(s, i)
	case ']':
		return oscEscapeLen(s, i)
	default:
		_, size := utf8.DecodeRuneInString(s[i+1:])
		return 1 + size
	}
}

// csiEscapeLen is the byte length of the CSI sequence (ESC '[' parameter
// bytes... one final byte) starting at s[i].
func csiEscapeLen(s string, i int) int {
	j := i + 2
	for j < len(s) && s[j] >= 0x30 && s[j] <= 0x3f {
		j++
	}
	if j < len(s) {
		j++ // final byte, e.g. 'm' for SGR
	}
	return j - i
}

// oscEscapeLen is the byte length of the OSC sequence (ESC ']' ...
// terminated by BEL or ESC '\') starting at s[i], or everything up to the
// end of s when it is never terminated.
func oscEscapeLen(s string, i int) int {
	j := i + 2
	for j < len(s) {
		if s[j] == 0x07 {
			j++
			break
		}
		if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
			j += 2
			break
		}
		j++
	}
	return j - i
}

// stringWidth is s's total terminal display width in cells, treating any
// CSI/OSC escape sequence (ansiEscapeLen) as zero columns rather than
// spending a column per byte the way runewidth.StringWidth would on the
// raw ESC/'['/parameter/final-byte runes.
func stringWidth(s string) int {
	w := 0
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			i += ansiEscapeLen(s, i)
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		w += cellWidth(r)
		i += size
	}
	return w
}

// truncateToWidth returns the longest prefix of s whose *visible* display
// width is at most budget, counting only printable runes against budget
// and passing every escape sequence it encounters through byte-for-byte at
// zero cost — so a coloured string's SGR codes survive truncation (and
// still colour whatever visible text remains) instead of being cut off
// mid-sequence or spending columns that belong to the text they decorate.
// A rune that would only partially fit — the case a double-width glyph
// creates when the budget has exactly one column left — is dropped in its
// entirety rather than truncated in half, so the returned prefix's visible
// width is always <= budget and never lands mid-glyph (SPEC requirement
// 24).
//
// SPEC §11.3 ("every truncated coloured run re-emits its own reset"):
// dropping the visible runes that no longer fit must never also drop an
// open BACKGROUND span's own closing reset that happened to sit past the
// cut point in s — a highlighted row's background left open across the
// truncation would otherwise bleed into whatever the caller concatenates
// next (the ellipsis, padding, or the seam/border beyond the panel's own
// width; see settingsRenderRow, which opens one background span and closes
// it with a single trailing reset only at the very end of the composed
// line, long after any mid-line truncation here would have cut it off).
// backgroundSpanTracker below watches only background-setting/-clearing
// SGR parameters as they pass through untouched; if a span is still open
// once this function stops advancing — whether because the budget ran out
// or because s simply ended without ever closing it — a synthetic
// "\x1b[0m" is appended so the returned string always leaves the terminal
// in a closed background state, at zero visible cost. Foreground-only runs
// (no background ever opened) are untouched: escape_width_test.go's
// TestTruncateToWidthKeepsEscapeBytesItPassesOver deliberately exercises a
// foreground-only span truncated mid-run and asserts NO reset is
// synthesised there — dropping a foreground colour's own trailing reset
// changes only the colour of text that already stopped being emitted
// (whatever comes next in the same coloured run resolves its own
// foreground itself, panel.go's colorToken/bgColorToken and
// settingsRenderRow always emit one attribute-scoped SGR before their
// text), never the shape of another panel's surface the way an open
// background does.
func truncateToWidth(s string, budget int) string {
	if budget <= 0 {
		return ""
	}
	var out strings.Builder
	var bg backgroundSpanTracker
	width := 0
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			n := ansiEscapeLen(s, i)
			esc := s[i : i+n]
			bg.observe(esc)
			out.WriteString(esc)
			i += n
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		w := cellWidth(r)
		if width+w > budget {
			break
		}
		out.WriteString(s[i : i+size])
		width += w
		i += size
	}
	if bg.open {
		out.WriteString("\x1b[0m")
	}
	return out.String()
}

// backgroundSpanTracker watches the SGR (CSI ... 'm') escape sequences
// truncateToWidth passes through and reports whether the run currently
// sits inside an open BACKGROUND span — a background colour set (ANSI
// 40-47/100-107, or the extended "48;5;N"/"48;2;R;G;B" forms bgSgrForToken
// emits, see theme_color.go) that has not since been cleared by either a
// bare background reset (49) or a full reset (0, or an SGR escape with no
// parameters at all, which the standard treats identically to 0). Only
// background state is tracked (see truncateToWidth's doc comment for why
// foreground is deliberately left alone); other SGR attributes (bold,
// underline, foreground) are parsed only far enough to skip their own
// extended parameters correctly so a background code sharing one escape
// with them is not misread.
type backgroundSpanTracker struct {
	open bool
}

func (b *backgroundSpanTracker) observe(esc string) {
	if len(esc) < 3 || esc[1] != '[' || esc[len(esc)-1] != 'm' {
		return // not an SGR sequence (e.g. an OSC title, or a cursor move)
	}
	params := esc[2 : len(esc)-1]
	fields := strings.Split(params, ";")
	for i := 0; i < len(fields); i++ {
		code := fields[i]
		if code == "" || code == "0" {
			b.open = false
			continue
		}
		n, err := parseSGRCode(code)
		if err != nil {
			continue
		}
		i += b.observeCode(n, fields[i+1:])
	}
}

// observeCode applies one parsed SGR parameter n to the tracker and returns
// how many of the following fields (rest) belong to it and must be skipped.
func (b *backgroundSpanTracker) observeCode(n int, rest []string) int {
	switch {
	case n == 49:
		b.open = false
	case isBackgroundSGR(n):
		b.open = true
	case n == 48:
		b.open = true
		return extendedColourSkip(rest)
	case n == 38:
		return extendedColourSkip(rest)
	}
	return 0
}

// isBackgroundSGR reports whether n is a basic (40-47) or bright (100-107)
// background-setting SGR parameter.
func isBackgroundSGR(n int) bool {
	return n >= 40 && n <= 47 || n >= 100 && n <= 107
}

// extendedColourSkip is the number of fields after a 48/38 selector that
// make up its extended colour: "5;N" (two) or "2;R;G;B" (four). They are
// skipped so they are never mistaken for their own top-level SGR codes (and
// an accompanying 48 later in the same escape is not misaligned).
func extendedColourSkip(rest []string) int {
	if len(rest) == 0 {
		return 0
	}
	switch rest[0] {
	case "5":
		return 2
	case "2":
		return 4
	}
	return 0
}

// parseSGRCode parses one semicolon-separated SGR parameter as a decimal
// integer, without pulling in strconv's full surface for what is always a
// short run of ASCII digits from an escape sequence deck itself generated.
func parseSGRCode(s string) (int, error) {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("not a digit: %q", s)
		}
		n = n*10 + int(r-'0')
	}
	return n, nil
}

// padToWidth appends single-column space runes to s until its display
// width is exactly width. Callers only ever pass a s whose width is
// already <= width (typically truncateToWidth's own result), so this never
// needs to remove anything — padding a wide-rune-safe prefix can never
// overshoot.
func padToWidth(s string, width int) string {
	w := stringWidth(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

// padTrunc pads s with trailing spaces to exactly width display columns, or
// truncates it (appending the ellipsis when there is room for one) so every
// content line inside a panel is exactly width columns wide — the border
// after it always lands in the same column, and a double-width glyph that
// would straddle the truncation point is dropped whole rather than split
// (SPEC requirement 24; task 019 — this used to count runes, not cells).
func (m Model) padTrunc(s string, width int) string {
	if width <= 0 {
		return ""
	}
	sw := stringWidth(s)
	if sw <= width {
		return s + strings.Repeat(" ", width-sw)
	}
	ellW := stringWidth(m.ellipsis())
	if width <= ellW {
		return padToWidth(truncateToWidth(s, width), width)
	}
	budget := width - ellW
	t := padToWidth(truncateToWidth(s, budget), budget)
	return t + m.ellipsis()
}

// wrapText greedily word-wraps s into lines of at most width runes. A single
// word longer than width is placed on its own (overflowing) line rather than
// split, since padTrunc downstream still truncates it to the panel's column
// budget; wrapping never fabricates a hyphen deck's own copy did not write.
// wrapText greedily word-wraps s into lines of at most width DISPLAY
// COLUMNS (task 030 -- this used to count runes; a coloured line's SGR
// escape bytes inflated its perceived width, making a coloured dialog line
// wrap far sooner than an identical uncoloured one). stringWidth already
// treats every CSI/OSC escape sequence as zero columns, and strings.Fields
// only ever splits on whitespace bytes, never inside an escape sequence, so
// a "word" that carries a self-contained colorToken span (SGR...text...
// reset) stays intact and displays correctly wherever it lands.
func wrapText(s string, width int) []string {
	if width <= 0 {
		return []string{s}
	}
	var lines []string
	var cur string
	for _, word := range strings.Fields(s) {
		switch {
		case cur == "":
			cur = word
		case stringWidth(cur)+1+stringWidth(word) <= width:
			cur += " " + word
		default:
			lines = append(lines, cur)
			cur = word
		}
	}
	if cur != "" || len(lines) == 0 {
		lines = append(lines, cur)
	}
	return lines
}

// sidebarTopLine draws the sidebar's top border (left corner + top only,
// SPEC requirement 18: the sidebar never draws its own right border). title
// is embedded right after the corner, e.g. "╭ deck — sessions ────".
func (m Model) sidebarTopLine(width int, title string) string {
	bc := m.box()
	inner := width - 1
	label, remain := m.borderLabel(title, inner)
	tok := m.sidebarBorderToken()
	return m.canvasBackground(theme.Background,
		m.borderColor(tok, bc.topLeft), label, m.borderColor(tok, strings.Repeat(bc.horizontal, remain)))
}

// sidebarBottomLine draws the sidebar's bottom border (left corner + bottom
// only, same reasoning as sidebarTopLine).
func (m Model) sidebarBottomLine(width int) string {
	bc := m.box()
	tok := m.sidebarBorderToken()
	return m.canvasBackground(theme.Background,
		m.borderColor(tok, bc.bottomLeft), m.borderColor(tok, strings.Repeat(bc.horizontal, width-1)))
}

// canvasBackground composes zero or more chrome fragments onto ONE
// continuous background span, painted in tok's colour (SPEC requirement
// R118: "deck paints its own canvas, not the terminal's") -- the single
// place every chrome builder in this file (and the row/group-header/
// banner/footer builders in tui.go and group.go that call it) opens a
// background, instead of each hand-rolling its own
// "seq + text + \x1b[0m" the way sidebarContentLine/fullBoxContentLine
// used to before this task.
//
// THE RESET-CLEARS-BACKGROUND TRAP this closes (internal/theme's
// foregroundSGR/backgroundSGR doc comments, theme_color.go, already name
// it): an SGR "\x1b[0m" reset clears EVERY attribute the terminal is
// holding -- background included, not just the one attribute whatever
// emitted it opened. Every self-resetting span this package already has
// (colorToken, bgColorToken, borderColor, settingsRenderRowOpen's own
// foreground segments do NOT self-reset, but colorToken-based labels like
// borderLabel do) ends in exactly that reset -- so a naive "open tok's
// background, embed a coloured border glyph or label, close with one
// final reset" composition has its OWN background cancelled the instant
// that embedded glyph's own trailing reset fires, long before the rest of
// the line is emitted: a single background prefix per line stops working
// at the first coloured glyph. canvasBackground instead re-opens tok's
// background sequence immediately after EVERY "\x1b[0m" it finds anywhere
// in parts, so the span survives being interrupted by any number of
// embedded self-resetting runs, and closes the whole thing with exactly
// one trailing reset of its own.
//
// tok == "" (or a colour-disabled/lookup-failed backgroundSGR, e.g.
// NO_COLOR) leaves parts untouched and appends no reset at all -- the
// "paint nothing" case every call site already relied on before this
// helper existed.
//
// Callers that embed FOREIGN content that must never be repainted (a
// captured tmux pane's own SGR bytes -- previewContentLine's captured
// text, task 006/R118) must NEVER pass that text through this function:
// composing it here would re-open deck's own background the instant the
// pane's own content happened to reset, repainting the pane's colours
// with deck's. Those callers instead wrap only the frame/padding pieces
// that surround the foreign text in separate canvasBackground calls, and
// insert a fresh, explicit "\x1b[0m" of their own right after the foreign
// text -- never inside a canvasBackground call (see previewContentLine
// and fullBoxPreviewContentLine below).
//
// THE FOREGROUND HALF (GH #24's second report, R118's own success
// criteria only ever named the background): painting a background without
// also naming a foreground moves the readability problem rather than
// fixing it. R118 made deck open `background` under every cell it draws;
// any run of text inside that span which never opened a foreground of its
// own still renders in the TERMINAL's default foreground -- and on a
// terminal whose default foreground is white/light, a light theme's own
// light canvas underneath it is the "white session text on light
// background, almost unreadable" the operator reported on parchment after
// R118 shipped. Measured on a real parchment frame (a pty capture walked
// with an SGR state machine): 30 deck-owned runs carried NO explicit
// foreground at all -- the sidebar's `socket: deck` line, the preview
// placeholder's cwd line and its "No live preview captured for this row
// yet." sentence, the crop geometry line ("77x40 of 116x44"), all 16 crop
// markers (`»`), the footer's status-reason line and its seven ` · `
// legend separators. Every one of them is deck's own copy, composed as
// plain text by a builder that (correctly) leaves colour to whoever paints
// the line.
//
// So the canvas is a foreground AND a background: this opens
// theme.Text -- §11.6's body-text token, the semantically right default
// for deck's own prose -- alongside tok's background, and re-opens BOTH
// after every inner reset for exactly the reset-clears-every-attribute
// reason above. A run that wants a different colour still wins for its own
// cells: colorToken/borderColor emit their own 38;2 foreground after this
// one, and the next reset falls back to the canvas pair rather than to the
// terminal's default. Nothing about the background half changes, so
// R118's own per-cell background assertions are untouched.
//
// text-on-tok is held to internal/theme's contrast floor for every
// background token this function is actually called with that can carry a
// deck-drawn GLYPH (Background, Surface, Selection, SelectionIdle) by
// TestCanvasDefaultForegroundClearsFloor there. The two remaining tokens
// callers pass -- Accent and Badge, sidebarGutterBar's two bar colours --
// are deliberately NOT in that table and must never be: `text` is
// unreadable on both in every built-in (parchment 2.67:1, matrix 1.00:1),
// which is fine only because every glyph the gutter bar draws carries an
// explicit `background` foreground of its own (see sidebarGutterBar in
// tui.go, and TestGutterBarContrastFloor in internal/theme for that pair's
// own floor). The bar's own cells therefore never fall back to this
// default; TestSidebarGutterCellsNeverFallBackToCanvasForeground pins that.
//
// NO_COLOR/DECK_COLOR=0 is unchanged: backgroundSGR already returns ok
// false there, so parts come back byte-for-byte, with no foreground added
// either.
func (m Model) canvasBackground(tok theme.Token, parts ...string) string {
	joined := strings.Join(parts, "")
	seq, ok := m.backgroundSGR(tok)
	if !ok {
		return joined
	}
	// foregroundSGR is gated on the same m.settings.Color as backgroundSGR,
	// so reaching here with ok already true means the only way this second
	// lookup fails is a theme missing the Text token entirely -- a Theme
	// built by hand outside theme.Parse. Paint the background alone in that
	// case rather than dropping the canvas altogether.
	if fg, fgOK := m.foregroundSGR(theme.Text); fgOK {
		seq += fg
	}
	reopened := strings.ReplaceAll(joined, "\x1b[0m", "\x1b[0m"+seq)
	return seq + reopened + "\x1b[0m"
}

// canvasFillLine paints one full-width row that is NOT inside a bordered
// panel -- a banner, the theme picker, a notification, a footer -- so that
// the theme's canvas covers the whole terminal row rather than only the
// cells the text happens to occupy (operator request, 2026-09-18; the
// half-painted rows above and below deck's frame are the most visible
// remaining instance of SPEC.md:1576's "every cell deck draws").
//
// The padding is applied ONLY when deck is actually painting. Under
// NO_COLOR/DECK_COLOR=0 there is no background to cover, so padding would
// add trailing whitespace for nothing -- and this package's NO_COLOR tests
// rightly assert those lines come back byte-for-byte as their own plain
// content (see TestSettingsFooterUnderNoColorCarriesNoEscapes). Painting
// and filling are the same decision, so they are made in one place.
func (m Model) canvasFillLine(s string, width int) string {
	if _, ok := m.backgroundSGR(theme.Background); ok {
		s = padToWidth(s, width)
	}
	return m.canvasBackground(theme.Background, s)
}

// canvasWrapText mirrors wrapText's own word-wrapping, additionally
// composing each returned line through canvasBackground above (task 004,
// R118) so a banner/note/toast line -- mainView's startupBanner,
// themeBanner, sortOrderBanner, themePickerLines, attachErrorLines,
// resumeNoteLines, selectionCopyNoteLines, undoNoteLines,
// deleteUndoNoteLines, archiveUndoNoteLines, archiveUndoneRebuildNoteLines,
// teardownHookNoteLines, pendingDeleteLines and filterStatusLine, all
// rendered OUTSIDE the bordered sidebar/preview panels -- carries deck's
// own `background` token too, rather than being left entirely to the
// terminal's own background the way it was before this task (SPEC.md:1576:
// "deck paints its own canvas... across every cell deck draws").
//
// Each line IS padded out to width before it is painted (operator request,
// 2026-09-18). The earlier reasoning here -- that a banner has no frame
// column budget to fill, so painting only the text cells was enough -- was
// wrong about what the reader sees: a banner, the theme picker, the footer
// hint line and the "copied" notification all sit OUTSIDE the bordered
// panels, spanning the terminal, and painting only their text leaves the
// rest of the row at the terminal's own background. The result is a
// ragged half-painted stripe above and below deck's frame, which is
// exactly the "deck paints its own canvas" failure of SPEC.md:1576 --
// every cell deck draws, not every cell deck writes a glyph into. A line
// that occupies a full terminal row draws that whole row.
//
// padToWidth is display-width aware (stringWidth skips SGR), so padding
// composes correctly with a line that already carries colour of its own.
func (m Model) canvasWrapText(s string, width int) []string {
	lines := wrapText(s, width)
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = m.canvasFillLine(line, width)
	}
	return out
}

// canvasResetIfPainting returns "\x1b[0m" when EITHER canvasBackground(tok,
// ...) would actually open a background (i.e. colour is enabled and tok
// resolves) OR foreign itself carries any escape byte, and "" only when
// neither is true. previewContentLine and fullBoxPreviewContentLine
// (below) need exactly this conditional reset: unlike every OTHER call
// site in this file, they cannot route captured pane content through
// canvasBackground itself (task 006/R118 -- that would scan the pane's
// own bytes for "\x1b[0m" and repaint the pane with deck's colour), so
// they emit their own explicit reset right after the pane text by hand.
//
// The two disjuncts are independent on purpose (task cure-03-01-2/R118):
// a real capture's own SGR state is the pane's to open and close, never
// deck's, so it can leave a background/foreground/attribute open at the
// end of a row regardless of whether DECK's own colour painting is on --
// the foreign-content-to-deck boundary must close that state on its own
// terms, not deck's. Checking foreign for any escape byte (0x1b) is a
// conservative, cheap proxy for "might have left SGR open": a captured
// row with zero escape bytes never opened anything, so no reset is owed
// (this is what keeps a genuinely plain captured row -- no colour, no
// attribute -- carrying no escape bytes at all under NO_COLOR, exactly
// like a colour-disabled build with nothing to close); a row with ANY
// escape byte gets the defensive reset even though deck's own painting is
// off, because an extra, idempotent "\x1b[0m" after content that already
// closed itself costs nothing visible, while skipping it when content did
// NOT close itself is exactly the leak this task exists to close.
// Emitting it unconditionally regardless of foreign, the way an earlier
// version of this task's own work did, injects a bare "\x1b[0m" even for
// plain, escape-free foreign text under colour-disabled builds, breaking
// every plain-text assertion that (rightly) expects a colour-disabled
// render of plain input to carry no escape bytes at all -- that is why
// foreign, not just tok's own colour state, gates the second disjunct.
func (m Model) canvasResetIfPainting(tok theme.Token, foreign string) string {
	if _, ok := m.backgroundSGR(tok); ok {
		return "\x1b[0m"
	}
	if strings.Contains(foreign, "\x1b") {
		return "\x1b[0m"
	}
	return ""
}

// sidebarContentLine draws one content row inside the sidebar: left border,
// one column of padding (SPEC requirement 17), an optional gutter (task
// 008/R119), text padded/truncated to fill the rest, then a trailing
// column of padding so sidebar content never touches the seam — that
// column, one past the trailing padding, belongs to the preview's left
// border, the single seam (requirement 18). Only the real sidebar (width
// >= SidebarWidthFloor) reserves this trailing column; collapsedStripContentLine
// below covers the 3-wide collapsed strip, which has no spare column to
// give up.
//
// gutter (task 008/R119) is a sidebarLineRow entry's own reserved leftmost
// columns — the selection arrow, and (from task 009 on) the mark cue —
// laid down here, OUTSIDE the call to padTrunc below: text never carries
// it, so truncating a long name can never synthesise a reset inside the
// gutter's own span, and the row's actual content budget is width-3 MINUS
// the gutter's own width, never width-3 itself (SPEC §11.3: "The marker
// text lives in its own columns, outside the row's text run"). "" for
// every line that reserves no gutter (headers, the empty-state message,
// the socket line), which keeps exactly the old width-3 budget.
//
// bg (task 321, R58b) is the row's selection/selection_idle/surface-stripe
// background token, or "" for lines that carry none (headers, the empty-
// state message, the socket line) -- "" resolves to theme.Background
// (task 004, R118: "deck paints its own canvas") rather than to no
// background at all, so a header/empty-state/socket line, and every
// short row's pad-fill past its own text, still carries the theme's own
// background instead of falling through to the terminal's. Whichever
// token applies is opened ONCE right after the border and closed ONCE at
// the very end (via canvasBackground, which also re-opens it after any
// inner reset a coloured segment of text embeds -- the reset-clears-
// background trap canvasBackground's own doc comment names), so it spans
// every column from the border to the trailing pad column before the seam
// — the leading pad column, the gutter, the text itself (or its pad-fill
// when the name is short), AND the trailing pad column — rather than
// stopping the moment sidebarRowLines' own text ends the way a per-segment
// reset used to.
func (m Model) sidebarContentLine(width int, gutter, text string, bg theme.Token) string {
	bc := m.box()
	border := m.borderColor(m.sidebarBorderToken(), bc.vertical)
	gutterWidth := stringWidth(gutter)
	textWidth := width - 3 - gutterWidth
	if textWidth < 0 {
		textWidth = 0
	}
	padded := m.padTrunc(text, textWidth)
	base := bg
	if base == "" {
		base = theme.Background
	}
	return m.canvasBackground(base, border, " ", gutter, padded, " ")
}

// collapsedStripContentLine draws one content row of the 3-column
// collapsed strip (SPEC requirement 15): left border, one column of
// padding, then a single content column with nothing after it — the
// requirement-17 trailing pad in sidebarContentLine does not apply here
// because the strip's whole width is already spent on the marker; giving
// up a column would leave no room for the » glyph or the attention digits.
// Carries theme.Background across border+pad+content like every other
// line in this file (task 004, R118) -- the strip has no per-row override
// token (it never renders a session row), so it always paints the plain
// canvas.
func (m Model) collapsedStripContentLine(width int, text string) string {
	bc := m.box()
	border := m.borderColor(m.sidebarBorderToken(), bc.vertical)
	return m.canvasBackground(theme.Background, border, " ", m.padTrunc(text, width-2))
}

// previewTopLine draws the preview's top border on all sides. When seam is
// true, the left corner is the seam's T-junction (SPEC requirement 18)
// rather than a fresh top-left corner, because the sidebar's own top border
// occupies the row to its left.
func (m Model) previewTopLine(width int, title string, seam bool) string {
	bc := m.box()
	left := bc.topLeft
	leftTok := m.previewBorderToken()
	if seam {
		left = bc.seamTop
		leftTok = m.seamBorderToken()
	}
	inner := width - 2
	label, remain := m.borderLabel(title, inner)
	tok := m.previewBorderToken()
	return m.canvasBackground(theme.Background,
		m.borderColor(leftTok, left), label, m.borderColor(tok, strings.Repeat(bc.horizontal, remain)), m.borderColor(tok, bc.topRight))
}

// previewBottomLine mirrors previewTopLine for the bottom edge.
func (m Model) previewBottomLine(width int, seam bool) string {
	bc := m.box()
	left := bc.bottomLeft
	leftTok := m.previewBorderToken()
	if seam {
		left = bc.seamBottom
		leftTok = m.seamBorderToken()
	}
	inner := width - 2
	tok := m.previewBorderToken()
	return m.canvasBackground(theme.Background,
		m.borderColor(leftTok, left), m.borderColor(tok, strings.Repeat(bc.horizontal, inner)), m.borderColor(tok, bc.bottomRight))
}

// previewLineOwner records, per previewBodyLines row, whether the row is
// deck's OWN composed copy (the no-session sentence, previewPlaceholderLines'
// text, and the blank fitLines pad around either) -- which paints exactly
// like every other chrome cell in this file -- or a foreign captured tmux
// pane's own screen content (task 006/R118: "captured pane content is never
// repainted"), which previewContentLine/fullBoxPreviewContentLine below must
// leave exactly as the pane left it. previewBodyLines is the one place that
// decides which a given row is; the two content-line builders only ever act
// on what it tells them, never re-derive it from the text itself.
type previewLineOwner bool

const (
	previewLineForeign   previewLineOwner = false
	previewLineDeckOwned previewLineOwner = true
)

// deckOwnedPreviewLines/foreignPreviewLines build a previewBodyLines
// provenance slice of length n, all one owner -- previewBodyLines' own
// branches are each entirely one or the other (never a per-branch mix), so
// neither helper takes a predicate.
func deckOwnedPreviewLines(n int) []previewLineOwner {
	owners := make([]previewLineOwner, n)
	for i := range owners {
		owners[i] = previewLineDeckOwned
	}
	return owners
}

func foreignPreviewLines(n int) []previewLineOwner {
	return make([]previewLineOwner, n) // zero value is previewLineForeign
}

// previewContentLine draws one content row inside the preview: left border
// (the seam in side-by-side mode -- coloured by seamBorderToken, the
// shared either-panel-focused rule, not previewBorderToken), one column of
// padding, text, one column of padding, right border coloured by
// previewBorderToken as always (SPEC requirement 17).
//
// owned (previewBodyLines' own per-row provenance, task 002/B1) tells this
// function which of the two compositions applies. When owned, text is
// deck's own composed copy (the no-session sentence, a placeholder line, or
// blank pad) and the WHOLE row -- both borders, both pad columns and text --
// is one canvasBackground span, exactly like every other chrome line in
// this file. When not owned, text is a captured tmux pane's own screen
// content (cropPreviewBottomLeft) carrying the PANE's own SGR bytes, not
// deck's -- task 006/R118's "captured pane content is never repainted"
// means this is deliberately NOT one canvasBackground call spanning
// border+pad+text: doing that would scan text itself for "\x1b[0m" and
// re-open deck's background right after any reset the PANE emitted,
// repainting the pane's own colours with deck's. Instead the left
// border+pad and right pad+border are each their own, separate
// canvasBackground span (so they still carry theme.Background, and still
// survive borderColor's own embedded reset correctly), and an explicit
// "\x1b[0m" is emitted right after text -- before the right span's own
// background-open -- so nothing text leaves attribute-wise (bold,
// underline, a foreground it never reset) can bleed into deck's own
// padding/border past it either.
func (m Model) previewContentLine(width int, text string, owned bool) string {
	bc := m.box()
	inner := width - 4
	leftBorder := m.borderColor(m.seamBorderToken(), bc.vertical)
	rightBorder := m.borderColor(m.previewBorderToken(), bc.vertical)
	padded := m.padTrunc(text, inner)
	if owned {
		return m.canvasBackground(theme.Background, leftBorder, " ", padded, " ", rightBorder)
	}
	// The foreign half. tok is theme.Background today and stays so for the
	// unattached preview; the attached one uses theme.Surface, so the two
	// modes remain distinguishable at a glance once deck paints under both
	// (see foreignCanvasToken, and `[ui] preview_paint` for how far the
	// paint reaches).
	tok := m.foreignCanvasToken()
	left := m.canvasBackground(tok, leftBorder, " ")
	right := m.canvasBackground(tok, " ", rightBorder)
	painted := m.repaintForeignDefaults(tok, padded)
	return left + painted + m.canvasResetIfPainting(tok, painted) + right
}

// cropMarker marks a preview row that was cut at the right edge (SPEC
// requirement 23) -- distinct from ellipsis()'s "…"/"...", which truncates
// deck's own copy, because this marks foreign pane output deck did not
// write and is choosing not to reflow. Recorded in
// docs/reports/phase2b1-findings.md per task 018's successCriteria.
func (m Model) cropMarker() string {
	return m.glyph("»", ">")
}

// splitPreviewLines turns a raw capture-pane -e byte capture into one
// string per screen row. tmux's own line endings are bare "\n" (capture-pane
// emulates the terminal itself, so an agent's \r\n or bare \r never survives
// into the capture as a literal byte); the \r\n normalisation here only
// guards fixtures/tests that feed in editor-saved CRLF text files directly,
// as task 018's unit tests do with internal/agent/testdata/preview.
func splitPreviewLines(raw []byte) []string {
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// cropPreviewBottomLeft crops a captured pane's screen to the preview
// panel's content dimensions (SPEC requirement 23): anchored bottom-left,
// so when the real pane is taller than the panel the *newest* rows are kept
// (the bottom-most avail rows of the capture, which is always the pane's
// current full screen -- capture-pane never returns fewer than
// realHeight rows), and every row is cropped to contentWidth columns from
// column one, never reflowed. A pane smaller than the panel in either
// dimension is never stretched to fill it: missing rows are left as blank
// lines below the real content (top-anchored within the panel) rather than
// scaling the real rows to cover the gap.
//
// Whenever the real geometry exceeds the panel in either dimension, the
// first returned line states it in "WxH of realWxrealH" form (SPEC's
// "45×22 of 120×40", rendered with an ASCII "x" since deck's own copy in
// this panel already uses one) so the user knows they are looking at a
// window onto a larger pane; a pane that fits entirely carries no such
// line, since there is then no window to name. Lines cut at the right edge
// have their last visible column replaced by cropMarker() -- replaced, not
// appended past contentWidth, so the panel's right border always lands in
// the same column regardless of crop offset (task 019 makes this
// substitution cell-aware so it can never land inside a wide glyph).
//
// The second return is this slice's own per-row provenance (task 001/B1):
// the geometry line above and the vertical blank-fill rows appended below
// (a pane shorter than contentHeight, top-anchored) are deck's OWN
// composed copy, never a byte of the pane's capture, so both are marked
// previewLineDeckOwned; every row built from an actual captured row via
// cropRow stays previewLineForeign, since that IS the pane's own screen
// content (padded/marked by cropRow, which already routes its own added
// chrome through paintForeignFill). previewContentLine/
// fullBoxPreviewContentLine use this to decide whether the WHOLE row --
// text included -- gets one canvasBackground span (owned) or only the
// flanking border/pad columns (foreign, text left exactly as the pane
// left it).
func (m Model) cropPreviewBottomLeft(raw []byte, contentWidth, contentHeight, realWidth, realHeight int) ([]string, []previewLineOwner) {
	if contentWidth <= 0 || contentHeight <= 0 {
		return nil, nil
	}
	rows := splitPreviewLines(raw)
	cropped := realWidth > contentWidth || realHeight > contentHeight
	visible := bottomRows(rows, previewRowsAvailable(contentHeight, cropped))
	lines := make([]string, 0, contentHeight)
	owners := make([]previewLineOwner, 0, contentHeight)
	if cropped {
		geom := fmt.Sprintf("%dx%d of %dx%d", contentWidth, contentHeight, realWidth, realHeight)
		lines = append(lines, m.padTrunc(geom, contentWidth))
		owners = append(owners, previewLineDeckOwned)
	}
	for _, row := range visible {
		lines = append(lines, m.cropRow(row, contentWidth))
		owners = append(owners, previewLineForeign)
	}
	blank := strings.Repeat(" ", contentWidth)
	for len(lines) < contentHeight {
		lines = append(lines, blank)
		owners = append(owners, previewLineDeckOwned)
	}
	return lines, owners
}

// previewRowsAvailable is how many captured rows fit under the contentHeight
// window: all of it, less the one geometry line a cropped preview spends,
// never below zero.
func previewRowsAvailable(contentHeight int, cropped bool) int {
	avail := contentHeight
	if cropped {
		avail--
	}
	return max(avail, 0)
}

// bottomRows is the last n rows (all of them when there are fewer): the
// bottom-left crop keeps the pane's newest output.
func bottomRows(rows []string, n int) []string {
	if len(rows) > n {
		return rows[len(rows)-n:]
	}
	return rows
}

// paintForeignFill closes whatever SGR state a foreign captured row's own
// bytes may have left open -- an unclosed foreground/background/bold, the
// "attribute left open" case task 003/B1 exists for -- with an explicit
// reset (canvasResetIfPainting, gated on foreign so a colour-disabled
// build with a genuinely plain (escape-free) foreign row still emits no
// escape bytes at all, task cure-03-01-2/R118), then paints s with deck's
// own theme.Background. cropRow below is the only caller: s is always
// deck-drawn padding/crop-marker glyph, never a byte of the pane's own
// capture, so composing it through canvasBackground here is safe in
// exactly the way the doc comments on canvasBackground/previewContentLine
// say a captured pane's OWN bytes never are; foreign is the actual
// captured bytes that precede s on this row (or "" when cropRow's marker
// has replaced the row entirely and no foreign byte reaches this line at
// all), passed through only so canvasResetIfPainting can decide whether
// THIS row's foreign content might have left SGR open -- it is never
// itself painted here.
func (m Model) paintForeignFill(foreign, s string) string {
	return m.canvasResetIfPainting(theme.Background, foreign) + m.canvasBackground(theme.Background, s)
}

// cropRow crops a single captured screen row to exactly contentWidth
// display columns, left-anchored (column one), never splitting a
// double-width glyph at either the truncation point or the marker column
// (SPEC requirement 24). A row whose real display width already fits is
// only padded; a row that overflows has its content truncated to
// contentWidth-1 columns (never mid-glyph, via truncateToWidth) and its
// final column set to cropMarker() -- always a fresh, whole column, never
// a substitution into a rune that might be the left half of a wide glyph.
//
// The pad-fill columns past the pane's own bytes, and the crop marker
// itself, are deck-drawn chrome exactly like the border/pad columns
// flanking the whole row (task 003/B1 part 2/3, SPEC.md:1576) -- never the
// pane's own content -- so both are routed through paintForeignFill,
// which resets before painting them with theme.Background: the pane's own
// bytes are handed back untouched (return row directly / content is only
// ever truncated, never re-composed), and nothing they leave open bleeds
// into deck's own columns past them.
func (m Model) cropRow(row string, contentWidth int) string {
	if contentWidth <= 0 {
		return ""
	}
	if stringWidth(row) <= contentWidth {
		fillWidth := contentWidth - stringWidth(row)
		if fillWidth <= 0 {
			return row
		}
		return row + m.paintForeignFill(row, strings.Repeat(" ", fillWidth))
	}
	marker := m.cropMarker()
	markerW := stringWidth(marker)
	budget := contentWidth - markerW
	if budget <= 0 {
		// The row's own bytes are entirely replaced by the marker here --
		// none of row reaches this line's output -- so there is nothing
		// of the pane's own SGR state in this row to close; foreign is "".
		return m.paintForeignFill("", padToWidth(truncateToWidth(marker, contentWidth), contentWidth))
	}
	content := truncateToWidth(row, budget)
	fillWidth := budget - stringWidth(content)
	tail := strings.Repeat(" ", max(fillWidth, 0)) + marker
	return content + m.paintForeignFill(content, tail)
}

// borderLabel renders a border title (" title ", clamped to inner columns)
// coloured entirely in theme.Title (SPEC requirement 35: "title (panel
// titles)") -- the width/clamp arithmetic below runs on the plain rune
// slice first, and only the final, already-clamped string is wrapped in
// colour, so the self-resetting escape colorToken adds never counts
// against inner and never disturbs the already-coloured border run
// (colorToken's own trailing reset) it is embedded inside. Returns how
// many columns of plain border glyph remain to fill after it.
func (m Model) borderLabel(title string, inner int) (label string, remain int) {
	if title == "" {
		return "", max(inner, 0)
	}
	full := " " + title + " "
	r := []rune(full)
	if len(r) >= inner {
		if inner <= 0 {
			return "", 0
		}
		return m.colorToken(theme.Title, string(r[:inner])), 0
	}
	return m.colorToken(theme.Title, full), inner - len(r)
}

// fullBoxTop/fullBoxBottom/fullBoxContentLine draw an independent, fully-
// bordered panel's top/bottom/content edges — used for the stacked layout
// mode (§11.2), where the list and preview panels stack vertically rather
// than sharing a vertical seam, so each keeps all four of its own borders,
// and for framedDialog, which wraps every dialog/overlay in the same box.
// focused selects theme.BorderFocus vs. theme.Border for whichever role the
// caller is drawing. Every framedDialog call always passes focused=true
// (a dialog is always the one interactive surface once open). The stacked
// layout's own two calls (renderStackedFrame) pass !m.previewFocused()/
// m.previewFocused() respectively (task 063/II-44) — before interactive
// mode existed the sidebar box was unconditionally true and the preview
// box unconditionally false, since focus could never leave the sidebar.
func (m Model) fullBoxTop(width int, title string, focused bool) string {
	bc := m.box()
	inner := width - 2
	label, remain := m.borderLabel(title, inner)
	tok := theme.Border
	if focused {
		tok = theme.BorderFocus
	}
	return m.canvasBackground(theme.Background,
		m.borderColor(tok, bc.topLeft), label, m.borderColor(tok, strings.Repeat(bc.horizontal, remain)), m.borderColor(tok, bc.topRight))
}

func (m Model) fullBoxBottom(width int, focused bool) string {
	bc := m.box()
	tok := theme.Border
	if focused {
		tok = theme.BorderFocus
	}
	return m.canvasBackground(theme.Background,
		m.borderColor(tok, bc.bottomLeft), m.borderColor(tok, strings.Repeat(bc.horizontal, width-2)), m.borderColor(tok, bc.bottomRight))
}

// bg (task 322/R58c) is the row's selection/selection_idle/surface-stripe
// background token, or "" for a line that carries none -- "" resolves to
// theme.Background (task 004, R118), same fallback as sidebarContentLine,
// so a dialog row (every framedDialog/framedDialogScrollable call passes
// "") and a plain stacked-sidebar row both still paint the canvas rather
// than falling through to the terminal's own background.
// renderStackedFrame's sidebar loop is the one caller that ever passes a
// REAL override token, threading through the SAME sidebarEntry.bg task 321
// already computes for the side-by-side layout, so the stacked fallback
// gets the identical full-width-highlight treatment rather than the
// text-only span task 321 originally left it with. Geometry/opening
// discipline mirrors sidebarContentLine exactly: open once right after the
// left border, span the padding-fill and both flanking padding columns,
// close once at the very end (via canvasBackground, which re-opens the
// span after any inner reset a coloured text segment embeds) -- text
// itself must therefore carry no background of its own (fullBoxContentLine's
// own sidebar-loop caller composes it via settingsRenderRowOpen for exactly
// this reason, same as sidebarRowLines).
//
// text here is ALWAYS deck's own composed line (a dialog's own wrapped
// body text, or sidebarRowLines' row text) -- never a captured tmux pane's
// screen content. The stacked layout's PREVIEW panel, which does render
// captured pane content, uses fullBoxPreviewContentLine below instead,
// precisely because this function's scan-and-reopen composition must never
// run over foreign SGR bytes (task 006/R118).
//
// gutter (task 046, mirroring sidebarContentLine's own task-008 parameter)
// is a sidebar row's own reserved selection/mark-cue columns, composed
// OUTSIDE text's own padTrunc budget exactly like sidebarContentLine: the
// content width shrinks by the gutter's own display width before padTrunc
// ever sees it, so a long name's truncation can never eat into the
// gutter's own span. Every non-sidebar caller (both framedDialog variants)
// passes "" here, which costs them nothing -- stringWidth("") is 0, so
// inner is exactly what it always was for them.
func (m Model) fullBoxContentLine(width int, gutter, text string, focused bool, bg theme.Token) string {
	bc := m.box()
	tok := theme.Border
	if focused {
		tok = theme.BorderFocus
	}
	border := m.borderColor(tok, bc.vertical)
	gutterWidth := stringWidth(gutter)
	inner := width - 4 - gutterWidth
	if inner < 0 {
		inner = 0
	}
	padded := m.padTrunc(text, inner)
	base := bg
	if base == "" {
		base = theme.Background
	}
	return m.canvasBackground(base, border, " ", gutter, padded, " ", border)
}

// fullBoxPreviewContentLine mirrors fullBoxContentLine's geometry exactly
// (both borders, one flanking pad column each) for the ONE caller that
// feeds it a captured tmux pane's own screen content (renderStackedFrame's
// preview loop) rather than deck's own composed text -- so, like
// previewContentLine's own doc comment explains, the border+pad pieces on
// each side are their own separate canvasBackground spans (still painting
// theme.Background, still surviving borderColor's embedded reset), and an
// explicit "\x1b[0m" is emitted right after text, before the right span's
// own background-open, so the pane's own content is never scanned for
// "\x1b[0m" and never repainted, and nothing it leaves open (colour, bold,
// underline) bleeds into deck's own trailing padding/border (task 006,
// R118: "captured pane content is never repainted").
//
// owned (previewBodyLines' own per-row provenance, task 002/B1) selects
// between that composition and the one every OTHER row in this file
// already gets: when text is deck's own composed copy -- the no-session
// sentence, a placeholder line, or blank pad, never a captured pane's own
// bytes -- the whole row (both borders, both pad columns and text) is one
// canvasBackground span instead, exactly like fullBoxContentLine's own.
func (m Model) fullBoxPreviewContentLine(width int, text string, focused bool, owned bool) string {
	bc := m.box()
	inner := width - 4
	tok := theme.Border
	if focused {
		tok = theme.BorderFocus
	}
	border := m.borderColor(tok, bc.vertical)
	padded := m.padTrunc(text, inner)
	if owned {
		return m.canvasBackground(theme.Background, border, " ", padded, " ", border)
	}
	canvas := m.foreignCanvasToken() // see previewContentLine above
	left := m.canvasBackground(canvas, border, " ")
	right := m.canvasBackground(canvas, " ", border)
	painted := m.repaintForeignDefaults(canvas, padded)
	return left + painted + m.canvasResetIfPainting(canvas, painted) + right
}

// dialogWidth is every §11.4 dialog/overlay's box width (SPEC.md:1070,
// task 030): 80% of the viewport, clamped to [26, 80] columns. At the
// documented supported minimum viewport (80 columns, §11), this resolves to
// 64; it only reaches the 80 ceiling once the viewport is 100 columns or
// wider. The lower clamp and the take-the-full-viewport fallback below it
// are best-effort only on a below-minimum terminal (SPEC.md:1071-1074) --
// not a size this phase carries test obligations for -- so a viewport
// narrower than the clamp itself is handed back as-is rather than padded
// out to 26.
func (m Model) dialogWidth() int {
	viewport, _ := m.frameSize()
	w := viewport * 80 / 100
	switch {
	case w > 80:
		w = 80
	case w < 26:
		if viewport < 26 {
			return viewport
		}
		w = 26
	}
	return w
}

// framedDialog wraps a dialog/overlay's existing free-form text in the same
// rounded/ASCII box used by the main view's panels (SPEC requirement 16:
// "on every panel, dialog and overlay"), at dialogWidth's fixed viewport-
// derived width rather than growing to fit the widest existing line (task
// 030 -- SPEC.md:1070 states the box's width is a function of the
// viewport, not of the dialog's own content). A content line wider than
// the box's inner budget wraps at a word boundary (wrapText, ANSI-aware via
// stringWidth) instead of being truncated away -- several dialog help
// lines carry a reason a truncated line would lose, so this never elides a
// substring in favour of keeping one physical line.
func (m Model) framedDialog(body string) string {
	return m.dialogBox(m.dialogBodyLines(body), m.canvasContentLine)
}

// framedFormDialog is framedDialog for a form drawn in the §11.4 field style:
// its interior is painted `surface`.
func (m Model) framedFormDialog(body string) string {
	return m.dialogBox(m.dialogBodyLines(body), m.formContentLine)
}

// dialogBodyLines is a whole dialog's lines: its wrapped body and any
// field-copy note.
func (m Model) dialogBodyLines(body string) []string {
	return append(m.wrapDialogLines(body), m.fieldCopyNoteBodyLines()...)
}

// canvasContentLine is one content line of a dialog on the canvas.
func (m Model) canvasContentLine(width int, line string) string {
	return m.fullBoxContentLine(width, "", line, true, "")
}

// dialogBox boxes lines, drawing each one with content.
func (m Model) dialogBox(lines []string, content func(int, string) string) string {
	boxWidth := m.dialogWidth()
	out := make([]string, 0, len(lines)+2)
	out = append(out, m.fullBoxTop(boxWidth, "", true))
	for _, line := range lines {
		out = append(out, content(boxWidth, line))
	}
	out = append(out, m.fullBoxBottom(boxWidth, true))
	return strings.Join(out, "\n")
}

// wrapDialogLines is framedDialog/framedDialogScrollable's shared
// body-to-lines step: split the raw body into physical lines, word-
// wrapping (ANSI-aware, via stringWidth/wrapText) any line wider than the
// box's own inner width instead of ever truncating it away.
func (m Model) wrapDialogLines(body string) []string {
	inner := m.dialogWidth() - 4
	if inner < 1 {
		inner = 1
	}
	rawLines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	var lines []string
	for _, line := range rawLines {
		if stringWidth(line) <= inner {
			lines = append(lines, line)
			continue
		}
		lines = append(lines, wrapText(line, inner)...)
	}
	return lines
}

// wrapDialogRegion is wrapDialogLines' line-slice counterpart: wrap each
// logical line of a dialog REGION (a head/list/tail group a dialog assembles
// separately so it can scroll one of them independently, task 018) and keep
// the blank separator lines intact -- wrapDialogLines trims trailing newlines
// off the body it is given, so joining a region that ends in a blank line and
// wrapping that would silently lose the separator.
func (m Model) wrapDialogRegion(lines []string) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if line == "" {
			out = append(out, "")
			continue
		}
		out = append(out, m.wrapDialogLines(line)...)
	}
	return out
}

// dialogContentBudget is framedDialogScrollable's own content-row budget:
// the frame height minus the box's own top/bottom border -- the most rows
// a scrollable overlay's body may ever render at once without pushing the
// whole dialog past the frame budget (task 078, requirement 39 residual).
func (m Model) dialogContentBudget() int {
	_, frameHeight := m.frameSize()
	budget := frameHeight - 2
	if budget < 1 {
		budget = 1
	}
	return budget
}

// dialogMaxScroll is the largest scroll offset framedDialogScrollable will
// ever honour for this body: zero once the wrapped body already fits
// inside dialogContentBudget, otherwise the number of lines hanging off
// the bottom of one full page. Callers use this to clamp a stored scroll
// offset without re-deriving framedDialogScrollable's own slicing.
func (m Model) dialogMaxScroll(body string) int {
	lines := m.wrapDialogLines(body)
	budget := m.dialogContentBudget()
	if len(lines) <= budget {
		return 0
	}
	return len(lines) - budget
}

// dialogScrollBy is the one scroll step every scrollable overlay uses
// (task 078; step size made a parameter for R73/issue #7, which needed a
// line-granular scroll and must not grow a second scroller): move current
// by step lines in direction dir (dir<0 up, dir>0 down), clamped to
// [0, dialogMaxScroll(body)] so repeated presses past the bottom (or past
// the top) cannot inflate the stored offset past what the very next render
// would ever show. A step below 1 would make a keypress a silent no-op, so
// it is treated as 1.
func (m Model) dialogScrollBy(current int, body string, dir, step int) int {
	if step < 1 {
		step = 1
	}
	next := current + dir*step
	if next < 0 {
		next = 0
	}
	if maxScroll := m.dialogMaxScroll(body); next > maxScroll {
		next = maxScroll
	}
	return next
}

// dialogScrollByPage is PgUp/PgDn's own step: one full dialogContentBudget
// page. Consecutive pages deliberately share no line (the step is the
// whole content budget, not budget-1): that is the behaviour task 078
// shipped and R73 keeps it unchanged on purpose, because the arrows now
// cover the "read across the seam" case a one-line overlap existed for.
func (m Model) dialogScrollByPage(current int, body string, dir int) int {
	return m.dialogScrollBy(current, body, dir, m.dialogContentBudget())
}

// dialogScrollByLines is up/down, their j/k aliases and the wheel's own
// step (R73, issue #7): exactly one wrapped body line, so the first
// visible line advances or retreats by one and no more.
func (m Model) dialogScrollByLines(current int, body string, dir int) int {
	return m.dialogScrollBy(current, body, dir, 1)
}

// scrollableOverlayKind names the three overlays that render through
// framedDialogScrollable and therefore have a viewport a wheel notch can
// move: `?` help, `i` detail and `E` event log (R73, issue #7).
type scrollableOverlayKind int

const (
	overlayScrollNone scrollableOverlayKind = iota
	overlayScrollHelp
	overlayScrollDetail
	overlayScrollEventLog
)

// wheelScrollableOverlay answers which scrollable overlay a wheel event
// belongs to, mirroring Update's own KeyMsg dispatch order EXACTLY (its
// chain of `if m.creating { return m.updateCreate(msg) }` clauses):
// whichever overlay would receive a `down` keypress right now is the one
// the wheel scrolls, and if that overlay is not scrollable the wheel does
// nothing. Two flags can be set at once (a rename dialog opened over the
// detail view, say), so "is m.detail set?" is not the question -- "does
// m.detail own the keyboard?" is, and answering it any other way would let
// the wheel scroll an overlay the arrows cannot reach.
func (m Model) wheelScrollableOverlay() scrollableOverlayKind {
	// Every overlay that intercepts keys AHEAD of the three scrollable
	// ones; none of them scrolls, so the wheel stays the no-op the
	// blanket action guard already made it.
	if m.keysInterceptedAheadOfScrollables() {
		return overlayScrollNone
	}
	switch {
	case m.help:
		return overlayScrollHelp
	case m.renaming:
		// Rename sits between help and detail in the key dispatch, and
		// framedDialog gives it no viewport to scroll.
		return overlayScrollNone
	case m.movingGroup:
		// The group-move picker sits between help and detail in the key
		// dispatch (mirroring m.renaming exactly), and framedDialog gives
		// it no viewport to scroll either.
		return overlayScrollNone
	case m.detail:
		return overlayScrollDetail
	case m.eventLogOpen:
		return overlayScrollEventLog
	}
	// m.filtering falls through to here: it is dispatched after the three
	// above and renders no scrollable viewport either.
	return overlayScrollNone
}

// keysInterceptedAheadOfScrollables reports whether any overlay that Update's
// KeyMsg dispatch serves AHEAD of help, rename, group-move, detail and event
// log is open. None of them scrolls, so wheelScrollableOverlay answers
// overlayScrollNone for all of them.
func (m Model) keysInterceptedAheadOfScrollables() bool {
	return m.interactive || m.creating || m.profileSwitching || m.pinning || m.envEditing ||
		m.restartChoosing || m.confirmOrSettingsOverlayOpen()
}

// confirmOrSettingsOverlayOpen is the second half of
// keysInterceptedAheadOfScrollables: the confirm, settings, theme-picker and
// launch-input dialogs.
func (m Model) confirmOrSettingsOverlayOpen() bool {
	return m.deleteConfirming || m.archiveConfirming || m.updateConfirming ||
		m.settingsOpen || m.settingsDiscardConfirm || m.themePicking || m.launchInputsEditing || m.lostAsk != nil
}

// scrollWheelOverlay applies one wheel notch (dir<0 up, dir>0 down) to
// whichever scrollable overlay owns the keyboard, and reports whether it
// scrolled anything at all (R73, issue #7). It is the wheel's single point
// of agreement with up/down/j/k: the same dialogScrollByLines step over the
// same body each key handler passes, so the wheel can never drift into a
// second, page-sized scroller.
//
// A false return means "no scrollable overlay owns the keyboard here" --
// either no overlay is open at all, or the open one is one of the twelve
// unscrollable ones -- and leaves the caller's own mouse handling (tui.go's
// fifteen-flag action guard, then handleMouse) to deal with the event
// exactly as it did before R73.
func (m Model) scrollWheelOverlay(dir int) (Model, bool) {
	switch m.wheelScrollableOverlay() {
	case overlayScrollHelp:
		m.helpScroll = m.dialogScrollByLines(m.helpScroll, m.helpBody(), dir)
	case overlayScrollDetail:
		m.detailScroll = m.dialogScrollByLines(m.detailScroll, m.detailBody(), dir)
	case overlayScrollEventLog:
		m.eventLogScroll = m.dialogScrollByLines(m.eventLogScroll, m.eventLogBody(), dir)
	default:
		return m, false
	}
	return m, true
}

// framedDialogScrollable is framedDialog's height-bounded counterpart
// (task 078, requirement 39 residual): the `?` help overlay, `E` event
// log and `i` detail view are the only widgets on screen while open (no
// footer, no sidebar underneath), so unlike most other §11.4 dialogs --
// bounded by their own field count -- their content can grow far past the
// frame budget (helpText alone wraps to 379 lines at 80x24, re-measured in
// task 014 after R73's added help lines; 273 before task 007's own
// additions). "Most", not "every": task 014's own framedDialog height
// probe found the `e` env editor (from 16 resolved keys up), the `n` create
// dialog (29 lines even untouched) and a bulk `dd` confirm over ~13+ marks
// already overflow 24 rows through the unbounded framedDialog path, with no
// way to reach what hangs off the bottom -- recorded as a finding
// (docs/reports/phase3f-findings.md), deliberately not fixed here. Rather than
// truncate (SPEC requirement 39: pagination/scrolling, never silently
// dropped content), the body is clipped to a scrollable window: scroll
// (clamped here against the body's own dialogMaxScroll, so a caller need
// not pre-clamp) selects which wrapped line is topmost. Below the frame
// budget its output is byte-for-byte what framedDialog would have
// produced -- clipping only ever engages once content actually overflows.
func (m Model) framedDialogScrollable(body string, scroll int) string {
	return m.scrollableDialog(body, scroll, m.canvasContentLine)
}

// framedFormDialogScrollable is framedDialogScrollable for a form drawn in the
// §11.4 field style: its interior is painted `surface`.
func (m Model) framedFormDialogScrollable(body string, scroll int) string {
	return m.scrollableDialog(body, scroll, m.formContentLine)
}

// scrollableDialog boxes the visible window of body, drawing each content line
// with content.
func (m Model) scrollableDialog(body string, scroll int, content func(int, string) string) string {
	lines := m.wrapDialogLines(body)
	budget := m.dialogContentBudget()
	// R180: a field-copy note is always drawn inside the visible window (never
	// scrolled out of view below an overflowing body), so it takes its rows
	// from the budget the body is clipped to.
	note := m.fieldCopyNoteBodyLines()
	if len(note) > 0 && len(lines)+len(note) > budget {
		budget -= len(note)
		if budget < 1 {
			budget = 1
		}
	}
	visible := lines
	if len(lines) > budget {
		overflow := len(lines) - budget
		if scroll < 0 {
			scroll = 0
		}
		if scroll > overflow {
			scroll = overflow
		}
		visible = lines[scroll : scroll+budget]
	}
	visible = append(append([]string(nil), visible...), note...)
	return m.dialogBox(visible, content)
}

// fitLines pads or truncates lines to exactly n entries so every panel's
// content area is filled to its full height regardless of how much real
// content there is. Generic (task 322/R58c) so settingsListLine -- text
// paired with its own row background token -- pads out with the same
// zero-value-is-safe rule as a plain string (an empty settingsListLine has
// bg == "", i.e. no background, exactly like an empty string row).
func fitLines[T any](lines []T, n int) []T {
	if n < 0 {
		n = 0
	}
	if len(lines) >= n {
		return lines[:n]
	}
	out := make([]T, n)
	copy(out, lines)
	return out
}
