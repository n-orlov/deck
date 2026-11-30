package features

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

func registerMoveNewGroupSteps(sc *godog.ScenarioContext) {
	sc.Step(`^deck client "([^"]+)" opens the group move dialog for session "([^"]+)"$`, clientOpensGroupMoveDialog)
	sc.Step(`^deck client "([^"]+)" cycles the move dialog's New group (left|right) to "([^"]+)"$`, clientCyclesMoveDialogGroupTo)
	sc.Step(`^deck client "([^"]+)" shows the move dialog's New group row "([^"]+)"$`, clientShowsMoveDialogRow)
	sc.Step(`^deck client "([^"]+)" presses (enter|esc) in the move dialog$`, clientPressesKeyInCreateModal)
	sc.Step(`^the state database session "([^"]+)" is moved into the existing group "([^"]+)"$`, sessionMovedIntoExistingGroup)
	sc.Step(`^the state database has exactly one group named "([^"]+)"$`, groupNamedExistsOnce)
}

// moveDialogRow is the picker's "New group:" row as one collapsed line of
// text: the dialog box's border and the padding after the label are not part of
// what the row says.
func moveDialogRow(frame string) string {
	for _, line := range strings.Split(frame, "\n") {
		if strings.Contains(line, "New group:") {
			return strings.Join(strings.Fields(stripDialogBoxBorder(line)), " ")
		}
	}
	return ""
}

// clientOpensGroupMoveDialog opens the session's detail dialog and presses g.
func clientOpensGroupMoveDialog(ctx context.Context, clientName, session string) error {
	if err := clientOpensDetailForSession(ctx, clientName, session); err != nil {
		return err
	}
	client, err := assertionClient(ctx, clientName)
	if err != nil {
		return err
	}
	if err := client.Send("g"); err != nil {
		return err
	}
	_, err = client.WaitForFrameFunc(ctx, false, func(frame string) bool {
		return strings.Contains(frame, "to a different group")
	})
	if err != nil {
		return fmt.Errorf("the group move dialog for %q never opened after g: %w", session, err)
	}
	return nil
}

// moveRowMarker is what the New group row reads once want is the selected option.
func moveRowMarker(want string) string {
	if want == newGroupOptionLabel {
		return "New group: " + newGroupOptionLabel + ":"
	}
	return "New group: " + want + " (left/right cycles"
}

// clientCyclesMoveDialogGroupTo presses left or right until the row reads want.
func clientCyclesMoveDialogGroupTo(ctx context.Context, clientName, direction, want string) error {
	client, err := assertionClient(ctx, clientName)
	if err != nil {
		return err
	}
	marker := moveRowMarker(want)
	key := map[string]string{"left": "\x1b[D", "right": "\x1b[C"}[direction]
	reads := func(frame string) bool { return strings.Contains(moveDialogRow(frame), marker) }
	for attempt := 0; attempt < 8 && !reads(client.Frame(false)); attempt++ {
		if err := client.Send(key); err != nil {
			return err
		}
		time.Sleep(40 * time.Millisecond)
	}
	if _, err := client.WaitForFrameFunc(ctx, false, reads); err != nil {
		return fmt.Errorf("cycle the move dialog's New group to %q: %w", want, err)
	}
	return nil
}

// clientShowsMoveDialogRow waits for the New group row to start with text.
func clientShowsMoveDialogRow(ctx context.Context, clientName, text string) error {
	client, err := assertionClient(ctx, clientName)
	if err != nil {
		return err
	}
	_, err = client.WaitForFrameFunc(ctx, false, func(frame string) bool {
		return strings.Contains(moveDialogRow(frame), "New group: "+text)
	})
	if err != nil {
		return fmt.Errorf("the move dialog's New group row never read %q: %w", text, err)
	}
	return nil
}

// sessionMovedIntoExistingGroup polls until the session is in the group, since
// the move is applied by a command the Enter key started.
func sessionMovedIntoExistingGroup(ctx context.Context, name, group string) error {
	ctx, cancel := withDefaultWaitDeadline(ctx)
	defer cancel()
	for {
		err := ctlSessionInExistingGroup(ctx, name, group)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("session %q never moved into group %q: %w", name, group, err)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// groupNamedExistsOnce reads that exactly one groups row carries the name.
func groupNamedExistsOnce(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	count, err := groupRowCount(ctx, h, name)
	if err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("the state database has %d groups named %q, want exactly one", count, name)
	}
	return nil
}
