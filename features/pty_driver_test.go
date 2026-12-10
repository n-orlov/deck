package features

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/vt"
	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// ScreenDriver drives a released deck binary through a real PTY.  It is kept
// in the feature-test package so feature steps can share it without granting
// the product any test-only surface.
type ScreenDriver struct {
	// scrub, when set (the scenario harness sets it to withhold the
	// synthetic prompts it minted), rewrites every failure message this
	// driver builds from the screen or the raw stream, so a diagnostic never
	// quotes a prompt the pane rendered.
	scrub func(string) string
	// paneText, when the scenario harness tracks this driver, is its
	// ledger: every frame and raw stream read is recorded there once the
	// scenario's panes carry conversation text, and from then on this
	// driver's own failures quote neither (diagFrame, diagRaw).
	paneText *paneTextLedger
	terminal *os.File
	cmd      *exec.Cmd
	screen   vt.Terminal
	// budget is a shadow capture of the exact same byte stream as screen,
	// but sized frameBudgetMargin columns and rows beyond the real terminal
	// so a client's own overflow (requirement 6/37: more rows or wider
	// lines than its terminal advertises) lands intact on cells past the
	// real budget rather than being autoscrolled off the top or
	// autowrapped onto the next row the way the real, correctly sized
	// screen emulator would -- see FrameFitsBudget.
	budget vt.Terminal

	mu          sync.Mutex
	raw         bytes.Buffer
	updated     chan struct{}
	done        chan struct{}
	readDone    chan struct{}
	exitErr     error // guarded by mu; done is closed after it is assigned
	oscAnswered bool  // guarded by mu
	cprAnswered bool  // guarded by mu
	// snapshots holds named frame captures for steps that assert a mouse
	// gesture changed nothing (requirement 2). Guarded by mu.
	snapshots map[string]string
	// sent is a diagnostic-only (task 014) record of every Send call, so a
	// hang's error message can show the exact input timeline leading up to
	// it. Guarded by mu.
	sent []sentRecord
	// tallestRows is the largest row count this client's terminal has EVER
	// had, counting the size it was started at and every Resize since.
	// Guarded by mu.
	//
	// It exists so a scenario can assert a client was never tall enough for
	// a size-gated behaviour to have been licensed at all (task 028: see
	// clientWasNeverTallerThan and preview.feature's
	// @steer-018-preview-fit-on-navigation scenario), which the current
	// geometry alone cannot show -- a client shrunk a moment ago reads the
	// same as one born small, and the whole difference between them is
	// whether deck had a frame above the floor to act on.
	tallestRows int
}

// sentRecord is one entry in ScreenDriver.sent.
type sentRecord struct {
	at    time.Time
	bytes string
}

// frameBudgetMargin is how far beyond the real terminal's own column/row
// count ScreenDriver's shadow budget emulator is sized, so that content a
// buggy render pushes past the real budget still lands on a real, readable
// cell instead of triggering the shadow's own autoscroll/autowrap.
const frameBudgetMargin = 200

const (
	terminalColumns uint16 = 100
	terminalRows    uint16 = 30
)

// StartScreenDriver starts binary with the harness's default terminal
// geometry (100x30). It answers Bubble Tea's OSC 11 and CPR probes as soon as
// they are observed; a PTY alone is only a byte transport and otherwise
// leaves Bubble Tea waiting for frame 1. See StartScreenDriverWithSize for a
// scenario that needs a different starting geometry or a mid-scenario resize
// (requirement 1).
func StartScreenDriver(ctx context.Context, binary string, env []string) (*ScreenDriver, error) {
	return StartScreenDriverWithSize(ctx, binary, env, terminalColumns, terminalRows)
}

// killPrivateTmuxServerOnSocket is ScenarioHarness.KillTMuxServer's own
// tolerant-of-already-gone logic (lifecycle_test.go), lifted for the
// handful of plain *testing.T tests in this package that drive a real
// ScreenDriver directly (no ScenarioHarness) against a FIXED,
// test-named DECK_TMUX_SOCKET and submit a real shell session create: a
// private tmux SERVER is a background daemon independent of the deck
// client process driver.Stop() tears down, so without this, the session
// it created survives the test, and a later run reusing the same fixed
// socket+session name (ci/run.sh's own -count>1 stress runs, task 026's
// 20x proof included) fails with tmux's own "duplicate session" error --
// a test-hygiene gap, not a race on anything deck itself does. Tests that
// never submit a create modal (never leave a tmux session live) do not
// need this.
func killPrivateTmuxServerOnSocket(socket string) error {
	cmd := exec.Command("tmux", "-L", socket, "kill-server")
	output, err := cmd.CombinedOutput()
	if err != nil && !strings.Contains(string(output), "no server running") && !strings.Contains(string(output), "No such file") {
		return fmt.Errorf("kill private tmux server %q: %w: %s", socket, err, strings.TrimSpace(string(output)))
	}
	return nil
}

// StartScreenDriverWithSize is StartScreenDriver with an explicit initial PTY
// and emulator geometry.
func StartScreenDriverWithSize(ctx context.Context, binary string, env []string, cols, rows uint16) (*ScreenDriver, error) {
	return startScreenDriver(ctx, binary, env, "", nil, cols, rows)
}

// StartScreenDriverInDir is StartScreenDriverWithSize with an explicit
// process working directory, so a scenario can pin exactly which directory
// deck itself was started in (task 008, SPEC §11.7's no-history cwd
// prefill) rather than inheriting whatever directory happens to be the test
// binary's own cwd.
func StartScreenDriverInDir(ctx context.Context, binary string, env []string, dir string, cols, rows uint16) (*ScreenDriver, error) {
	return startScreenDriver(ctx, binary, env, dir, nil, cols, rows)
}

// StartScreenDriverWithArgs is StartScreenDriverWithSize with explicit
// argv (task 011, R153): a scenario exercising SPEC §3.4's profile
// selection needs the deck binary started with a positional profile
// argument, which every other ScreenDriver starter omits.
func StartScreenDriverWithArgs(ctx context.Context, binary string, env []string, args []string, cols, rows uint16) (*ScreenDriver, error) {
	return startScreenDriver(ctx, binary, env, "", args, cols, rows)
}

func startScreenDriver(ctx context.Context, binary string, env []string, dir string, args []string, cols, rows uint16) (*ScreenDriver, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = dir
	// A launched deck checks for a newer release by default, which reaches the
	// public release endpoint. No scenario is about that, so the check is off
	// unless the caller's env says otherwise (a later entry wins).
	//
	// [ui] attach_on_new (GH #52) is likewise on by default and carries a
	// create into the interactive preview once the new pane is live. A test
	// that creates a session and then presses a list key races that entry:
	// on a loaded host the entry lands first and the key is typed into the
	// pane instead (TestMouseReportingReenabledAfterAttachDetachCycle's `a`
	// became the shell's "aecho"). Tests are written against the list, so it
	// is off too; the scenarios about it turn it back on the same way.
	cmd.Env = append(append(os.Environ(), "DECK_UPDATE_CHECK=0", "DECK_ATTACH_ON_NEW=0"), env...)
	cmd.Env = append(cmd.Env, "TERM=xterm-256color", fmt.Sprintf("COLUMNS=%d", cols), fmt.Sprintf("LINES=%d", rows))
	terminal, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: rows, Cols: cols})
	if err != nil {
		return nil, fmt.Errorf("start %s in pty: %w", binary, err)
	}
	d := &ScreenDriver{
		terminal: terminal,
		cmd:      cmd,
		screen:   vt.NewEmulator(int(cols), int(rows)),
		budget:   vt.NewEmulator(int(cols)+frameBudgetMargin, int(rows)+frameBudgetMargin),
		updated:  make(chan struct{}, 1),
		done:     make(chan struct{}),
		readDone: make(chan struct{}),

		tallestRows: int(rows),
	}
	go d.read()
	go d.drainScreenInput()
	go d.drainBudgetInput()
	go func() {
		err := cmd.Wait()
		d.mu.Lock()
		d.exitErr = err
		d.mu.Unlock()
		close(d.done)
	}()
	return d, nil
}

// Resize changes the PTY's real kernel geometry via TIOCSWINSZ (creack/pty's
// Setsize), which is what makes the kernel deliver SIGWINCH to deck's
// foreground process group on its own -- ScreenDriver never raises the
// signal itself, matching how a real terminal emulator resize behaves. It
// then resizes the emulator's own grid so a subsequent Frame/GridSize call
// reads the screen at the new geometry rather than one still shaped for the
// old size (requirement 1).
func (d *ScreenDriver) Resize(cols, rows uint16) error {
	if err := pty.Setsize(d.terminal, &pty.Winsize{Rows: rows, Cols: cols}); err != nil {
		return fmt.Errorf("resize pty to %dx%d: %w", cols, rows, err)
	}
	d.mu.Lock()
	d.screen.Resize(int(cols), int(rows))
	d.budget.Resize(int(cols)+frameBudgetMargin, int(rows)+frameBudgetMargin)
	if int(rows) > d.tallestRows {
		d.tallestRows = int(rows)
	}
	d.mu.Unlock()
	select {
	case d.updated <- struct{}{}:
	default:
	}
	return nil
}

// resizeRenderMarker is the escape sequence bubbletea's alt-screen renderer
// (cmd/deck/main.go's tea.WithAltScreen()) writes at the start of every
// full-screen flush -- ansi.CursorHomePosition, unparameterised "\x1b[H" --
// including the flush a WindowSizeMsg triggers. ResizeAndAwaitRender looks
// for it appearing in deck's own output AFTER the resize to prove deck has
// actually completed a render cycle at the new geometry, rather than
// returning the instant the kernel geometry changed and letting whatever
// step runs next race a frame still shaped for the old size (task 202/F3:
// exactly this race let @requirement-48-refuse-preview-below-seven-rows'
// Enter be judged against the pre-resize preview box, so the floor check
// saw the wrong box and deck entered interactive mode squeezed instead of
// refusing).
const resizeRenderMarker = "\x1b[H"

// resizeAwaitTimeout bounds ResizeAndAwaitRender's wait for that render.
// 5s matches this package's other checkpoints (see e.g.
// features/assertions_test.go, features/interactive_geometry_test.go) --
// generous for a local re-render that normally completes in well under a
// second, never a bare sleep.
const resizeAwaitTimeout = 5 * time.Second

// ResizeAndAwaitRender is Resize, plus a bounded poll on the driver's own
// raw output for resizeRenderMarker appearing after the resize, so the call
// does not return until deck has observably re-rendered AT LEAST ONCE after
// the resize call. Other Resize callers (features/sigwinch_count_test.go,
// features/fake_agent_size_test.go) are unaffected: their very next step
// does not act on content whose settledness depends on the resize having
// landed. features/golden_frame_test.go was ALSO believed unaffected here,
// but task 210 (steer 019 §2) proved that wrong -- it now calls
// ResizeAndAwaitRender too, but that alone did NOT fully close its race:
// on a screen with its own periodic ticks (previewTick/reconcileTick),
// resizeRenderMarker only proves SOME full-screen repaint happened after
// the resize call in wall-clock time, not that THAT repaint is the one
// that actually processed the resulting WindowSizeMsg -- an unrelated
// tick-driven repaint that lands first, still using the pre-resize
// geometry, satisfies the wait just as well. golden_frame_test.go's fix
// layers a second, content-specific WaitForFrameGone check on top for
// this reason; any new Resize call whose next step reads content shaped
// by the new size should default to at least ResizeAndAwaitRender, and
// add a content-specific gate too if the screen it targets also ticks.
//
// A resize to the geometry the terminal already has changes nothing: the
// kernel delivers SIGWINCH only when TIOCSWINSZ changes the size, so deck is
// never told, has no render to owe, and waiting for the marker would only
// succeed if an unrelated repaint happened to land inside the wait (a
// scenario that sets the same size twice, such as the create-into-group step
// run once per session, timed out on a quiet screen). Such a call applies the
// resize and returns, since the screen is already shaped for that size.
func (d *ScreenDriver) ResizeAndAwaitRender(ctx context.Context, cols, rows uint16) error {
	d.mu.Lock()
	markLen := d.raw.Len()
	unchanged := d.screen.Width() == int(cols) && d.screen.Height() == int(rows)
	d.mu.Unlock()

	if err := d.Resize(cols, rows); err != nil {
		return err
	}
	if unchanged {
		return nil
	}

	waitCtx, cancel := context.WithTimeout(ctx, resizeAwaitTimeout)
	defer cancel()
	for {
		d.mu.Lock()
		rendered := strings.Contains(d.raw.String()[markLen:], resizeRenderMarker)
		d.mu.Unlock()
		if rendered {
			return nil
		}
		select {
		case <-d.done:
			return d.errorf("deck exited before re-rendering after resize to %dx%d: %w\nframe:\n%s\nraw: %q", cols, rows, d.processError(), d.diagFrame(false), d.diagRaw())
		case <-d.updated:
		case <-waitCtx.Done():
			return d.errorf("timed out waiting for deck to re-render after resize to %dx%d: %w\nframe:\n%s\nraw: %q", cols, rows, waitCtx.Err(), d.diagFrame(false), d.diagRaw())
		}
	}
}

// TallestRows returns the largest row count this client's terminal has ever
// had (its start size, or the tallest Resize since). See the field's own
// comment for why a scenario needs the history rather than the current size.
func (d *ScreenDriver) TallestRows() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.tallestRows
}

// GridSize returns the emulator's current column and row count, letting a
// step prove a resize actually changed the grid a frame is read from rather
// than merely that the resize step ran without error.
func (d *ScreenDriver) GridSize() (cols, rows int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.screen.Width(), d.screen.Height()
}

// CellAt returns the single grid cell at (x, y) directly from the emulator,
// bypassing Frame's NormalizeFrame trim. A border character that a colour-
// width miscount pushed left of the row's real last column would have its
// old position back-filled with blank cells by the emulator; NormalizeFrame
// then trims those trailing blanks, shortening the row and making it look
// like a shorter, non-panel line rather than a shorn border -- exactly the
// blind spot a byte-width bug like the review's escape-sequence miscount
// would hide behind. Reading the fixed column directly has no such blind
// spot.
//
// The returned cell is a copy taken while d.mu is held, never a pointer into
// the live grid: ScreenDriver.read keeps writing PTY chunks into the same
// emulator from its own goroutine, so a caller reading Content or Style off
// a live-grid pointer after the lock is released races that write (nightly
// -race run 36234392586, TestScreenDriverGridReadersAreRaceFreeAgainstRead).
func (d *ScreenDriver) CellAt(x, y int) *uv.Cell {
	d.mu.Lock()
	defer d.mu.Unlock()
	return cellCopy(d.screen, x, y)
}

// cellCopy returns a copy of terminal's cell at (x, y), or nil when there is
// none. Callers hold d.mu.
func cellCopy(terminal vt.Terminal, x, y int) *uv.Cell {
	cell := terminal.CellAt(x, y)
	if cell == nil {
		return nil
	}
	return cell.Clone()
}

// FindText scans the emulator grid, cell by cell, for the first run whose
// concatenated Content equals text, and returns its row and starting
// column. Unlike a plain substring search over Frame's rendered string, this
// reads the same real grid cells CellAt does, so the returned position is
// exactly where a per-cell attribute assertion should look.
func (d *ScreenDriver) FindText(text string) (row, col int, err error) {
	runes := []rune(text)
	if len(runes) == 0 {
		return 0, 0, fmt.Errorf("cannot search for empty text")
	}
	// One lock for the whole scan: the grid it reads is then a single
	// consistent frame, and no cell is read while ScreenDriver.read writes it.
	d.mu.Lock()
	row, col, found := findTextLocked(d.screen, runes)
	d.mu.Unlock()
	if found {
		return row, col, nil
	}
	return 0, 0, d.errorf("text %q not found in frame:\n%s", text, d.diagFrame(false))
}

// findTextLocked is FindText's grid scan; the caller holds d.mu.
func findTextLocked(terminal vt.Terminal, runes []rune) (row, col int, found bool) {
	cols, rows := terminal.Width(), terminal.Height()
	for y := 0; y < rows; y++ {
		for x := 0; x+len(runes) <= cols; x++ {
			match := true
			for i, r := range runes {
				cell := terminal.CellAt(x+i, y)
				if cell == nil || cell.Content != string(r) {
					match = false
					break
				}
			}
			if match {
				return y, x, true
			}
		}
	}
	return 0, 0, false
}

// drainScreenInput discards synthetic terminal-query responses the emulator
// queues on its own input pipe (for example, answering its own OSC 11
// background-colour query). Nothing needs to consume them, but leaving the
// pipe unread would block the emulator's Write call forever the first time a
// query fires, since io.Pipe writes are synchronous.
func (d *ScreenDriver) drainScreenInput() {
	buf := make([]byte, 256)
	for {
		if _, err := d.screen.Read(buf); err != nil {
			return
		}
	}
}

// drainBudgetInput is drainScreenInput's counterpart for the shadow budget
// emulator, which answers the same synthetic terminal queries on its own
// input pipe and would block d.budget.Write forever without a reader.
func (d *ScreenDriver) drainBudgetInput() {
	buf := make([]byte, 256)
	for {
		if _, err := d.budget.Read(buf); err != nil {
			return
		}
	}
}

// FrameFitsBudget reads the shadow budget emulator -- fed the identical byte
// stream as the real, correctly sized screen emulator, but never resized to
// match it -- and reports an error naming the offending line/extent when the
// client rendered more than rows content lines or a line wider than cols.
// Reading the oversized shadow rather than the real screen matters: the real
// emulator is exactly the size the client's own terminal advertises, so an
// overflowing frame autoscrolls or autowraps within it, and the excess is
// gone by the time anything reads the grid -- exactly the blind spot that
// let requirement 37 through undetected. The shadow has nowhere near its own
// edge to scroll or wrap into, so the overflow survives intact.
//
// The scan runs with d.mu held throughout, since ScreenDriver.read writes
// every chunk into the budget emulator from its own goroutine.
func (d *ScreenDriver) FrameFitsBudget(cols, rows int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return frameFitsBudget(d.budget, cols, rows)
}

// ptyReadable reports whether the terminal's underlying fd already has at
// least one more byte queued, via a zero-timeout poll(2) -- not
// SetReadDeadline, which this PTY does not honour (confirmed empirically:
// a deadline set well before the next byte arrives still blocks for the
// full wait, not the deadline), and not a temporary O_NONBLOCK toggle on
// the fd either, since that is a property of the shared open file
// description and would race Send's own concurrent Write on the same fd
// (a write landing while NONBLOCK is set could legitimately short-write or
// EAGAIN and silently lose input bytes). poll() with a 0 timeout changes
// no fd state at all, so it is safe to call from this read loop with no
// coordination against Send whatsoever.
func ptyReadable(f *os.File) bool {
	fd := f.Fd()
	if fd > math.MaxInt32 {
		return false // not a descriptor poll(2) can name
	}
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for {
		n, err := unix.Poll(fds, 0)
		if err == unix.EINTR {
			continue
		}
		if err != nil || n <= 0 {
			return false
		}
		return fds[0].Revents&unix.POLLIN != 0
	}
}

// drainPTYChunk folds every byte that is ALREADY queued and ready --
// per ready(), a zero-timeout readiness check that changes no fd state --
// into first (the n>0 result of whatever Read() call the caller already
// made), calling read() again for each one, until ready() reports none
// left or read() itself stops returning n>0. It is read()'s own merge
// step pulled out as a pure function (no d.mu, no d.terminal, no PTY)
// specifically so a test can drive it with a scripted ready()/read() pair
// and assert the merge invariant deterministically -- a real PTY's two
// Read() calls for one over-sized write land close enough together that
// an external observer's channel receive almost always finds BOTH already
// applied by the time it is scheduled (confirmed empirically: a 5000-byte
// single Write, read via a 4096-byte buffer, already showed the full
// payload at the very first d.updated signal in every trial -- the real
// race this fixes needs many more, much smaller reads, or genuine system
// contention, i.e. exactly ci/stability.sh's parallel load, to land a
// scheduler preemption inside the gap; it is not safely reproducible by
// timing alone in a unit test). Returns every byte folded in this chunk,
// plus the first non-nil error seen, exactly matching read()'s own
// pre-extraction behaviour.
func drainPTYChunk(buf []byte, firstN int, firstErr error, ready func() bool, read func([]byte) (int, error)) (chunk []byte, err error) {
	chunk = append([]byte(nil), buf[:firstN]...)
	err = firstErr
	for err == nil && ready() {
		var more int
		more, err = read(buf)
		if more > 0 {
			chunk = append(chunk, buf[:more]...)
		}
		if more <= 0 {
			break
		}
	}
	return chunk, err
}

func (d *ScreenDriver) read() {
	defer close(d.readDone)
	buf := make([]byte, 4096)
	for {
		n, err := d.terminal.Read(buf)
		if n > 0 {
			// A single logical PTY write -- most importantly, one
			// standardRenderer.flush() call repainting a full alt-screen
			// frame (cmd/deck/main.go's tea.WithAltScreen()) -- can exceed
			// this Read's own 4096-byte buffer and so arrive as more than
			// one Read() call's worth of bytes. Applying/signalling each
			// piece separately would let a waiter (Frame/WaitForFrame*,
			// including the one-shot checks fed by WaitForFrameFunc
			// predicates like waitForSettledSessionRow) observe the screen
			// mid-flush -- e.g. a new, SHORTER frame's top already painted
			// but the ansi.EraseScreenBelow that erases the previous,
			// taller frame's tail still unread -- a torn frame bubbletea
			// never asked the terminal to show, and never settles into
			// (confirmed: features/themes.feature:96's "text \"attach\"
			// has foreground token \"hint\"" step read exactly this shape
			// of torn frame -- a session-list top over a stale create-
			// dialog tail -- under ci/stability.sh's heavier parallel load,
			// and shrinking this buffer to 32 bytes reproduced the same
			// failure solo, deterministically, with no load needed).
			// drainPTYChunk folds in every byte ptyReadable's zero-timeout
			// poll already finds queued before this chunk is ever applied
			// or signalled, so a whole flush -- however many Read() calls
			// it would otherwise take -- becomes one atomic update.
			var chunk []byte
			chunk, err = drainPTYChunk(buf, n, err, func() bool { return ptyReadable(d.terminal) }, d.terminal.Read)
			d.mu.Lock()
			_, _ = d.raw.Write(chunk)
			_, _ = d.screen.Write(chunk)
			_, _ = d.budget.Write(chunk)
			// Answer each probe once. Looking through the complete accumulated
			// stream would re-answer forever, and the PTY echo would eventually
			// feed CPR replies back as user input.
			answerOSC := !d.oscAnswered && bytes.Contains(chunk, []byte("\x1b]11;?"))
			answerCPR := !d.cprAnswered && bytes.Contains(chunk, []byte("\x1b[6n"))
			d.oscAnswered = d.oscAnswered || answerOSC
			d.cprAnswered = d.cprAnswered || answerCPR
			d.mu.Unlock()

			// Bubble Tea asks these before its first render. The replies use the
			// conventional black background and home cursor position.
			if answerOSC {
				_, _ = d.terminal.Write([]byte("\x1b]11;rgb:0000/0000/0000\x1b\\"))
			}
			if answerCPR {
				_, _ = d.terminal.Write([]byte("\x1b[1;1R"))
			}
			select {
			case d.updated <- struct{}{}:
			default:
			}
		}
		if err != nil {
			return
		}
	}
}

// Send writes raw terminal input, rather than interpreting keys through a test
// framework. This is the same byte stream an interactive user produces.
func (d *ScreenDriver) Send(keys string) error {
	d.mu.Lock()
	d.sent = append(d.sent, sentRecord{at: time.Now(), bytes: keys})
	d.mu.Unlock()
	_, err := d.terminal.Write([]byte(keys))
	return err
}

// sentLog renders every Send call this driver made, in order, with the
// elapsed time since the previous one -- diagnostic-only (task 014), so a
// hang's error can show exactly what input reached (or, per the write's own
// return value, definitely reached the kernel's PTY buffer for) the client
// immediately before it stopped responding.
func (d *ScreenDriver) sentLog() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var b strings.Builder
	var prev time.Time
	for i, r := range d.sent {
		if i == 0 {
			fmt.Fprintf(&b, "  [%s] +0 %q\n", r.at.Format("15:04:05.000"), r.bytes)
		} else {
			fmt.Fprintf(&b, "  [%s] +%s %q\n", r.at.Format("15:04:05.000"), r.at.Sub(prev), r.bytes)
		}
		prev = r.at
	}
	return b.String()
}

// Frame returns cell-grid text, not the terminal's escape stream.
func (d *ScreenDriver) Frame(clockFrozen bool) string {
	d.mu.Lock()
	if d.screen == nil {
		d.mu.Unlock()
		return ""
	}
	frame := d.screen.String()
	d.mu.Unlock()
	normalized := NormalizeFrame(frame, clockFrozen)
	d.paneText.record(normalized)
	return normalized
}

func (d *ScreenDriver) Raw() string {
	d.mu.Lock()
	raw := d.raw.String()
	d.mu.Unlock()
	d.paneText.record(raw)
	return raw
}

// diagFrame is the frame a failure message quotes: the frame itself, or, in
// a scenario whose panes carry conversation text (the deck preview renders
// the pane), its size only.
func (d *ScreenDriver) diagFrame(clockFrozen bool) string {
	frame := d.Frame(clockFrozen)
	if d.paneText.isPrivate() {
		return withheldScreen("frame", frame)
	}
	return frame
}

// diagRaw is diagFrame for the raw PTY stream.
func (d *ScreenDriver) diagRaw() string {
	raw := d.Raw()
	if d.paneText.isPrivate() {
		return withheldScreen("raw stream", raw)
	}
	return raw
}

// diagSent is diagFrame for the input timeline, whose keys a pane may echo.
func (d *ScreenDriver) diagSent() string {
	sent := d.sentLog()
	if d.paneText.isPrivate() {
		return withheldScreen("input timeline", sent) + "\n"
	}
	return sent
}

// FrameAndRawLen returns the current frame and the number of raw bytes
// accumulated so far, both read inside the SAME critical section -- unlike
// calling Frame and Raw back to back, which samples each under its own,
// separate lock acquisition and can therefore observe them at two
// different moments in d.read's stream.
//
// This matters because d.read's own critical section always writes a
// chunk to d.raw and to d.screen together (see d.read above), so a caller
// that locks once for both reads can never see a byte count that already
// reflects a chunk whose corresponding screen content it has not also
// seen -- the exact TOCTOU inventory mechanism M3 named in
// waitForFixtureFullyRendered (features/fake_agent_size_test.go, task
// 007): sampling Frame, then separately Raw, let a chunk land in between,
// so Raw's byte count could already count bytes whose render Frame's
// earlier, now-stale sample never saw.
func (d *ScreenDriver) FrameAndRawLen(clockFrozen bool) (string, int) {
	d.mu.Lock()
	rawLen := d.raw.Len()
	if d.screen == nil {
		d.mu.Unlock()
		return "", rawLen
	}
	frame := d.screen.String()
	d.mu.Unlock()
	normalized := NormalizeFrame(frame, clockFrozen)
	d.paneText.record(normalized)
	return normalized, rawLen
}

func (d *ScreenDriver) processError() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.exitErr
}

// defaultWaitDeadline bounds a WaitForFrame/WaitForFrameGone call whose
// caller passed a deadline-free ctx (task 205). Most call sites hand these
// two methods the bare scenario ctx from godog's sc.Before, which carries
// no deadline of its own -- registerScenarioLifecycle never wraps it, and
// TestFeatures's own -timeout is the suite-wide 10m default, not a per-step
// bound. Before this, a step whose expected text never arrived (or never
// left) blocked until that hard 10m kill: run-2/run-5 of
// docs/reports/phase3d-i20-stability-logs died exactly this way, goroutine
// 259 blocked forever in clientExitsCopyModeOnAttachedPane's
// WaitForFrameGone. This constant only ever applies when the caller's ctx
// has no deadline; every existing context.WithTimeout(ctx, ...) checkpoint
// in features/*.go (2s/3s/5s/20s/resizeAwaitTimeout) already carries its
// own deadline and reaches withDefaultWaitDeadline's ok-branch unchanged --
// no existing bound is widened or narrowed by this constant.
//
// A var, not a const, purely so
// TestWaitForFrameAppliesADefaultDeadlineWhenTheCallersContextHasNone can
// shrink it for the duration of that one test instead of that test itself
// having to block for the real production value.
var defaultWaitDeadline = 45 * time.Second

// withDefaultWaitDeadline returns ctx unchanged (with a no-op cancel) if it
// already carries a deadline, otherwise a child bounded by
// defaultWaitDeadline. Call sites that already impose their own bound (via
// context.WithTimeout) are therefore untouched by this function.
func withDefaultWaitDeadline(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, defaultWaitDeadline)
}

// WaitForFrame polls the emulator grid and includes raw and normalised screen
// diagnostics if deck exits or times out.
func (d *ScreenDriver) WaitForFrame(ctx context.Context, clockFrozen bool, want string) error {
	ctx, cancel := withDefaultWaitDeadline(ctx)
	defer cancel()
	for {
		if frame := d.Frame(clockFrozen); strings.Contains(frame, want) {
			return nil
		}
		select {
		case <-d.done:
			return d.errorf("deck exited before frame %q: %w\nframe:\n%s\nraw: %q", want, d.processError(), d.diagFrame(clockFrozen), d.diagRaw())
		case <-d.updated:
		case <-ctx.Done():
			return d.errorf("timed out waiting for frame %q: %w\nframe:\n%s\nraw: %q", want, ctx.Err(), d.diagFrame(clockFrozen), d.diagRaw())
		}
	}
}

// WaitForFrameFunc is WaitForFrame generalised to an arbitrary predicate
// over the current frame, polling the same d.updated-channel idiom (task
// 403/mouse.feature's R54 no-op scenario): a caller that needs to assert
// something about a DERIVED view of the frame -- e.g. previewTopBorderText's
// own slice of it -- rather than a plain substring of the whole grid can't
// express that as WaitForFrame's want string, and reading the frame exactly
// once races the render the same way a fixed sleep does. Returns the last
// frame observed either way, so a timeout error can still show it.
func (d *ScreenDriver) WaitForFrameFunc(ctx context.Context, clockFrozen bool, pred func(frame string) bool) (frame string, err error) {
	ctx, cancel := withDefaultWaitDeadline(ctx)
	defer cancel()
	for {
		frame = d.Frame(clockFrozen)
		if pred(frame) {
			return frame, nil
		}
		select {
		case <-d.done:
			return frame, d.errorf("deck exited before frame predicate matched: %w\nraw: %q", d.processError(), d.diagRaw())
		case <-d.updated:
		case <-ctx.Done():
			return frame, fmt.Errorf("timed out waiting for frame predicate: %w", ctx.Err())
		}
	}
}

// WaitForFrameGone is WaitForFrame's negation: it waits until a substring
// that IS currently on screen has left it, polling the same d.updated
// signal WaitForFrame does rather than sleeping a fixed guess. Task 105
// uses it to prove a transient note (the pending-delete indicator) is
// really cleared by the next render, not merely "probably gone by the time
// we happened to look".
func (d *ScreenDriver) WaitForFrameGone(ctx context.Context, clockFrozen bool, unwanted string) error {
	ctx, cancel := withDefaultWaitDeadline(ctx)
	defer cancel()
	for {
		if frame := d.Frame(clockFrozen); !strings.Contains(frame, unwanted) {
			return nil
		}
		select {
		case <-d.done:
			return d.errorf("deck exited while frame still showed %q: %w\nframe:\n%s\nraw: %q", unwanted, d.processError(), d.diagFrame(clockFrozen), d.diagRaw())
		case <-d.updated:
		case <-ctx.Done():
			return d.errorf("timed out waiting for frame to stop showing %q: %w\nframe:\n%s\nraw: %q", unwanted, ctx.Err(), d.diagFrame(clockFrozen), d.diagRaw())
		}
	}
}

// WaitForQuiescence blocks until quietFor has elapsed with no new PTY
// output landing, then returns the frame observed at that point (task 406).
//
// clientCapturesFrameAs used to treat "read the frame once, after a fixed
// sleep" as the baseline for a later "still matches" comparison. That is
// unsound whenever an unrelated, already-in-flight async render can still
// complete after the fixed sleep: the passive preview's fit-on-selection
// (Model.previewFit, internal/tui/tui.go:1269, wired from the previewTick
// case at tui.go:1804) issues a `resize-window` convergence loop
// (tmux.Client.FitWindowToPane, internal/tmux/geometry.go:266) the moment a
// session is newly selected, and that external command's completion is not
// bounded by the harness's own fixed sleep -- under host load it can land
// squarely between the baseline capture and the later compare, producing a
// real frame change (the crop/geometry notice line, internal/tui/panel.go
// :594-624, disappearing once the window catches up to the panel's content
// size) that has nothing to do with the gesture under test. Waiting for a
// quiet window before treating a frame as "the baseline" ensures any
// already-in-flight background render has finished landing first, without
// touching what the later comparison itself checks -- the comparison keeps
// its full discriminating power; only the baseline's own soundness changes.
func (d *ScreenDriver) WaitForQuiescence(ctx context.Context, clockFrozen bool, quietFor time.Duration) (string, error) {
	ctx, cancel := withDefaultWaitDeadline(ctx)
	defer cancel()
	timer := time.NewTimer(quietFor)
	defer timer.Stop()
	frame := d.Frame(clockFrozen)
	for {
		select {
		case <-d.done:
			return frame, d.errorf("deck exited while waiting for a quiet frame: %w\nframe:\n%s\nraw: %q", d.processError(), d.diagFrame(clockFrozen), d.diagRaw())
		case <-d.updated:
			frame = d.Frame(clockFrozen)
			if !timer.Stop() {
				<-timer.C
			}
			timer.Reset(quietFor)
		case <-timer.C:
			return frame, nil
		case <-ctx.Done():
			return frame, d.errorf("timed out waiting for a quiet frame: %w\nframe:\n%s\nraw: %q", ctx.Err(), d.diagFrame(clockFrozen), d.diagRaw())
		}
	}
}

// Stop terminates a hung client and returns a useful transcript diagnostic.
//
// On timeout it signals SIGQUIT before the final SIGKILL: Go's runtime
// default handler for SIGQUIT prints every goroutine's stack to the
// process's own stderr (which is the same PTY d.raw already captures) and
// then exits, so a genuine hang's diagnostic (task 014: what syscall/state
// the process was blocked in) survives in the returned error instead of
// being thrown away by an unconditional SIGKILL.
//
// Both paths wait (briefly, bounded) on d.readDone before closing
// d.terminal: that channel is closed by read()'s own defer the moment its
// loop actually returns, and closing the pty master out from under a
// still-in-flight d.terminal.Read()/ptyReadable() poll(2) call in that
// goroutine is a real, race-detector-visible hazard (os.File.Fd() and
// os.File.Close() racing on the same *os.File, confirmed under `go test
// -race -count=20`, task 026: WARNING: DATA RACE between ScreenDriver.
// Stop's os.File.Close and ScreenDriver.read's ptyReadable -> os.File.Fd)
// -- not merely a hypothetical one. The wait is bounded rather than
// unconditional because a real tmux ATTACH (mouse_reenable_after_attach_
// test.go, attach_scroll_test.go) execs a grandchild that could in
// principle still hold the pty slave open after this process itself has
// already exited, so an unbounded wait here risks trading one rare
// failure mode (this data race) for a worse one (Stop itself hanging).
func (d *ScreenDriver) Stop(timeout time.Duration) error {
	select {
	case <-d.done:
		d.awaitReadDone()
		if d.terminal != nil {
			_ = d.terminal.Close()
		}
		d.Close()
		return d.processError()
	case <-time.After(timeout):
		if d.cmd.Process != nil {
			_ = d.cmd.Process.Signal(syscall.SIGQUIT)
		}
		select {
		case <-d.done:
		case <-time.After(2 * time.Second):
			if d.cmd.Process != nil {
				_ = d.cmd.Process.Kill()
			}
			select {
			case <-d.done:
			case <-time.After(time.Second):
			}
		}
		d.awaitReadDone()
		if d.terminal != nil {
			_ = d.terminal.Close()
		}
		d.Close()
		return d.errorf("hung deck client killed after %s\nsent (input timeline):\n%sframe:\n%s\nraw (includes a SIGQUIT goroutine dump if the runtime managed to print one before the follow-up SIGKILL): %q", timeout, d.diagSent(), d.diagFrame(false), d.diagRaw())
	}
}

// Close releases the screen and shadow-budget emulators, letting their
// drainScreenInput/drainBudgetInput goroutines return instead of blocking
// forever on a vt.Emulator.Read whose underlying io.Pipe writer side is
// never otherwise closed (task 032: this leak, multiplied across every
// scenario's every client in a features/TestFeatures run, eventually panics
// the whole package with a 10-minute timeout -- see CI run 36205511917,
// panel_background_themes.feature:170 and themes.feature:96). Stop calls
// this after it has already closed d.terminal, on both the clean-exit and
// the killed-after-timeout path, so this is the single place every
// ScreenDriver's two drain goroutines are released.
//
// This deliberately closes each emulator's own InputPipe() (its
// io.PipeWriter) directly rather than calling vt.(*Emulator).Close: that
// method flips an internal `closed` bool with no synchronization of its
// own, which drainScreenInput/drainBudgetInput's already-unguarded
// vt.(*Emulator).Read call (reading the very same field) then races with
// under `go test -race` the instant Close and a still-running drain
// goroutine overlap -- confirmed by running this fix against that race
// detector before settling on InputPipe (see artifacts/032/race-check.log,
// the failing run, vs. race-check-after-fix.log, the passing one, in this
// task's own evidence). io.PipeWriter.Close (unlike Emulator.Close) is
// itself safe for concurrent use with a blocked reader by the stdlib's own
// design: it needs no lock here, touches no field either side's Read ever
// checks, and still unblocks a Read call already in flight with io.EOF.
// Idempotent: closing an *io.PipeWriter more than once is a documented
// no-op (returns nil again), so calling this more than once for the same
// driver (Stop is safe to call twice; some callers do) is harmless.
func (d *ScreenDriver) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	closeInputPipe(d.screen)
	closeInputPipe(d.budget)
}

// awaitReadDone waits, briefly, for read()'s own defer to close d.readDone
// before Stop closes d.terminal out from under it (see Stop's own doc
// comment). 2s mirrors the kill-after-SIGQUIT grace period just above it in
// Stop: generous for a cooperating child's pty slave to actually close, but
// bounded so a wedged grandchild (a real tmux attach) cannot turn this into
// a new hang.
func (d *ScreenDriver) awaitReadDone() {
	select {
	case <-d.readDone:
	case <-time.After(2 * time.Second):
	}
}

// closeInputPipe closes t's own InputPipe() when it implements io.Closer
// (every vt.Terminal implementation feature tests use does, since
// InputPipe returns a *io.PipeWriter), and is a no-op for a nil terminal or
// one whose InputPipe happens not to be closeable.
func closeInputPipe(t vt.Terminal) {
	if t == nil {
		return
	}
	if closer, ok := t.InputPipe().(io.Closer); ok {
		_ = closer.Close()
	}
}

var (
	wallTimestamp = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})\b`)
	relativeTime  = regexp.MustCompile(`\b(?:just now|\d+[mhd] ago)\b`)
)

// NormalizeFrame strips only right-hand cell padding. A frozen clock is part
// of the asserted product contract, so wall timestamps and the TUI's rendered
// relative times are masked only otherwise.
func NormalizeFrame(frame string, clockFrozen bool) string {
	lines := strings.Split(strings.ReplaceAll(frame, "\r\n", "\n"), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t\r")
		if !clockFrozen {
			lines[i] = wallTimestamp.ReplaceAllString(lines[i], "<timestamp>")
			lines[i] = relativeTime.ReplaceAllString(lines[i], "<relative-time>")
		}
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}

func buildDeckBinary(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "deck")
	command := exec.Command("go", "build", "-o", binary, "github.com/n-orlov/deck/cmd/deck")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build released deck binary: %v\n%s", err, output)
	}
	return binary
}

func TestScreenDriverLaunchesDeckAndAnswersTerminalProbes(t *testing.T) {
	binary := buildDeckBinary(t)
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	driver, err := StartScreenDriver(ctx, binary, []string{
		"DECK_HOME=" + home,
		"DECK_TMUX_SOCKET=deck_pty_driver_test",
		"DECK_ASCII=1", "DECK_ANIM=0", "NO_COLOR=1",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := driver.Stop(time.Second); err != nil && !strings.Contains(err.Error(), "hung deck client") {
			t.Logf("deck exit: %v", err)
		}
	}()

	if err := driver.WaitForFrame(ctx, false, "No sessions"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(driver.Raw(), "\x1b[6n") {
		t.Fatalf("terminal did not observe Bubble Tea CPR probe: %q", driver.Raw())
	}
	if err := driver.Send("q"); err != nil {
		t.Fatalf("send q: %v", err)
	}
	if err := driver.Stop(3 * time.Second); err != nil {
		t.Fatalf("deck did not quit cleanly: %v", err)
	}
}

// TestWaitForFrameAppliesADefaultDeadlineWhenTheCallersContextHasNone proves
// task 205's bound actually fires: a bare context.Background() (no
// deadline, exactly what most features/*.go call sites hand WaitForFrame --
// see the comment on defaultWaitDeadline) waiting for text that never
// appears, against a driver whose done channel never closes (no real
// process, so this cannot be mistaken for "deck exited"), returns promptly
// instead of blocking forever. defaultWaitDeadline is shrunk for the
// duration of this one test so it does not itself have to wait out the real
// production bound.
func TestWaitForFrameAppliesADefaultDeadlineWhenTheCallersContextHasNone(t *testing.T) {
	original := defaultWaitDeadline
	defaultWaitDeadline = 200 * time.Millisecond
	defer func() { defaultWaitDeadline = original }()

	d := &ScreenDriver{done: make(chan struct{}), updated: make(chan struct{})}

	start := time.Now()
	err := d.WaitForFrame(context.Background(), false, "text that never appears")
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("WaitForFrame returned nil, want a timeout error")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("WaitForFrame error = %v, want it to wrap context.DeadlineExceeded", err)
	}
	// DEADLINE, not a race-sensitive budget (R164 audit, artifacts/r164/budget-audit.md):
	// this bound only proves context.WithTimeout's own timer fired promptly against a
	// driver whose done/updated channels never close, rather than blocking forever;
	// firing depends on the Go runtime's timer wheel and one select wakeup, not on any
	// CPU-bound work inside WaitForFrame that -race's extra instrumentation could slow
	// down. Measured directly (200ms shrunk deadline, -race build): elapsed overshoots
	// by under 1ms, ~200x inside the 2x (400ms) bound here -- no observed sensitivity to
	// -race at all, so this is left as a plain deadline check rather than wired to
	// racebuild.Enabled.
	if elapsed >= 2*defaultWaitDeadline {
		t.Fatalf("WaitForFrame took %s, want it bounded near defaultWaitDeadline (%s)", elapsed, defaultWaitDeadline)
	}
	if !strings.Contains(err.Error(), "frame:") {
		t.Fatalf("WaitForFrame error missing the frame diagnostic: %v", err)
	}

	// WaitForFrameGone gets the same bound from the same helper; prove it
	// too. Every non-nil frame (and, per Frame's own doc, even a nil-screen
	// driver's "" frame) contains the empty string, so waiting for "" to
	// leave the frame can never legitimately return nil -- only the
	// deadline can stop this call.
	d2 := &ScreenDriver{done: make(chan struct{}), updated: make(chan struct{})}
	start = time.Now()
	err = d2.WaitForFrameGone(context.Background(), false, "")
	elapsed = time.Since(start)
	if err == nil {
		t.Fatal("WaitForFrameGone returned nil, want a timeout error")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("WaitForFrameGone error = %v, want it to wrap context.DeadlineExceeded", err)
	}
	// DEADLINE, not a race-sensitive budget: same reasoning as the WaitForFrame check
	// above (R164 audit) -- WaitForFrameGone shares withDefaultWaitDeadline's timer-based
	// bound and the same measured ~200x slack under -race.
	if elapsed >= 2*defaultWaitDeadline {
		t.Fatalf("WaitForFrameGone took %s, want it bounded near defaultWaitDeadline (%s)", elapsed, defaultWaitDeadline)
	}
}

func TestNormalizeFrame(t *testing.T) {
	tests := []struct {
		name        string
		input       string
		clockFrozen bool
		want        string
	}{
		{
			name:  "unfrozen timestamp and just now",
			input: "at 2026-08-17T19:45:00Z   \ncreated just now   \nplain   \n",
			want:  "at <timestamp>\ncreated <relative-time>\nplain",
		},
		{
			name:  "unfrozen numeric minute age",
			input: "created 12m ago   \n",
			want:  "created <relative-time>",
		},
		{
			name:  "unfrozen numeric hour age",
			input: "created 3h ago   \n",
			want:  "created <relative-time>",
		},
		{
			name:  "unfrozen numeric day age",
			input: "created 27d ago   \n",
			want:  "created <relative-time>",
		},
		{
			name:        "frozen values preserved",
			input:       "at 2026-08-17T19:45:00Z   \ncreated just now\ncreated 12m ago\ncreated 3h ago\ncreated 27d ago   \n",
			clockFrozen: true,
			want:        "at 2026-08-17T19:45:00Z\ncreated just now\ncreated 12m ago\ncreated 3h ago\ncreated 27d ago",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := NormalizeFrame(test.input, test.clockFrozen); got != test.want {
				t.Fatalf("NormalizeFrame() = %q, want %q", got, test.want)
			}
		})
	}
}

var _ io.Writer = vt.NewEmulator(1, 1)

// typedEchoLegacyPace is the fixed pause this package used to put between
// two consecutive writes that must not coalesce into one read of deck's
// input loop. SendAwaitingVisible keeps it as the pause for the cases where
// the echo cannot prove consumption.
const typedEchoLegacyPace = 75 * time.Millisecond

// typedEchoFallback bounds SendAwaitingVisible's wait for the echo. It is
// exactly the legacy pace it replaces, never longer: a step whose text is
// never echoed verbatim (a name truncated by a narrow dialog) waits as long
// as the fixed pause did, and a step whose echo shows returns sooner.
const typedEchoFallback = typedEchoLegacyPace

// SendAwaitingVisible writes keys, then waits until the frame shows visible
// -- text the write typed into the program -- instead of a fixed pause: a
// frame that shows the typed text proves the program has read and handled
// the whole write, so the NEXT write cannot coalesce with its tail, which
// is the only thing the old fixed pause stood in for. The wait ends at the
// first update that shows visible, or after typedEchoFallback -- the old
// pause, unchanged -- (never failing: a text a narrow dialog truncates is
// simply paced as before).
// When visible was already on screen before the write the echo proves
// nothing, so the legacy pause is kept.
func (d *ScreenDriver) SendAwaitingVisible(ctx context.Context, keys, visible string) error {
	return d.SendAwaitingVisibleWithin(ctx, keys, visible, typedEchoFallback, typedEchoLegacyPace)
}

// SendAwaitingVisibleWithin is SendAwaitingVisible with the caller's own
// bound (how long a missing echo is waited for) and floor (the fixed pause
// the call replaces, kept when the echo proves nothing).
func (d *ScreenDriver) SendAwaitingVisibleWithin(ctx context.Context, keys, visible string, bound, floor time.Duration) error {
	already := visible == "" || strings.Contains(d.Frame(false), visible)
	if err := d.Send(keys); err != nil {
		return err
	}
	if already {
		time.Sleep(floor)
		return nil
	}
	waitCtx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	for !strings.Contains(d.Frame(false), visible) {
		select {
		case <-d.updated:
		case <-d.done:
			return nil
		case <-waitCtx.Done():
			return nil
		}
	}
	return nil
}

// SendAwaitingChange writes keys, then waits until the frame differs from
// the one the write started from, for at most bound. It replaces the fixed
// pause that followed each key of a repeated keystroke: a key that changes
// the frame has demonstrably been read and handled, so the next key cannot
// coalesce with it and may go out at once; a key that changes nothing (a
// clamped `<`) is paced for the full bound exactly as before, so the wait
// is never longer than the pause it replaces.
func (d *ScreenDriver) SendAwaitingChange(ctx context.Context, keys string, bound time.Duration) error {
	before := d.Frame(false)
	if err := d.Send(keys); err != nil {
		return err
	}
	waitCtx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	for d.Frame(false) == before {
		select {
		case <-d.updated:
		case <-d.done:
			return nil
		case <-waitCtx.Done():
			return nil
		}
	}
	return nil
}

// errorf is fmt.Errorf with the driver's scrub applied to the message, so the
// screen and raw stream a failure quotes never hold a withheld prompt. The
// wrapped error stays reachable for errors.Is and errors.As.
func (d *ScreenDriver) errorf(format string, args ...any) error {
	err := fmt.Errorf(format, args...)
	if d.scrub == nil {
		return err
	}
	return scrubbedError{message: d.scrub(err.Error()), err: err}
}

// scrubbedError reports a scrubbed message and unwraps to the original error.
type scrubbedError struct {
	message string
	err     error
}

func (e scrubbedError) Error() string { return e.message }
func (e scrubbedError) Unwrap() error { return e.err }
