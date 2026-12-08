package features

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestNavKeyAcknowledged pins which selectedSidebarLine changes count as
// a navigation keystroke's own observable consequence.
//
// "g" jumps to the list's first visual stop, always a group header
// (internal/tui's keyFirstRow takes visibleSessionIndices()[0], and
// visualOrder leads with the first group's header, which no collapse
// hides). A selected header renders in reverse video with no "> "
// gutter, so "g" has landed exactly when the selected-row marker
// disappears. A repaint that renames the still-selected row -- deck
// adopting a harness-written title on its own tick -- changes the
// identity while the marker stays on the row, and must not acknowledge
// a "g" deck has not read yet.
//
// A down arrow's consequence is the selected row's identity changing,
// including a scrolled sidebar keeping the marker on the same screen
// line while the row under it changes.
func TestNavKeyAcknowledged(t *testing.T) {
	header := "v default  (1)"
	identity := func(rows ...string) string {
		return selectedSidebarLine(statusRepaintFrame("preview", append([]string{header}, rows...)...))
	}
	cases := []struct {
		name          string
		key           string
		before, after string
		want          bool
	}{
		{
			// The harness_names.feature:32 mechanism: deck adopts the
			// harness-written title on its own tick while the "g" is
			// still queued. The row's name, status glyph and badges all
			// change; the selection never moves.
			name:   "g_rename_of_selected_row_is_not_an_ack",
			key:    "g",
			before: identity("> . S3 upload retry policy starting", "  just now"),
			after:  identity("> ~ Backoff for uploads live", "  just now"),
			want:   false,
		},
		{
			name:   "g_status_repaint_of_selected_row_is_not_an_ack",
			key:    "g",
			before: identity("> . dc-pin2 starting", "  just now"),
			after:  identity("> # dc-pin2 stopped", "  just now"),
			want:   false,
		},
		{
			name:   "g_landing_on_the_group_header_is_an_ack",
			key:    "g",
			before: identity("> . S3 upload retry policy starting", "  just now"),
			after:  identity("  ~ Backoff for uploads live", "  just now"),
			want:   true,
		},
		{
			name:   "g_already_on_the_header_is_a_noop",
			key:    "g",
			before: identity("  . alpha starting", "  just now"),
			after:  identity("  . alpha starting", "  just now"),
			want:   false,
		},
		{
			name:   "down_from_header_to_row_is_an_ack",
			key:    "j",
			before: identity("  . alpha starting", "  just now"),
			after:  identity("> . alpha starting", "  just now"),
			want:   true,
		},
		{
			name:   "down_row_to_row_is_an_ack",
			key:    "j",
			before: identity("> . alpha starting", "  just now", "  . beta starting", "  just now"),
			after:  identity("  . alpha starting", "  just now", "> . beta starting", "  just now"),
			want:   true,
		},
		{
			name:   "down_scrolled_same_line_different_row_is_an_ack",
			key:    "j",
			before: identity("> . alpha starting", "  just now"),
			after:  identity("> . beta starting", "  just now"),
			want:   true,
		},
		{
			name:   "down_rename_of_unselected_row_is_not_an_ack",
			key:    "j",
			before: identity("  . alpha starting", "  just now"),
			after:  identity("  ~ alpha-renamed live", "  just now"),
			want:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := navKeyAcknowledged(tc.key, tc.before, tc.after); got != tc.want {
				t.Fatalf("navKeyAcknowledged(%q, %q, %q) = %v, want %v", tc.key, tc.before, tc.after, got, tc.want)
			}
		})
	}
}

// runNavSettleRenameProbe drives the real sendNavKeySettled through a
// real ScreenDriver PTY, in the shape of
// TestSendNavKeySettledWaitsOutSameRowStatusRepaint: the script on the
// other end paints the before frame, reads the navigation key, paints
// the racing repaint (a harness-title adoption renaming a row), and
// only paints the frame showing the key processed once the test
// releases it with "x". sendNavKeySettled must still be waiting when
// the racing repaint is on screen, and must return on the processed
// frame, identified by processedMarker (text only that frame carries).
// navKeySettleWindow is raised so the pass side does not depend on
// scheduling.
func runNavSettleRenameProbe(t *testing.T, key, before, repaint, processed, initialWait, repaintWait, processedMarker string) {
	t.Helper()
	saved := navKeySettleWindow
	navKeySettleWindow = 10 * time.Second
	t.Cleanup(func() { navKeySettleWindow = saved })

	toScreen := func(frame string) string {
		return "\x1b[H\x1b[2J" + strings.ReplaceAll(frame, "\n", "\r\n")
	}
	script := `stty raw -echo
printf '%s' "$NAV_FRAME_BEFORE"
dd bs=1 count=1 >/dev/null 2>&1
printf '%s' "$NAV_FRAME_REPAINT"
dd bs=1 count=1 >/dev/null 2>&1
printf '%s' "$NAV_FRAME_PROCESSED"
dd bs=1 count=1 >/dev/null 2>&1
`
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := StartScreenDriverWithArgs(ctx, "/bin/sh", []string{
		"NAV_FRAME_BEFORE=" + toScreen(before),
		"NAV_FRAME_REPAINT=" + toScreen(repaint),
		"NAV_FRAME_PROCESSED=" + toScreen(processed),
	}, []string{"-c", script}, terminalColumns, terminalRows)
	if err != nil {
		t.Fatalf("start sh in pty: %v", err)
	}
	defer func() {
		_ = client.Send("qqq")
		if err := client.Stop(3 * time.Second); err != nil {
			t.Errorf("script did not exit: %v", err)
		}
	}()
	if err := client.WaitForFrame(ctx, false, initialWait); err != nil {
		t.Fatalf("initial frame: %v", err)
	}

	type result struct {
		frame string
		err   error
	}
	returned := make(chan result, 1)
	go func() {
		err := sendNavKeySettled(ctx, client, key)
		returned <- result{client.Frame(false), err}
	}()

	// Poll the frame on a ticker rather than through client.updated,
	// which has a single consumer: sendNavKeySettled.
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for !strings.Contains(client.Frame(false), repaintWait) {
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatalf("racing repaint never appeared:\n%s", client.Frame(false))
		}
	}

	var got result
	select {
	case got = <-returned:
	case <-time.After(50 * time.Millisecond):
		if err := client.Send("x"); err != nil {
			t.Fatalf("release processed frame: %v", err)
		}
		got = <-returned
	}
	if got.err != nil {
		t.Fatalf("sendNavKeySettled: %v", got.err)
	}
	if !strings.Contains(got.frame, processedMarker) {
		t.Fatalf("sendNavKeySettled returned on the racing repaint, before the frame showing %q processed; a follow-up key sent now would race the pending keystroke\nframe at return:\n%s", key, got.frame)
	}
}

// TestSendNavKeySettledWaitsOutHarnessRename is the regression for the
// harness_names.feature:32 flake (deck/ci main #211 at 5e4fd0157bf, and
// #197/#199 before it): the scenario's second harness adoption renames
// the still-selected row on deck's own tick while navigateToRowByName's
// "g" is queued. The rename changes selectedSidebarLine's identity, so
// an identity-only comparison acknowledged the "g" deck had not read;
// navigateToRowByName saw the renamed target selected and returned, and
// the caller's "i" landed on the group header once deck processed the
// queued "g" (the detail view never rendered). The processed frame here
// is the one the failing attempt's diagnostics showed: the group header
// selected, the row's marker gone.
func TestSendNavKeySettledWaitsOutHarnessRename(t *testing.T) {
	header := "v default  (1)"
	before := statusRepaintFrame("Session is starting; no pane yet.", header, "> . S3 upload retry policy starting", "  just now")
	repaint := statusRepaintFrame("Session is starting; no pane yet.", header, "> ~ Backoff for uploads live", "  just now")
	processed := statusRepaintFrame("Select or create a session to preview it here.", header, "  ~ Backoff for uploads live", "  just now")
	runNavSettleRenameProbe(t, "g", before, repaint, processed,
		"> . S3 upload retry policy starting", "~ Backoff for uploads live",
		"Select or create a session to preview it here.")
}

// TestSendNavKeySettledWaitsOutHarnessRenameAmongSeveralRows is the same
// rule in a multi-row sidebar: the selected row's adoption repaint (its
// name, status glyph and badges all changing, a second row's status
// repainting alongside) must not acknowledge the queued "g". The search
// loop's early return on a falsely acknowledged "g" is what lets the
// caller's follow-up key land on the group header, whatever the fixture's
// row count.
func TestSendNavKeySettledWaitsOutHarnessRenameAmongSeveralRows(t *testing.T) {
	header := "v default  (2)"
	before := statusRepaintFrame("Session is starting; no pane yet.", header,
		"> . alpha starting", "  just now", "  . beta starting", "  just now")
	repaint := statusRepaintFrame("Session is starting; no pane yet.", header,
		"> # alpha-renamed stopped", "  just now", "  ? beta ! waiting", "  just now")
	processed := statusRepaintFrame("Select or create a session to preview it here.", header,
		"  # alpha-renamed stopped", "  just now", "  ? beta ! waiting", "  just now")
	runNavSettleRenameProbe(t, "g", before, repaint, processed,
		"> . alpha starting", "# alpha-renamed stopped",
		"Select or create a session to preview it here.")
}

// TestSendNavKeySettledDownWaitsOutUnselectedRowRename is the same rule
// for the down arrow: with the group header selected, a repaint renaming
// an unselected row leaves selectedSidebarLine empty, so the keystroke
// is acknowledged only by the marker appearing on the row once the down
// arrow has actually been processed.
func TestSendNavKeySettledDownWaitsOutUnselectedRowRename(t *testing.T) {
	header := "v default  (1)"
	before := statusRepaintFrame("Select or create a session to preview it here.", header, "  . alpha starting", "  just now")
	repaint := statusRepaintFrame("Select or create a session to preview it here.", header, "  ~ alpha-renamed live", "  just now")
	processed := statusRepaintFrame("preview", header, "> ~ alpha-renamed live", "  just now")
	runNavSettleRenameProbe(t, "j", before, repaint, processed,
		"  . alpha starting", "~ alpha-renamed live", "> ~ alpha-renamed live")
}
