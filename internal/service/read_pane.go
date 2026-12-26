package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

// ErrNoLivePane reports that the session has no live tmux pane to capture.
var ErrNoLivePane = errors.New("it has no live tmux pane")

// ReadPane returns the text of the session's pane as plain text, without
// escape sequences: the visible screen when lines is 0, else the last lines
// rows of the pane's content, scrollback included. Trailing blank rows are
// dropped. It reads only: no row, event or log line is written.
func (s Service) ReadPane(ctx context.Context, session store.Session, lines int) (string, error) {
	live, err := s.TMux.List(ctx)
	if err != nil {
		return "", fmt.Errorf("list tmux sessions: %w", err)
	}
	pane, ok := livePane(live, "deck_"+session.Slug)
	if !ok {
		return "", ErrNoLivePane
	}
	options := tmux.CaptureOptions{StartLine: "0", EndLine: "-"}
	if lines > 0 {
		options.StartLine = "-" + strconv.Itoa(lines)
	}
	body, err := s.TMux.CapturePane(ctx, pane.ID, options)
	if err != nil {
		return "", err
	}
	return paneTail(body, lines), nil
}

// ReadDialogScreen returns the visible screen of the session's pane, as
// ReadPane does, for reading a dialog on it (R522). A pane that has ended
// shows none, so it is ErrNoLivePane. It reads only.
func (s Service) ReadDialogScreen(ctx context.Context, session store.Session) (string, error) {
	live, err := s.TMux.List(ctx)
	if err != nil {
		return "", fmt.Errorf("list tmux sessions: %w", err)
	}
	pane, ok := livePane(live, "deck_"+session.Slug)
	if !ok || pane.Dead {
		return "", ErrNoLivePane
	}
	body, err := s.TMux.CapturePane(ctx, pane.ID, tmux.CaptureOptions{StartLine: "0", EndLine: "-"})
	if err != nil {
		return "", err
	}
	return paneTail(body, 0), nil
}

// livePane is the first pane of the tmux session named name.
func livePane(live []tmux.Session, name string) (tmux.Pane, bool) {
	for _, session := range live {
		if session.Name == name && len(session.Panes) > 0 {
			return session.Panes[0], true
		}
	}
	return tmux.Pane{}, false
}

// paneTail drops a capture's trailing blank rows and, when lines is positive,
// keeps only its last lines rows.
func paneTail(body []byte, lines int) string {
	rows := bytes.Split(bytes.TrimRight(body, "\n"), []byte("\n"))
	for len(rows) > 0 && len(bytes.TrimSpace(rows[len(rows)-1])) == 0 {
		rows = rows[:len(rows)-1]
	}
	if lines > 0 && len(rows) > lines {
		rows = rows[len(rows)-lines:]
	}
	return string(bytes.Join(rows, []byte("\n")))
}
