package tmux

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// paneInputOption is the pane option that holds the Unix second of the last
// input deck forwarded to the pane for a person (its interactive preview). tmux
// counts a client's keys itself, but not what send-keys delivers.
// sharedInputOption is the server's, for a forwarded input that went to every
// pane of its window (synchronize-panes).
const (
	paneInputOption   = "@deck_input_at"
	sharedInputOption = "@deck_shared_input_at"
)

// paneInputFormat lists every pane once for each session it is linked into. All
// fields but the pane's own option are those of the session or the server.
const paneInputFormat = "#{pane_id}|#{session_id}|#{next_session_id}|" +
	"#{session_created}|#{session_last_attached}|#{session_activity}|" +
	"#{" + paneInputOption + "}|#{" + sharedInputOption + "}"

// PaneInput is what tmux can tell about a person's input to a pane.
type PaneInput struct {
	// Last is the Unix second of the last input that may have reached the pane, 0
	// for none: a key a tmux client pressed in any session of the server (attaching
	// counts), or one deck's interactive preview forwarded. A window can have been
	// linked, moved or swapped into any session and be gone from it again, and tmux
	// keeps no trace of that, so a session that shows the pane now is not the only
	// one that counts.
	Last int64
	// Record stands for the last input of each session and for how many sessions
	// have ended, whose keys are not known any more. The same record again proves
	// that nobody typed into the pane in a second after Last.
	Record string
}

// PaneLastInput reads a person's input to the pane. Keys deck types itself, what
// the program prints, and a session no client ever attached to do not count. A
// tmux that does not number its next session (before 3.3) cannot say whether a
// session ended, and is an error.
func (c Client) PaneLastInput(ctx context.Context, paneID string) (PaneInput, error) {
	if c.Socket == "" {
		return PaneInput{}, errors.New("tmux socket name is required")
	}
	data, err := c.run(ctx, "list-panes", "-a", "-F", paneInputFormat)
	if err != nil {
		return PaneInput{}, fmt.Errorf("read the last input of pane %q: %w", paneID, err)
	}
	return parsePaneInput(string(data), paneID)
}

// paneInputRow is one line of paneInputFormat.
type paneInputRow struct {
	pane, session            string
	next                     int64
	created, attached        int64
	activity, forwarded, all int64
}

func parsePaneInputRow(line string) (paneInputRow, error) {
	fields := strings.Split(line, "|")
	if len(fields) != 8 {
		return paneInputRow{}, fmt.Errorf("unexpected line %q", line)
	}
	row := paneInputRow{pane: fields[0], session: fields[1]}
	next, numbered := strings.CutPrefix(fields[2], "$")
	if !numbered {
		return paneInputRow{}, errors.New("tmux does not number its next session")
	}
	for _, field := range []struct {
		text     string
		value    *int64
		optional bool
	}{
		{next, &row.next, false},
		{fields[3], &row.created, false},
		{fields[4], &row.attached, true},
		{fields[5], &row.activity, false},
		{fields[6], &row.forwarded, true},
		{fields[7], &row.all, true},
	} {
		if field.text == "" && field.optional {
			continue
		}
		var err error
		if *field.value, err = strconv.ParseInt(field.text, 10, 64); err != nil {
			return paneInputRow{}, err
		}
	}
	return row, nil
}

// clientInput is the second of the last key in the row's session. Creating a
// session sets its activity too, so one that no client was ever attached to has
// none.
func (r paneInputRow) clientInput() int64 {
	if r.attached == 0 && r.activity == r.created {
		return 0
	}
	return max(r.attached, r.activity)
}

func parsePaneInput(listing, paneID string) (PaneInput, error) {
	var next int64
	sessions := map[string]int64{}
	inputs := map[string]int64{}
	for line := range strings.Lines(listing) {
		row, err := parsePaneInputRow(strings.TrimSuffix(line, "\n"))
		if err != nil {
			return PaneInput{}, fmt.Errorf("read the last input of pane %q: %w", paneID, err)
		}
		next = row.next
		sessions[row.session] = row.clientInput()
		inputs["all"] = row.all
		if row.pane == paneID {
			inputs["pane"] = row.forwarded
		}
	}
	if _, found := inputs["pane"]; !found {
		return PaneInput{}, fmt.Errorf("read the last input of pane %q: no such pane", paneID)
	}
	// Sessions are numbered from 0 and no number is used twice.
	ended := next - int64(len(sessions))
	maps.Copy(inputs, sessions)
	return newPaneInput(ended, inputs), nil
}

// newPaneInput sums up the last input by source. A source without any is left
// out, so a session that is only created changes nothing.
func newPaneInput(ended int64, inputs map[string]int64) PaneInput {
	var last int64
	sum := sha256.New()
	_, _ = fmt.Fprintf(sum, "ended %d\n", ended)
	for _, source := range slices.Sorted(maps.Keys(inputs)) {
		if second := inputs[source]; second != 0 {
			last = max(last, second)
			_, _ = fmt.Fprintf(sum, "%s %d\n", source, second)
		}
	}
	return PaneInput{Last: last, Record: hex.EncodeToString(sum.Sum(nil)[:8])}
}

// ForPerson makes every later Send of this Dispatcher count as a person's input
// to the pane (PaneLastInput): what it delivers are their keys, not deck's.
func (d *Dispatcher) ForPerson() { d.person = true }

// noteInput keeps the present second as the pane's last forwarded input, and as
// every pane's when the window hands each key to all of its panes, once per
// second. It is called before a send and again after it, so that neither
// the key nor the note can be missed by a reader in between.
func (d *Dispatcher) noteInput(ctx context.Context) error {
	now := time.Now().Unix()
	if !d.person || now == d.notedAt {
		return nil
	}
	second := strconv.FormatInt(now, 10)
	if _, err := d.client.run(ctx,
		"set-option", "-p", "-t", d.target, paneInputOption, second,
		";", "if-shell", "-F", "-t", d.target, "#{pane_synchronized}", "set-option -s "+sharedInputOption+" "+second,
	); err != nil {
		return err
	}
	d.notedAt = now
	return nil
}
