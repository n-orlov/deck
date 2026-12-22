package features

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/n-orlov/deck/internal/testexec"
)

// registerActivityResizeInertSteps backs features/activity_resize_inert.feature
// (R412). The pane's program is a real process in a real tmux window: it draws
// a wrapped transcript line, a composer frame and a footer once, and from then
// on only rewrites its footer line when a line arrives on its stdin. It
// ignores SIGWINCH and redraws nothing when the window is resized, so the
// reflow tmux does to the wrapped line is the only thing a resize changes.
func registerActivityResizeInertSteps(sc *godog.ScenarioContext) {
	sc.Step(`^the private tmux pane for session "([^"]+)" draws a wrapped transcript, a composer frame and the footer "([^"]+)"$`, paneDrawsComposerFrame)
	sc.Step(`^the private tmux pane for session "([^"]+)" churns its footer to "([^"]+)" in a later (\d+)-second output bucket$`, paneChurnsFooterInLaterBucket)
	sc.Step(`^the private tmux window for session "([^"]+)" is resized by another process to (\d+)x(\d+)$`, privateWindowResizedByAnotherProcess)
	sc.Step(`^the private tmux window for session "([^"]+)" no longer matches "([^"]+)"$`, privateWindowNoLongerMatches)
	sc.Step(`^after (\d+) configured reconcile intervals deck client "([^"]+)" screen shows sessions in this order:$`, afterIntervalsSessionsInOrder)
}

// activityPaneScript draws the pane and then rewrites only its footer. The
// transcript line is far wider than any pane the scenario produces, so it is
// wrapped by the terminal, and tmux re-wraps it at the new width on a resize.
const activityPaneScript = `#!/bin/sh
stty -echo
rule='────────────────────'
printf '\033[2J\033[H'
printf '%s\n' "● $1"
printf '%s\n%s\n%s\n%s\n' "$rule" '❯ ' "$rule" "$2"
while IFS= read -r footer; do
	printf '\033[1A\033[2K\r%s\n' "$footer"
done
`

const activityPaneTranscript = "Reading the reconcile loop, the output clock and the sidebar's sort comparator to see how " +
	"a pane that is resized by a click reflows the transcript it already holds before any output arrives"

func paneDrawsComposerFrame(ctx context.Context, name, footer string) error {
	h, err := scenarioHarness(ctx)
	if err != nil {
		return err
	}
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return err
	}
	script := filepath.Join(h.Home, "activity-pane.sh")
	if err := testexec.WriteFile(script, []byte(activityPaneScript), 0o700); err != nil {
		return fmt.Errorf("write activity pane script: %w", err)
	}
	// The draw must be output the clock counts, so it must not land while a
	// resize is still being absorbed: deck fits a just-created, selected
	// session's window to the preview (a discount window, R305), and a resize
	// the clock has not read yet turns the next capture into a baseline (R409).
	if err := waitForSettledWindow(ctx, h, name, 2); err != nil {
		return err
	}
	// Every draw starts in a bucket later than any pane's last output, so the
	// sessions' last_output_at differ by a whole bucket and the order is total.
	if err := waitForLaterOutputBucket(ctx, h, 2); err != nil {
		return err
	}
	target := "deck_" + slug
	line := fmt.Sprintf("exec sh %s %s %s", script, shellQuote(activityPaneTranscript), shellQuote(footer))
	if _, err := tmuxOutput(ctx, h, "send-keys", "-t", target, "-l", line); err != nil {
		return fmt.Errorf("type the pane program into %q: %w", target, err)
	}
	if _, err := tmuxOutput(ctx, h, "send-keys", "-t", target, "Enter"); err != nil {
		return fmt.Errorf("start the pane program in %q: %w", target, err)
	}
	if err := waitForPaneText(ctx, h, target, footer); err != nil {
		return err
	}
	return waitForCountedOutput(ctx, h, name, target, 2)
}

// waitForSettledWindow blocks until the session's window geometry has held
// still for one discount window (min(output_bucket, 5 s), R305), one second
// and two reconcile intervals: any deck-caused resize's discount has run out,
// and the clock has read the settled size, so the next pane change is counted.
// The second is window_activity's resolution: output in the second a discount
// span ends in is discounted even after the span (R410).
func waitForSettledWindow(ctx context.Context, h *ScenarioHarness, name string, bucketSeconds int) error {
	quiet := min(time.Duration(bucketSeconds)*time.Second, 5*time.Second) + time.Second + 2*scenarioReconcileInterval
	var last string
	var since time.Time
	return pollUntil(quiet+10*time.Second, func() error {
		now, err := privateWindowGeometry(ctx, h, name)
		if err != nil {
			return err
		}
		if now != last {
			last, since = now, time.Now()
		}
		if held := time.Since(since); held < quiet {
			return fmt.Errorf("private tmux window for session %q held %s for only %s, want %s", name, now, held.Round(time.Millisecond), quiet)
		}
		return nil
	})
}

// waitForCountedOutput blocks until deck has counted the pane's latest output:
// the session's last_output_at is in the bucket of the window's
// window_activity. Its error carries the session's audit records (a draw taken
// as a baseline shows as output.rebaselined; a discounted one leaves none).
func waitForCountedOutput(ctx context.Context, h *ScenarioHarness, name, target string, bucketSeconds int) error {
	activity, err := windowActivity(ctx, h, target)
	if err != nil {
		return err
	}
	id, err := sessionIDByName(h, name)
	if err != nil {
		return err
	}
	width := int64(bucketSeconds)
	return pollUntil(5*time.Second, func() error {
		db, err := openObservedDatabase(h)
		if err != nil {
			return err
		}
		defer db.Close()
		var at int64
		if err := db.QueryRowContext(ctx, `SELECT last_output_at FROM sessions WHERE id = ?`, id).Scan(&at); err != nil {
			return fmt.Errorf("observe session %q last_output_at: %w", name, err)
		}
		if at/1000/width >= activity/width {
			return nil
		}
		return fmt.Errorf("deck has not counted the draw in session %q as output: last_output_at %d ms, window_activity %d s; its audit records:\n%s",
			name, at, activity, sessionAudit(h, id))
	})
}

// sessionAudit is every audit record of the session, one per line.
func sessionAudit(h *ScenarioHarness, sessionID string) string {
	var lines []string
	for _, root := range agentStateRoots(h) {
		for _, rec := range readAuditAt(root) {
			var id string
			_ = json.Unmarshal(rec["session_id"], &id)
			if id != sessionID {
				continue
			}
			if b, err := json.Marshal(rec); err == nil {
				lines = append(lines, string(b))
			}
		}
	}
	if len(lines) == 0 {
		return "(none)"
	}
	return strings.Join(lines, "\n")
}

func paneChurnsFooterInLaterBucket(ctx context.Context, name, footer string, bucketSeconds int) error {
	h, err := scenarioHarness(ctx)
	if err != nil {
		return err
	}
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return err
	}
	if err := waitForLaterOutputBucket(ctx, h, bucketSeconds); err != nil {
		return err
	}
	target := "deck_" + slug
	before, err := windowActivity(ctx, h, target)
	if err != nil {
		return err
	}
	if _, err := tmuxOutput(ctx, h, "send-keys", "-t", target, "-l", footer); err != nil {
		return fmt.Errorf("type the footer into %q: %w", target, err)
	}
	if _, err := tmuxOutput(ctx, h, "send-keys", "-t", target, "Enter"); err != nil {
		return fmt.Errorf("submit the footer into %q: %w", target, err)
	}
	if err := waitForPaneText(ctx, h, target, footer); err != nil {
		return err
	}
	// The churn must have moved tmux's window_activity into a later bucket, or
	// the clock would have nothing to examine and the scenario would prove
	// nothing.
	return pollUntil(5*time.Second, func() error {
		after, err := windowActivity(ctx, h, target)
		if err != nil {
			return err
		}
		if after/int64(bucketSeconds) <= before/int64(bucketSeconds) {
			return fmt.Errorf("window_activity of %q stayed in bucket %d (%d -> %d)", target, before/int64(bucketSeconds), before, after)
		}
		return nil
	})
}

func privateWindowNoLongerMatches(ctx context.Context, name, label string) error {
	h, err := scenarioHarness(ctx)
	if err != nil {
		return err
	}
	was, ok := h.windowGeometrySnapshots[label]
	if !ok {
		return fmt.Errorf("no private tmux window geometry was captured as %q", label)
	}
	return pollUntil(5*time.Second, func() error {
		now, err := privateWindowGeometry(ctx, h, name)
		if err != nil {
			return err
		}
		if now == was {
			return fmt.Errorf("private tmux window for session %q is still %s: the click did not resize it", name, now)
		}
		return nil
	})
}

// afterIntervalsSessionsInOrder lets the clock take n more readings and then
// reads the order once; it does not poll, so a row that moved and moved back
// is not forgiven by the retry.
func afterIntervalsSessionsInOrder(ctx context.Context, intervals int, clientName string, table *godog.Table) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(clientName)
	if err != nil {
		return err
	}
	timer := time.NewTimer(time.Duration(intervals)*scenarioReconcileInterval + 100*time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
	}
	return sidebarShowsSessionsInOrder(client.Frame(false), table)
}

// sidebarShowsSessionsInOrder checks the order of the sidebar's own rows only.
// Once a click has entered interactive mode the preview panel's title names
// the clicked session too, above every row, so the whole-frame search the
// other order steps use would find that title first.
func sidebarShowsSessionsInOrder(frame string, table *godog.Table) error {
	var sidebar []string
	for _, line := range strings.Split(frame, "\n") {
		if !strings.HasPrefix(line, "|") {
			continue
		}
		rest := line[1:]
		if end := strings.Index(rest, "|"); end >= 0 {
			rest = rest[:end]
		}
		sidebar = append(sidebar, rest)
	}
	previous, previousName := -1, ""
	for _, row := range table.Rows {
		name := row.Cells[0].Value
		index := -1
		for i, line := range sidebar {
			if strings.Contains(line, name) {
				index = i
				break
			}
		}
		if index < 0 {
			return fmt.Errorf("sidebar shows no row for %q:\n%s", name, frame)
		}
		if index <= previous {
			return fmt.Errorf("sidebar shows %q at row %d, want it strictly after %q at row %d:\n%s", name, index, previousName, previous, frame)
		}
		previous, previousName = index, name
	}
	return nil
}

func windowActivity(ctx context.Context, h *ScenarioHarness, target string) (int64, error) {
	out, err := tmuxOutput(ctx, h, "display-message", "-p", "-t", target, "#{window_activity}")
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
}

// drawHeadroom is how far into an output bucket a pane draw may start. The
// output clock counts a transcript once per bucket and ignores a later change
// to the footer, so a draw that starts at the end of a bucket and finishes in
// the next leaves window_activity one bucket ahead of anything the clock will
// count. Starting early leaves the whole draw (two tmux spawns and a shell
// program) inside the bucket.
const drawHeadroom = 500 * time.Millisecond

// startsEarlyInBucket reports whether now is within drawHeadroom of the start
// of its output bucket.
func startsEarlyInBucket(now time.Time, bucketSeconds int) bool {
	into := time.Duration(now.UnixMilli()%(int64(bucketSeconds)*1000)) * time.Millisecond
	return into < drawHeadroom
}

// waitForLaterOutputBucket blocks until the wall clock is in a bucket later
// than the newest window_activity on the private server, and early enough in
// it for a draw to finish there (startsEarlyInBucket).
func waitForLaterOutputBucket(ctx context.Context, h *ScenarioHarness, bucketSeconds int) error {
	width := int64(bucketSeconds)
	return pollUntil(time.Duration(bucketSeconds)*3*time.Second, func() error {
		out, err := tmuxOutput(ctx, h, "list-windows", "-a", "-F", "#{window_activity}")
		if err != nil {
			return err
		}
		var newest int64
		for _, field := range strings.Fields(string(out)) {
			at, err := strconv.ParseInt(field, 10, 64)
			if err != nil {
				return fmt.Errorf("window_activity %q: %w", field, err)
			}
			if at > newest {
				newest = at
			}
		}
		now := time.Now()
		if bucket := now.Unix() / width; bucket <= newest/width {
			return fmt.Errorf("still in output bucket %d (newest window_activity %d)", bucket, newest)
		}
		if !startsEarlyInBucket(now, bucketSeconds) {
			return fmt.Errorf("past the first %s of output bucket %d", drawHeadroom, now.Unix()/width)
		}
		return nil
	})
}

func waitForPaneText(ctx context.Context, h *ScenarioHarness, target, want string) error {
	return pollUntil(5*time.Second, func() error {
		out, err := tmuxOutput(ctx, h, "capture-pane", "-p", "-t", target)
		if err != nil {
			return err
		}
		if !strings.Contains(string(out), want) {
			return fmt.Errorf("pane %q does not show %q yet:\n%s", target, want, out)
		}
		return nil
	})
}

// privateWindowResizedByAnotherProcess resizes the session's window with tmux
// itself, the way a second deck client or a real tmux client would. The
// session is not the one the list has selected, so deck does not re-fit it.
//
// A passive fit deck scheduled while the session was still the selected row
// can still be running (build 57: deck's 61x27 fit held for the whole 5 s,
// want 100x27). Deck's fit now stands down for a row that is no longer
// selected and for a window someone else resized (SPEC §11), and each of its
// resize-window calls and its unpin is one compare-and-set against the size it
// last read, so a resize made here is never overwritten. The step still waits
// for the one signal that no such fit is outstanding, so the resize is not made
// into a fit's own window mid-flight, then waits for tmux itself to report the
// requested size.
func privateWindowResizedByAnotherProcess(ctx context.Context, name string, width, height int) error {
	h, err := scenarioHarness(ctx)
	if err != nil {
		return err
	}
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return err
	}
	if err := waitForPassiveFitsDone(ctx, h); err != nil {
		return err
	}
	target := "deck_" + slug
	if _, err := tmuxOutput(ctx, h, "resize-window", "-t", target, "-x", strconv.Itoa(width), "-y", strconv.Itoa(height)); err != nil {
		return fmt.Errorf("resize %q to %dx%d: %w", target, width, height, err)
	}
	return waitForGeometry(5*time.Second, fmt.Sprintf("%dx%d", width, height), func() (string, error) {
		return privateWindowGeometry(ctx, h, name)
	})
}

// waitForGeometry polls read until it reports want, and fails with the last
// geometry it saw when that does not happen within timeout.
func waitForGeometry(timeout time.Duration, want string, read func() (string, error)) error {
	return pollUntil(timeout, func() error {
		got, err := read()
		if err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("private tmux window is %s, want %s", got, want)
		}
		return nil
	})
}

// tmuxCreationGeometry is the size of a window no client has resized: a
// detached new-session gets tmux's default-size.
const tmuxCreationGeometry = "80x24"

// waitForPassiveFitsDone blocks until deck has no passive preview fit
// outstanding for any session the scenario created. Deck runs one fit at a
// time and starts the next only after the previous one is done, and it fits
// the selected row, which is the newest session: so once the newest session's
// window has left tmux's creation size, every earlier fit has ended.
func waitForPassiveFitsDone(ctx context.Context, h *ScenarioHarness) error {
	return pollUntil(5*time.Second, func() error {
		out, err := tmuxOutput(ctx, h, "list-sessions", "-F", "#{session_id} #{window_width}x#{window_height}")
		if err != nil {
			return fmt.Errorf("list private tmux sessions: %w", err)
		}
		return newestSessionFitted(string(out))
	})
}

// newestSessionFitted reads list-sessions output ("$<n> WxH" per line) and
// reports whether the session with the highest id has a window that is not at
// tmuxCreationGeometry.
func newestSessionFitted(listing string) error {
	newest, geometry := -1, ""
	for _, line := range strings.Split(strings.TrimSpace(listing), "\n") {
		var id int
		var g string
		if _, err := fmt.Sscanf(strings.TrimSpace(line), "$%d %s", &id, &g); err != nil {
			continue
		}
		if id > newest {
			newest, geometry = id, g
		}
	}
	if newest < 0 {
		return fmt.Errorf("private tmux server lists no session")
	}
	if geometry == tmuxCreationGeometry {
		return fmt.Errorf("deck has not yet fitted the newest session's window (still %s)", geometry)
	}
	return nil
}
