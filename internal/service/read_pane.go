package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/n-orlov/deck/internal/agent"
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
	body, err := s.capturePaneRows(ctx, session, lines, false)
	if err != nil {
		return "", err
	}
	return paneTail(body, lines), nil
}

// ReadStyledPane is ReadPane with the pane's colour and style (SGR) sequences
// kept, and no other escape sequence (R557). It reads only.
func (s Service) ReadStyledPane(ctx context.Context, session store.Session, lines int) (string, error) {
	body, err := s.capturePaneRows(ctx, session, lines, true)
	if err != nil {
		return "", err
	}
	return styledTail(agent.StripTerminalTextKeepSGR(string(body)), lines), nil
}

// capturePaneRows captures the rows ReadPane and ReadStyledPane cut their
// result from, with tmux's escape sequences when escapes is true.
func (s Service) capturePaneRows(ctx context.Context, session store.Session, lines int, escapes bool) ([]byte, error) {
	live, err := s.TMux.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list tmux sessions: %w", err)
	}
	pane, ok := livePane(live, "deck_"+session.Slug)
	if !ok {
		return nil, ErrNoLivePane
	}
	options := tmux.CaptureOptions{StartLine: "0", EndLine: "-", IncludeEscapeSequences: escapes}
	if lines > 0 {
		options.StartLine = "-" + strconv.Itoa(lines)
	}
	return s.TMux.CapturePane(ctx, pane.ID, options)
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

// styledTail is paneTail for text that keeps its SGR sequences. A row is blank
// when its text is, the style open where rows are cut off is set again on the
// first row kept, and a style still open at the end is reset, so it does not
// colour what the terminal prints next.
func styledTail(text string, lines int) string {
	rows := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for len(rows) > 0 && strings.TrimSpace(ansi.Strip(rows[len(rows)-1])) == "" {
		rows = rows[:len(rows)-1]
	}
	if len(rows) == 0 {
		return ""
	}
	first := 0
	if lines > 0 && len(rows) > lines {
		first = len(rows) - lines
	}
	kept := openStyle(strings.Join(rows[:first], "\n")) + strings.Join(rows[first:], "\n")
	if openStyle(kept) != "" {
		kept += "\x1b[0m"
	}
	return kept
}

// sgrInText finds the SGR sequences of text already cut down to them.
var sgrInText = regexp.MustCompile("\x1b\\[[0-9;:]*m")

// openStyle is the SGR sequences of text that follow its last full reset.
func openStyle(text string) string {
	var open strings.Builder
	for _, sequence := range sgrInText.FindAllString(text, -1) {
		if sequence == "\x1b[0m" || sequence == "\x1b[m" {
			open.Reset()
			continue
		}
		open.WriteString(sequence)
	}
	return open.String()
}
