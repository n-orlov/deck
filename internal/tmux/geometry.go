package tmux

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// WindowGeometry is what entering interactive mode reads before it changes
// anything (PRD phase3b II-7 / SPEC.md §11.9), so exit (task 035, II-9) has
// exactly what it needs to restore byte-exact. Width/Height are the
// window's own current #{window_width}x#{window_height}. WindowSizeSet and
// WindowSizeValue are the WINDOW-LOCAL `window-size` option exactly as
// `show-options -wv` reports it -- never the merged/effective value (task
// 028's scope distinction matters here specifically: what gets restored on
// exit is whatever the window-local table held before entry, which is
// "unset" on almost every window since deck's own Bootstrap only ever
// writes `window-size latest` at the server-global scope, not the window
// one).
//
// `window-size` is a BUILTIN option, not a "@"-prefixed user option like
// ownership.go's OwnershipOption: tmux's two different "unset" shapes
// (task 028) mean a builtin window option that has never been set
// window-locally prints an empty line and exits 0, rather than the
// "invalid option" error a user option produces when unset. WindowSizeSet
// distinguishes "read, and it happens to be empty" (impossible for this
// option, but the type does not assume that) from "never set", the same
// way ownership.go's own windowOwnershipState does for its own option.
type WindowGeometry struct {
	Width           int
	Height          int
	WindowSizeSet   bool
	WindowSizeValue string
}

// readBuiltinWindowOption reads a BUILTIN (non-"@"-prefixed) option in the
// window scope via `show-options -wv`. An unset builtin window option
// prints an empty line and exits 0 -- the shape task 028's
// tmuxOptionScope_test.go step already distinguishes from a "@"-prefixed
// user option's "invalid option" error (ownership.go's
// readWindowOwnership); this is that same read, kept separate from
// readWindowOwnership because the two option kinds fail differently when
// unset and a helper that conflated them would silently misread whichever
// kind it was never tested against.
func (c Client) readBuiltinWindowOption(ctx context.Context, target string) (value string, set bool, err error) {
	commandCtx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	output, err := c.command(commandCtx, "show-options", "-wv", "-t", target, "window-size").CombinedOutput()
	trimmed := strings.TrimRight(string(output), "\n")
	if err != nil {
		return "", false, fmt.Errorf("tmux -L %s show-options -wv -t %s %s: %w: %s", c.Socket, target, "window-size", err, trimmed)
	}
	if trimmed == "" {
		return "", false, nil
	}
	return trimmed, true, nil
}

// ServerEnvironment reads one variable from the tmux SERVER's own global
// environment table via `show-environment -g` -- the environment the
// server process itself inherited when it started (and any later
// `set-environment -g`), never this calling process's own ambient
// environment. That distinction is exactly R121's fix: a later TUI
// observing an already-running server can have a different ambient value
// for the same key than the server does, and only this query answers
// what the server (and therefore any pane it hosts) actually has. ok is
// false whenever the key is not present in the server's global table
// (tmux exits non-zero with "unknown variable: KEY", the same error for
// a key that was never set and one explicitly cleared with `-u`) or the
// query itself cannot be run at all (no server on this socket, tmux
// missing) -- callers that only care whether a value exists treat both
// identically, the same way this package's other option reads decline
// rather than error on "not set".
func (c Client) ServerEnvironment(ctx context.Context, key string) (value string, ok bool, err error) {
	commandCtx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	output, runErr := c.command(commandCtx, "show-environment", "-g", key).CombinedOutput()
	if runErr != nil {
		return "", false, nil
	}
	trimmed := strings.TrimRight(string(output), "\n")
	name, value, found := strings.Cut(trimmed, "=")
	if !found || name != key {
		// Either the marked-unset "-KEY" shape or something unrecognized;
		// either way there is no value to report.
		return "", false, nil
	}
	return value, true, nil
}

// ServerRunning reports whether a server answers on this socket, so a caller
// can tell a key ServerEnvironment does not find on a live server (a new pane
// has it unset) from having no server to ask (a launch starts one, with the
// environment launchEnvironment chooses).
func (c Client) ServerRunning(ctx context.Context) bool {
	commandCtx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	return c.command(commandCtx, "show-environment", "-g").Run() == nil
}

// windowAndPaneSize reads #{window_width}, #{window_height},
// #{pane_width} and #{pane_height} for paneTarget in a single
// display-message invocation. window_width/height are window-scoped
// formats but resolve identically from a pane target, since every pane
// belongs to exactly one window -- the same target therefore serves both
// the window-level and pane-level halves of one measurement without a
// second round trip that tmux could process pane output in between (the
// atomicity concern task 043/II-20 addresses for the transport does not
// apply to a pure geometry read, but reading both in one invocation is
// still one fewer place for the two numbers to be measured a moment
// apart).
func (c Client) windowAndPaneSize(ctx context.Context, paneTarget string) (windowWidth, windowHeight, paneWidth, paneHeight int, err error) {
	commandCtx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	output, err := c.command(commandCtx, "display-message", "-p", "-t", paneTarget,
		"#{window_width} #{window_height} #{pane_width} #{pane_height}").CombinedOutput()
	if err != nil {
		return 0, 0, 0, 0, fmt.Errorf("tmux -L %s display-message -p -t %s window/pane size: %w: %s", c.Socket, paneTarget, err, strings.TrimSpace(string(output)))
	}
	fields := strings.Fields(string(output))
	if len(fields) != 4 {
		return 0, 0, 0, 0, fmt.Errorf("tmux -L %s display-message -p -t %s window/pane size: unexpected output %q", c.Socket, paneTarget, string(output))
	}
	values := make([]int, 4)
	for index, field := range fields {
		parsed, convErr := strconv.Atoi(field)
		if convErr != nil {
			return 0, 0, 0, 0, fmt.Errorf("tmux -L %s display-message -p -t %s window/pane size: parse %q: %w", c.Socket, paneTarget, field, convErr)
		}
		values[index] = parsed
	}
	return values[0], values[1], values[2], values[3], nil
}

// WindowView is what an observer saw of a window: its size, its effective
// `window-size` value ("latest", "manual", ...) and whether the window's OWN
// options hold that value (PinSet) or it is inherited from the global window
// options -- all read in one tmux invocation. The pin is part of the view
// because `resize-window` and `set-option -w window-size` change it without
// necessarily changing the numbers: another process that pins a window at the
// very size it already has leaves the width and height identical and the view
// different. PinSet is part of it because that change need not move the
// effective value either: under a global `window-size manual`, a
// `resize-window` to the window's own size only turns the inherited `manual`
// into a window-local one, which `show-options -w` shows.
type WindowView struct {
	Width, Height int
	Pin           string
	PinSet        bool
}

// windowViewAndPaneSize is windowAndPaneSize that also reads the window's
// effective `window-size` value (#{window-size}) and its window-local
// `window-size` option in the same tmux invocation (`display-message ; show-options
// -wv`, one command queue the server drains before any other client's command),
// so the size, the pin and where the pin lives are one observation.
func (c Client) windowViewAndPaneSize(ctx context.Context, paneTarget string) (view WindowView, paneWidth, paneHeight int, err error) {
	commandCtx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	output, err := c.command(commandCtx, "display-message", "-p", "-t", paneTarget,
		"#{window_width} #{window_height} #{pane_width} #{pane_height} #{window-size}",
		";", "show-options", "-wv", "-t", paneTarget, "window-size").CombinedOutput()
	if err != nil {
		return WindowView{}, 0, 0, fmt.Errorf("tmux -L %s display-message -p -t %s window/pane size: %w: %s", c.Socket, paneTarget, err, strings.TrimSpace(string(output)))
	}
	lines := strings.Split(strings.TrimRight(string(output), "\n"), "\n")
	fields := strings.Fields(lines[0])
	if len(fields) != 5 || len(lines) > 2 {
		return WindowView{}, 0, 0, fmt.Errorf("tmux -L %s display-message -p -t %s window/pane size: unexpected output %q", c.Socket, paneTarget, string(output))
	}
	values := make([]int, 4)
	for index, field := range fields[:4] {
		parsed, convErr := strconv.Atoi(field)
		if convErr != nil {
			return WindowView{}, 0, 0, fmt.Errorf("tmux -L %s display-message -p -t %s window/pane size: parse %q: %w", c.Socket, paneTarget, field, convErr)
		}
		values[index] = parsed
	}
	pinSet := len(lines) == 2 && strings.TrimSpace(lines[1]) != ""
	return WindowView{Width: values[0], Height: values[1], Pin: fields[4], PinSet: pinSet}, values[2], values[3], nil
}

// ReadWindowView reads target's WindowView in one tmux invocation.
func (c Client) ReadWindowView(ctx context.Context, target string) (WindowView, error) {
	view, _, _, err := c.windowViewAndPaneSize(ctx, target)
	return view, err
}

// CaptureWindowGeometry implements PRD phase3b II-7: read
// #{window_width}x#{window_height} and the window-local `window-size`
// value BEFORE entering interactive mode does anything else to target's
// window. Callers pass a pane or window target; tmux resolves either to
// the owning window for every format and command this file uses.
func (c Client) CaptureWindowGeometry(ctx context.Context, target string) (WindowGeometry, error) {
	windowWidth, windowHeight, _, _, err := c.windowAndPaneSize(ctx, target)
	if err != nil {
		return WindowGeometry{}, err
	}
	value, set, err := c.readBuiltinWindowOption(ctx, target)
	if err != nil {
		return WindowGeometry{}, err
	}
	return WindowGeometry{Width: windowWidth, Height: windowHeight, WindowSizeSet: set, WindowSizeValue: value}, nil
}

// SessionAttachedCount reads `#{session_attached}` for the session owning
// target: the number of clients currently attached to it. PRD phase3b II-9
// gates exit's restore on this being exactly zero -- resizing a window a
// live client is still looking at fights that client's own next
// resize/redraw, where unsetting `window-size` alone (below) lets tmux's
// own `window-size latest` machinery follow that client immediately, with
// no explicit resize-window call and therefore no extra SIGWINCH.
func (c Client) SessionAttachedCount(ctx context.Context, target string) (int, error) {
	commandCtx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	output, err := c.command(commandCtx, "display-message", "-p", "-t", target, "#{session_attached}").CombinedOutput()
	if err != nil {
		return 0, fmt.Errorf("tmux -L %s display-message -p -t %s session_attached: %w: %s", c.Socket, target, err, strings.TrimSpace(string(output)))
	}
	trimmed := strings.TrimSpace(string(output))
	count, convErr := strconv.Atoi(trimmed)
	if convErr != nil {
		return 0, fmt.Errorf("tmux -L %s display-message -p -t %s session_attached: parse %q: %w", c.Socket, target, trimmed, convErr)
	}
	return count, nil
}

// PaneDead reads `#{pane_dead}` for target: whether tmux has observed the
// pane's own process exit. This is the ONLY liveness signal the live path
// (PRD phase3b II-23) may rely on -- unlike passive preview's capture-pane
// snapshot, `pipe-pane`'s own stream gives no liveness signal of its own:
// under `remain-on-exit failed` (deck's own server-wide default, set by
// Bootstrap above) a dead pane's pipe never closes, because tmux keeps
// pushing (nothing) into the still-open pty for as long as the pane
// object exists, which under remain-on-exit=failed is forever. Polling
// this format is therefore the only way the live path notices a crashed
// target at all; EOF on the pipe is not a substitute (task 046/II-24
// covers the one case EOF ever does carry a real signal: displacement by
// a second pipe-pane holder, which this format cannot distinguish from
// death by itself).
func (c Client) PaneDead(ctx context.Context, target string) (bool, error) {
	commandCtx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	output, err := c.command(commandCtx, "display-message", "-p", "-t", target, "#{pane_dead}").CombinedOutput()
	if err != nil {
		return false, fmt.Errorf("tmux -L %s display-message -p -t %s pane_dead: %w: %s", c.Socket, target, err, strings.TrimSpace(string(output)))
	}
	trimmed := strings.TrimSpace(string(output))
	switch trimmed {
	case "1":
		return true, nil
	case "0":
		return false, nil
	default:
		return false, fmt.Errorf("tmux -L %s display-message -p -t %s pane_dead: unexpected output %q", c.Socket, target, trimmed)
	}
}

// PanePipe reads `#{pane_pipe}` for target: whether ANY `pipe-pane` is
// currently armed on it, deck's own or someone else's. `pipe-pane` is
// single-holder per pane (PRD phase3b II-24): a second `pipe-pane -IO`
// arm on the same target silently displaces deck's own, in ~4 ms, with
// no error to either side and an identical clean rc=0 EOF delivered to
// the displaced reader -- indistinguishable from a deliberate disable by
// EOF alone. Reading this format immediately after observing that EOF is
// what tells the two apart: still 1 means something else has since armed
// its own pipe-pane and deck's reader was simply cut off from it
// (displacement); 0 means nothing is piping this pane at all right now
// (the pipe was disabled, by deck's own release-on-exit path (task
// 047/II-25) or otherwise).
func (c Client) PanePipe(ctx context.Context, target string) (bool, error) {
	commandCtx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	output, err := c.command(commandCtx, "display-message", "-p", "-t", target, "#{pane_pipe}").CombinedOutput()
	if err != nil {
		return false, fmt.Errorf("tmux -L %s display-message -p -t %s pane_pipe: %w: %s", c.Socket, target, err, strings.TrimSpace(string(output)))
	}
	trimmed := strings.TrimSpace(string(output))
	switch trimmed {
	case "1":
		return true, nil
	case "0":
		return false, nil
	default:
		return false, fmt.Errorf("tmux -L %s display-message -p -t %s pane_pipe: unexpected output %q", c.Socket, target, trimmed)
	}
}

// unsetWindowSize issues `set-option -w -u window-size`, removing whatever
// value `resize-window` left in the WINDOW scope (task 034's
// FitWindowToPane always leaves it "manual" there as a tmux side effect of
// calling resize-window at all) so the window falls back to the
// server-global value -- "latest" per Client.Bootstrap -- and, with a
// client attached, is immediately resized to follow it without deck ever
// issuing a second resize-window call.
func (c Client) unsetWindowSize(ctx context.Context, target string) error {
	if _, err := c.run(ctx, "set-option", "-w", "-u", "-t", target, "window-size"); err != nil {
		return fmt.Errorf("unset window-size on %q: %w", target, err)
	}
	return nil
}

// UnpinWindowSize is unsetWindowSize for callers outside this package: it
// removes the window-local `window-size` pin -- whoever wrote it, whether
// `resize-window`'s own side effect or PinWindowSize below -- so the window
// falls back to the server-global `latest` (Client.Bootstrap) and the next
// client to attach expresses its own size instead of being shown the
// window at whatever size deck last chose.
//
// Two callers need exactly this and nothing else: passive preview fit
// (FitWindowToPaneUnpinned below) and `a`'s full attach, which releases a
// pin left behind by any earlier fit -- including one written by a
// different deck process -- immediately before it hands the terminal to a
// real tmux client. Both are the "deck's own preview must never crop a
// full attach" half of SPEC §11; interactive mode, which needs the pin
// held, uses PinWindowSize and RestoreWindowGeometry instead.
func (c Client) UnpinWindowSize(ctx context.Context, target string) error {
	return c.unsetWindowSize(ctx, target)
}

// PinWindowSize writes `window-size manual` into target's WINDOW options,
// which shadow the global `latest` (SPEC §11.9), so the window holds
// whatever size it currently has instead of following a client.
//
// Interactive mode's entry is the one caller: its grid is drawn against a
// size it needs held. `resize-window` writes the same pin as a side effect,
// but ONLY when it actually resizes -- a window that passive fit has
// already brought to the interactive box's own size converges in zero
// resizes and writes nothing at all, which is the common case precisely
// because passive fit unpins after fitting (FitWindowToPaneUnpinned). So
// entry states the pin rather than inheriting it. With no client attached
// this changes no size and costs no SIGWINCH; it is a pure option write.
func (c Client) PinWindowSize(ctx context.Context, target string) error {
	if _, err := c.run(ctx, "set-option", "-w", "-t", target, "window-size", "manual"); err != nil {
		return fmt.Errorf("pin window-size manual on %q: %w", target, err)
	}
	return nil
}

// RestoreWindowGeometry implements PRD phase3b II-9's exit recipe, in the
// order the PRD states is load-bearing:
//
//  1. `resize-window` back to geometry's saved dimensions, but ONLY when
//     #{session_attached} == 0. With a client attached, an explicit resize
//     back to the pre-entry size is pointless (the very next step's unset
//     immediately hands control back to that client's own size via
//     tmux's `window-size latest`) and costs a real, wasted SIGWINCH the
//     PRD counts and rejects.
//  2. `set-option -w -u window-size`, unconditionally, LAST.
//
// Reversed, `unset` (step 2) then `resize-window` (step 1) would leave
// window-size back at "manual" -- resize-window always writes that as a
// side effect -- undoing the unset and pinning the window at whatever
// resize-window just set, ignoring every future attach. geometry_test.go's
// TestReversedRestoreOrderLeavesWindowPinned demonstrates exactly that,
// red, by calling the two steps in the wrong order directly; this function
// is the only place either order should ever be issued from shipped code.
//
// This does not attempt to restore geometry.WindowSizeValue if it was
// somehow already set window-locally before entry (WindowSizeSet==true) --
// deck's own Bootstrap never writes window-size window-locally (task
// 034's CaptureWindowGeometry doc comment), so that state is not expected
// to arise from deck's own entry path, and PRD II-9 names a plain unset,
// not a value-preserving restore, as the recipe.
func (c Client) RestoreWindowGeometry(ctx context.Context, target string, geometry WindowGeometry) error {
	attached, err := c.SessionAttachedCount(ctx, target)
	if err != nil {
		return err
	}
	if attached == 0 {
		if err := c.resizeWindow(ctx, target, geometry.Width, geometry.Height); err != nil {
			return err
		}
	}
	return c.unsetWindowSize(ctx, target)
}

// resizeWindow issues `resize-window`, the ONLY resize command this file
// ever calls (PRD II-8: "resize the window, never the pane" -- grepping
// this file (outside _test.go) for tmux's per-pane resizing subcommand
// name finds nothing; geometry_test.go's own self-check enforces this by
// reading this file's source rather than trusting a one-off manual grep).
func (c Client) resizeWindow(ctx context.Context, target string, width, height int) error {
	if _, err := c.run(ctx, "resize-window", "-t", target, "-x", strconv.Itoa(width), "-y", strconv.Itoa(height)); err != nil {
		return fmt.Errorf("resize window %q to %dx%d: %w", target, width, height, err)
	}
	return nil
}

// maxFitWindowAttempts bounds FitWindowToPane's chrome-compensated resize
// loop. It is not a retry-until-it-works loop against a moving target --
// on every split-window layout measured here (a two- and a three-pane
// vertical stack, both on a 42-row window, landing a 22-row main pane) the
// loop converges in 3-4 resize-window calls (measured, see
// docs/reports/phase3b.md; the PRD's own spike cites 5-6 for a layout this
// repository cannot re-run, since the raw spike evidence is unavailable
// here -- see tasks.json's discovered prdCorrections). The bound exists so
// a layout this package has not seen fails loudly with an error instead of
// looping forever, which is the treatment PRD II-8 reserves for the naive
// pane-targeting alternative this function deliberately is not (that one
// is demonstrated, not shipped, in geometry_test.go).
const maxFitWindowAttempts = 10

// FitWindowToPane implements PRD phase3b II-8: resize target's WINDOW --
// never the pane -- until paneTarget's own #{pane_width}x#{pane_height}
// equal wantWidth/wantHeight. target and paneTarget are usually the same
// tmux target (a pane inside a single-pane window resolves to its own
// window either way); they are separate parameters only so a caller
// fitting one particular pane of a multi-pane window can still name the
// window explicitly if it ever needs to.
//
// On a single-pane window, #{pane_height} == #{window_height} and the
// first resize-window call lands it exactly (chrome is zero). On a SPLIT
// window, tmux's layout engine redistributes space between sibling panes
// PROPORTIONALLY on every resize, so the "chrome" a sibling pane and its
// border consume is a function of the window's own current size, not a
// fixed offset measured once: computing chrome := window - pane at the OLD
// size and adding it to the wanted pane size gives the window size that
// would have produced the wanted pane size at the OLD proportions, which is
// close to but not exactly right once the window has actually changed size
// -- hence the loop, re-measuring chrome fresh every iteration rather than
// trusting the first reading, until the pane's own reported size matches
// exactly or the bound is exhausted.
//
// The return value is the number of resize-window calls actually issued
// (0 if the pane already matched on entry).
func (c Client) FitWindowToPane(ctx context.Context, target, paneTarget string, wantWidth, wantHeight int) (int, error) {
	resizes := 0
	for attempt := 0; attempt < maxFitWindowAttempts; attempt++ {
		windowWidth, windowHeight, paneWidth, paneHeight, err := c.windowAndPaneSize(ctx, paneTarget)
		if err != nil {
			return resizes, err
		}
		if paneWidth == wantWidth && paneHeight == wantHeight {
			return resizes, nil
		}
		newWidth := wantWidth + (windowWidth - paneWidth)
		newHeight := wantHeight + (windowHeight - paneHeight)
		if newWidth < 1 {
			newWidth = 1
		}
		if newHeight < 1 {
			newHeight = 1
		}
		if err := c.resizeWindow(ctx, target, newWidth, newHeight); err != nil {
			return resizes, err
		}
		resizes++
	}
	return resizes, fmt.Errorf("fit window %q to pane %q at %dx%d: did not converge in %d resizes", target, paneTarget, wantWidth, wantHeight, maxFitWindowAttempts)
}

// FitWindowToPaneUnpinned is FitWindowToPane for a caller that wants the
// size but not the hold: it fits, then unpins (UnpinWindowSize above). It
// exists because `resize-window` writes `window-size manual` into the
// window options, which shadow the global `latest` -- so a plain
// FitWindowToPane leaves the window unable to follow ANY client that
// attaches afterwards. That is exactly right for interactive mode, which
// owns and restores the geometry, and exactly wrong for passive preview
// fit, whose stated contract (SPEC §11) is that it owns nothing and that
// "any attaching client re-expresses its own size under `window-size
// latest` and simply wins". Without the unpin that sentence is false: the
// pin outlives the preview, and the next `a` -- or any bare
// `tmux attach` -- is shown the window cropped to the panel deck happened
// to be drawing it in, indefinitely, until some later interactive mode
// exit unsets the option as a side effect of its own restore.
//
// The order is the same load-bearing order RestoreWindowGeometry documents,
// for the same reason: unpin-then-fit would leave `manual` back in the
// window table (resize-window writes it every time) and pin the window all
// over again.
//
// The unpin runs even when the fit itself failed. FitWindowToPane reports
// its error AFTER however many resize-window calls it already issued, so a
// failed fit is one of the ways the pin gets written in the first place,
// and leaving it behind is the very state this function exists to avoid.
// The fit's error is the one reported; the unpin's is returned only when
// the fit itself succeeded.
//
// With no client attached the unpin changes no size and costs no SIGWINCH,
// so the fit's cost stays the single SIGWINCH SPEC §11 states: tmux
// recalculates a window's size from its clients, and a window with no
// clients keeps the size resize-window just gave it.
func (c Client) FitWindowToPaneUnpinned(ctx context.Context, target, paneTarget string, wantWidth, wantHeight int) (int, error) {
	resizes, fitErr := c.FitWindowToPane(ctx, target, paneTarget, wantWidth, wantHeight)
	unpinErr := c.UnpinWindowSize(ctx, target)
	if fitErr != nil {
		return resizes, fitErr
	}
	return resizes, unpinErr
}

// WindowSize reads target's #{window_width} and #{window_height} in one
// display-message.
func (c Client) WindowSize(ctx context.Context, target string) (width, height int, err error) {
	width, height, _, _, err = c.windowAndPaneSize(ctx, target)
	return width, height, err
}

// FitStop says why FitWindowToPaneUnlessResized ended.
type FitStop int

const (
	// FitFinished means the pane reached the wanted size, or the fit gave up on
	// its own (an error or too many resizes).
	FitFinished FitStop = iota
	// FitResizedElsewhere means the window was not at the size the fit last saw
	// or set, so another process resized it and the fit left it alone.
	FitResizedElsewhere
	// FitUnwanted means the caller's keep check said the fit is no longer wanted.
	FitUnwanted
)

// FitWindowToPaneUnlessResized is FitWindowToPaneUnpinned for a fit that must
// never undo a resize another process made while the fit was running (passive
// preview fit, SPEC §11). The caller passes the window view (size,
// `window-size` pin and whether the window's own options hold it,
// ReadWindowView) it read when it started. Before every resize-window the
// window is read again, and the fit stops, issuing nothing more, when:
//
//   - the window is not as the fit last saw or set it, in size, in its
//     effective `window-size` pin OR in whether that pin is window-local:
//     someone else resized or pinned it in between (FitResizedElsewhere);
//   - keep, consulted after that read, returns false (FitUnwanted). keep
//     must not be nil.
//
// The read and the mutation after it are not two tmux processes with a gap
// between them: every `resize-window` and the closing unpin go out as one
// compare-and-set (resizeWindowIfAt, UnpinWindowSizeIfAt), a single
// `if-shell -F` whose format condition compares the window's width, height,
// effective `window-size` value and the window-local-or-inherited answer of a
// probe run in the same invocation (windowCAS) with the ones the fit last saw
// or set. The tmux server evaluates that condition and
// runs the mutation in the same command queue, so a resize that lands after
// the fit's read but before its mutation makes the condition fail: the fit
// leaves the window and its `window-size` as the other process left them and
// reports FitResizedElsewhere. That covers an external change that leaves
// the numbers as they were: `resize-window` to the size the window already
// has, or `set-option -w window-size manual`, still flips the pin from
// `latest` to `manual`, and the condition sees the pin; under a global
// `window-size manual` the same commands change no number and no effective
// value but make an inherited pin window-local, and the condition sees that
// too, as it sees the opposite (another process unsetting the window's own
// pin). What stays indistinguishable from the fit's own state is only a
// change that leaves width, height, the effective `window-size` value and its
// window-local presence all as they were (a resize-window to its own size on
// a window whose own options already hold `manual`): nothing tmux reports
// about the window differs afterwards.
//
// A fit that stopped because the window was resized elsewhere never unpins,
// however many resize-window calls it had already issued: the window's size
// and its window-size option are now the other process's (a resize-window
// writes `manual` each time, and under a deck pin nothing but another
// resize-window or an option write can move the window), so unsetting the
// option would undo that process's pin. A fit the caller stopped wanting
// before it issued any resize-window touches nothing either. Every other
// outcome -- including an unwanted fit that already resized, whose pin is
// deck's own -- unpins exactly as FitWindowToPaneUnpinned does, for the same
// reason, but only while the window still looks as the fit last saw or set it
// (size, pin and where the pin lives); a window moved or re-pinned since is
// reported as
// FitResizedElsewhere.
func (c Client) FitWindowToPaneUnlessResized(ctx context.Context, target, paneTarget string, from WindowView, wantWidth, wantHeight int, keep func() bool) (int, FitStop, error) {
	resizes, stop, at, fitErr := c.fitWindowFrom(ctx, target, paneTarget, from, wantWidth, wantHeight, keep)
	if stop == FitResizedElsewhere || (stop == FitUnwanted && resizes == 0) {
		return resizes, stop, nil
	}
	unpinned, unpinErr := c.UnpinWindowSizeIfAt(ctx, target, at)
	if fitErr != nil {
		return resizes, stop, fitErr
	}
	if unpinErr == nil && !unpinned && stop == FitFinished {
		stop = FitResizedElsewhere
	}
	return resizes, stop, unpinErr
}

// windowManualPin is the `window-size` value `resize-window` always leaves
// behind: tmux writes it into the window's own options on every resize.
const windowManualPin = "manual"

// Compare-and-set markers: the tmux client prints one of these, so the caller
// learns which branch of the `if-shell -F` the server took.
const (
	windowCASApplied = "deck-window-cas-applied"
	windowCASStale   = "deck-window-cas-stale"
)

// windowSizeInheritedOption is the window user option windowCAS's probe sets,
// for the length of one command queue, exactly when the window's own options
// do not hold `window-size`. No tmux format tells a window-local option from
// an inherited one (#{window-size} is the effective value either way), so the
// probe turns that fact into one a format condition can read, and the same
// invocation removes it again before any other client's command runs.
const windowSizeInheritedOption = "@deck-window-size-inherited"

// windowSizeAlreadySet is what tmux prints when the probe's `set-option -o`
// finds `window-size` already set in the window's own options. That error
// ends only the probe's own command sequence (an if-shell branch), and it is
// the expected answer for a window-local pin, not a failure of the CAS.
const windowSizeAlreadySet = "already set: window-size"

// windowSizeInheritedProbe is the probe's command sequence: `set-option -o`
// fails, ending the sequence, when the window's own options hold
// `window-size`; otherwise it writes the effective value there (no change in
// effect, so no resize), marks the window inherited and removes the
// window-local copy again, leaving the window's options as they were.
func windowSizeInheritedProbe(target string) string {
	quoted := quoteTmuxCommandArg(target)
	return "set-option -F -w -o -t " + quoted + " window-size '#{window-size}'" +
		" ; set-option -w -t " + quoted + " " + windowSizeInheritedOption + " 1" +
		" ; set-option -w -u -t " + quoted + " window-size"
}

// windowCAS runs action (one tmux command line, already quoted for tmux's own
// parser) in ONE invocation, if and only if target's window looks exactly the
// way at says when the tmux server gets to it -- the same width, height and
// effective `window-size` value, with that value window-local or inherited as
// at.PinSet says -- and reports whether it ran. The probe, the comparison and
// the action share a command queue the single-threaded server drains before
// it runs any other client's command (the same construction as
// compareAndSetWindowOwnership), so no other process can resize or re-pin the
// window between the check and the action. An action tmux rejects is an
// error, not "stale".
func (c Client) windowCAS(ctx context.Context, target string, at WindowView, action string) (bool, error) {
	if !windowPinIsAWord(at.Pin) {
		return false, fmt.Errorf("tmux -L %s %s if window view %+v: window-size %q is not a tmux option word", c.Socket, action, at, at.Pin)
	}
	commandCtx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	output, err := c.command(commandCtx,
		"if-shell", "-F", "-t", target, "1", windowSizeInheritedProbe(target),
		";", "if-shell", "-F", "-t", target, windowCASCondition(at),
		action+" ; display-message -p "+windowCASApplied,
		"display-message -p "+windowCASStale,
		";", "set-option", "-w", "-u", "-t", target, windowSizeInheritedOption,
	).CombinedOutput()
	applied, known := windowCASOutcome(string(output), err)
	if !known {
		if err == nil {
			err = errors.New("unexpected output")
		}
		return false, fmt.Errorf("tmux -L %s %s if window %+v: %w: %s", c.Socket, action, at, err, strings.TrimSpace(string(output)))
	}
	return applied, nil
}

// windowCASCondition is windowCAS's format condition: at's width, height and
// effective `window-size` value, and the probe's marker present exactly when
// at says the pin is inherited.
func windowCASCondition(at WindowView) string {
	inherited := "1"
	if at.PinSet {
		inherited = ""
	}
	return fmt.Sprintf("#{&&:#{==:#{window_width},%d},#{&&:#{==:#{window_height},%d},#{&&:#{==:#{window-size},%s},#{==:#{%s},%s}}}}",
		at.Width, at.Height, at.Pin, windowSizeInheritedOption, inherited)
}

// windowCASOutcome reads a windowCAS invocation's output and exit error:
// known is false unless tmux printed exactly one branch marker, and a
// non-zero exit is accepted only with the probe's own expected refusal.
func windowCASOutcome(output string, err error) (applied, known bool) {
	answer, probeFoundPin := windowCASAnswer(output)
	if err != nil && !probeFoundPin {
		return false, false
	}
	switch answer {
	case windowCASApplied:
		return true, true
	case windowCASStale:
		return false, true
	}
	return false, false
}

// windowCASAnswer splits a windowCAS invocation's output into the branch
// marker (or whatever else tmux printed) and whether the probe reported a
// window-local `window-size` -- the one error line, and the one non-zero exit,
// that answer is expected to come with.
func windowCASAnswer(output string) (answer string, probeFoundPin bool) {
	var kept []string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		switch line {
		case "":
		case windowSizeAlreadySet:
			probeFoundPin = true
		default:
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n"), probeFoundPin
}

// windowPinIsAWord reports whether pin is made only of the letters and hyphens
// a tmux option word is, so it can sit in a format condition unquoted.
func windowPinIsAWord(pin string) bool {
	if pin == "" {
		return false
	}
	for _, r := range pin {
		if (r < 'a' || r > 'z') && r != '-' {
			return false
		}
	}
	return true
}

// resizeWindowIfAt is resizeWindow, but only while the window still looks the
// way at says (see windowCAS); false means someone else resized or pinned it
// first and nothing was issued. A resize that applied leaves the window at
// `to`, pinned: resize-window writes `window-size manual` every time.
func (c Client) resizeWindowIfAt(ctx context.Context, target string, at WindowView, to fitWindowSize) (bool, error) {
	action := "resize-window -t " + quoteTmuxCommandArg(target) + " -x " + strconv.Itoa(to.width) + " -y " + strconv.Itoa(to.height)
	applied, err := c.windowCAS(ctx, target, at, action)
	if err != nil {
		return false, fmt.Errorf("resize window %q to %dx%d: %w", target, to.width, to.height, err)
	}
	return applied, nil
}

// fitWindowSize is a window's width and height.
type fitWindowSize struct{ width, height int }

// UnpinWindowSizeIfAt is UnpinWindowSize that only runs while target's window
// still looks exactly the way at says: the same width, the same height, the
// same effective `window-size` value AND that value still window-local or
// inherited as at.PinSet says (one atomic compare-and-set, see windowCAS).
// Passive preview fit uses it so an unpin never lands over a resize or a pin
// another process made after the fit last read the window -- including one
// that left the numbers as they were (`resize-window` to the size the window
// already has, or `set-option -w window-size manual`), which only the pin or
// its window-local presence shows. False means the window had moved and its
// `window-size` was left alone.
func (c Client) UnpinWindowSizeIfAt(ctx context.Context, target string, at WindowView) (bool, error) {
	applied, err := c.windowCAS(ctx, target, at, "set-option -w -u -t "+quoteTmuxCommandArg(target)+" window-size")
	if err != nil {
		return false, fmt.Errorf("unset window-size on %q: %w", target, err)
	}
	return applied, nil
}

// fitWindowFrom is FitWindowToPane's loop with FitWindowToPaneUnlessResized's
// two stop checks before each resize. It also returns the view the window was
// last seen or set at, which is what the closing unpin compares against.
func (c Client) fitWindowFrom(ctx context.Context, target, paneTarget string, expect WindowView, wantWidth, wantHeight int, keep func() bool) (int, FitStop, WindowView, error) {
	want := fitWindowSize{wantWidth, wantHeight}
	resizes := 0
	for attempt := 0; attempt < maxFitWindowAttempts; attempt++ {
		view, paneWidth, paneHeight, err := c.windowViewAndPaneSize(ctx, paneTarget)
		if err != nil {
			return resizes, FitFinished, expect, err
		}
		if view != expect {
			return resizes, FitResizedElsewhere, expect, nil
		}
		if (fitWindowSize{paneWidth, paneHeight}) == want {
			return resizes, FitFinished, expect, nil
		}
		if !keep() {
			return resizes, FitUnwanted, expect, nil
		}
		next := fitWindowSize{max(wantWidth+(view.Width-paneWidth), 1), max(wantHeight+(view.Height-paneHeight), 1)}
		applied, err := c.resizeWindowIfAt(ctx, target, expect, next)
		if err != nil {
			return resizes, FitFinished, expect, err
		}
		if !applied {
			return resizes, FitResizedElsewhere, expect, nil
		}
		expect = WindowView{Width: next.width, Height: next.height, Pin: windowManualPin, PinSet: true}
		resizes++
	}
	return resizes, FitFinished, expect, fmt.Errorf("fit window %q to pane %q at %dx%d: did not converge in %d resizes", target, paneTarget, wantWidth, wantHeight, maxFitWindowAttempts)
}
