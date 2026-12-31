package tmux

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// paneInputOption is the pane option that holds the Unix second of the last
// input deck forwarded to the pane for a person (its interactive preview). tmux
// counts a client's keys itself, but not what send-keys delivers.
const paneInputOption = "@deck_input_at"

// paneInputFormat lists a pane once for each session it is linked into, with
// the second of the last key a client of that session pressed.
const paneInputFormat = "#{pane_id} #{session_activity} #{" + paneInputOption + "}"

// PaneLastInput is the Unix second in which a person last may have typed into
// the pane: through a tmux client attached to a session that shows it (attaching
// counts), or through deck's interactive preview. Keys deck types itself, and
// what the program prints, do not count.
func (c Client) PaneLastInput(ctx context.Context, paneID string) (int64, error) {
	if c.Socket == "" {
		return 0, errors.New("tmux socket name is required")
	}
	data, err := c.run(ctx, "list-panes", "-a", "-F", paneInputFormat)
	if err != nil {
		return 0, fmt.Errorf("read the last input of pane %q: %w", paneID, err)
	}
	return parsePaneInput(string(data), paneID)
}

func parsePaneInput(listing, paneID string) (int64, error) {
	last := int64(-1)
	for line := range strings.Lines(listing) {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != paneID {
			continue
		}
		for _, field := range fields[1:] {
			second, err := strconv.ParseInt(field, 10, 64)
			if err != nil {
				return 0, fmt.Errorf("read the last input of pane %q: %w", paneID, err)
			}
			last = max(last, second)
		}
	}
	if last < 0 {
		return 0, fmt.Errorf("read the last input of pane %q: no such pane", paneID)
	}
	return last, nil
}

// ForPerson makes every later Send of this Dispatcher count as a person's input
// to the pane (PaneLastInput): what it delivers are their keys, not deck's.
func (d *Dispatcher) ForPerson() { d.person = true }

// noteInput keeps the present second as the pane's last forwarded input, once
// per second. It is called before a send and again after it, so that neither
// the key nor the note can be missed by a reader in between.
func (d *Dispatcher) noteInput(ctx context.Context) error {
	now := time.Now().Unix()
	if !d.person || now == d.notedAt {
		return nil
	}
	if _, err := d.client.run(ctx, "set-option", "-p", "-t", d.target, paneInputOption, strconv.FormatInt(now, 10)); err != nil {
		return err
	}
	d.notedAt = now
	return nil
}
