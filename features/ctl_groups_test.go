package features

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/cucumber/godog"
)

func registerCtlGroupSteps(sc *godog.ScenarioContext) {
	sc.Step(`^the live pane of session "([^"]+)" is captured as "([^"]+)"$`, ctlGroupPaneCaptured)
	sc.Step(`^the live pane of session "([^"]+)" still has the pane id and pid captured as "([^"]+)"$`, ctlGroupPaneStillMatches)
	sc.Step(`^the state database session "([^"]+)" is in no group$`, ctlSessionInNoGroup)
	sc.Step(`^the state database still has the group "([^"]+)"$`, ctlGroupRowStays)
	sc.Step(`^the state database session "([^"]+)" is in the existing group "([^"]+)"$`, ctlSessionInExistingGroup)
	sc.Step(`^deck client "([^"]+)" opens the create modal and its Group field shows "([^"]+)"$`, clientOpensCreateModalWithGroup)
}

// clientOpensCreateModalWithGroup opens the create modal on a terminal tall
// enough to show every field and waits for its Group field to read want (the
// pre-selected group); the modal is left open for a following step to close.
func clientOpensCreateModalWithGroup(ctx context.Context, clientName, want string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(clientName)
	if err != nil {
		return err
	}
	if err := resizeNamedClient(ctx, clientName, createModalGroupColumns, createModalGroupRows); err != nil {
		return err
	}
	if err := client.Send("n"); err != nil {
		return err
	}
	marker := "Group: " + want + " (left/right cycles"
	if _, err := client.WaitForFrameFunc(ctx, false, func(frame string) bool {
		return strings.Contains(dewrapCreateModalRowLabelled(frame, "Group: "), marker)
	}); err != nil {
		return fmt.Errorf("the create modal's Group field never read %q: %w", want, err)
	}
	return nil
}

// ctlGroupPaneFacts is the pane id and pid tmux reports for the session's pane.
func ctlGroupPaneFacts(ctx context.Context, name string) (string, error) {
	h, err := assertionHarness(ctx)
	if err != nil {
		return "", err
	}
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return "", err
	}
	out, err := tmuxOutput(ctx, h, "list-panes", "-t", "deck_"+slug, "-F", "#{pane_id} #{pane_pid}")
	if err != nil {
		return "", fmt.Errorf("the pane of session %q: %w", name, err)
	}
	facts := strings.TrimSpace(string(out))
	if facts == "" {
		return "", fmt.Errorf("the pane of session %q has no id", name)
	}
	return facts, nil
}

func ctlGroupPaneCaptured(ctx context.Context, name, label string) error {
	facts, err := ctlGroupPaneFacts(ctx, name)
	if err != nil {
		return err
	}
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	if h.livePanePidSnapshots == nil {
		h.livePanePidSnapshots = make(map[string]string)
	}
	h.livePanePidSnapshots["pane:"+label] = facts
	return nil
}

func ctlGroupPaneStillMatches(ctx context.Context, name, label string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	want, ok := h.livePanePidSnapshots["pane:"+label]
	if !ok {
		return fmt.Errorf("no live pane was captured as %q", label)
	}
	got, err := ctlGroupPaneFacts(ctx, name)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("the pane of session %q is %q, want the captured %q (pane id and pid)", name, got, want)
	}
	return nil
}

func ctlSessionInNoGroup(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	var group sql.NullInt64
	if err := db.QueryRowContext(ctx, `SELECT group_id FROM sessions WHERE name = ?`, name).Scan(&group); err != nil {
		return fmt.Errorf("observe session %q group: %w", name, err)
	}
	if group.Valid {
		return fmt.Errorf("session %q is in group id %d, want none (NULL)", name, group.Int64)
	}
	return nil
}

// ctlGroupRowStays checks the group row is there (a read: unlike "has a group
// named", it creates nothing).
func ctlGroupRowStays(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	count, err := groupRowCount(ctx, h, name)
	if err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf("group %q is gone from the state database, want it kept", name)
	}
	return nil
}

// ctlSessionInExistingGroup reads which group the session is in (unlike "is in
// group", which writes it) and requires it to be the one called group.
func ctlSessionInExistingGroup(ctx context.Context, name, group string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	var got sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT g.name FROM sessions s LEFT JOIN groups g ON g.id = s.group_id WHERE s.name = ?`, name).Scan(&got); err != nil {
		return fmt.Errorf("observe session %q group: %w", name, err)
	}
	if !got.Valid || got.String != group {
		return fmt.Errorf("session %q is in group %q (set %v), want %q", name, got.String, got.Valid, group)
	}
	return nil
}
