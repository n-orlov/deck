package features

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

// newGroupOptionLabel is the create dialog's last Group option (R452).
const newGroupOptionLabel = "+ new group…"

func registerCreateNewGroupSteps(sc *godog.ScenarioContext) {
	sc.Step(`^deck client "([^"]+)" fills the create modal with name "([^"]+)" and the working directory labelled "([^"]+)" and moves to its Group field$`, clientFillsCreateModalAndMovesToGroup)
	sc.Step(`^deck client "([^"]+)" cycles the create modal's Group field (left|right) to "([^"]+)"$`, clientCyclesCreateModalGroupTo)
	sc.Step(`^deck client "([^"]+)" shows the create modal's Group options "([^"]+)"$`, clientShowsCreateModalGroupOptions)
	sc.Step(`^deck client "([^"]+)" types "([^"]*)" into the group name input$`, clientTypesIntoGroupNameInput)
	sc.Step(`^deck client "([^"]+)" presses (enter|esc) in the create modal$`, clientPressesKeyInCreateModal)
	sc.Step(`^deck client "([^"]+)" waits for its created session "([^"]+)"$`, clientWaitsForCreatedSession)
}

// clientFillsCreateModalAndMovesToGroup types the session name and a fresh
// working directory into the open create modal (agent shell) and moves focus
// down to its Group field.
func clientFillsCreateModalAndMovesToGroup(ctx context.Context, clientName, sessionName, label string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(clientName)
	if err != nil {
		return err
	}
	dir := filepath.Join(h.Home, "create-session-"+label)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create directory labelled %q: %w", label, err)
	}
	registerNamedDirectory(h, label, dir)
	if err := ensureCreateModalAgent(ctx, client, "shell"); err != nil {
		return err
	}
	if err := client.SendAwaitingVisible(ctx, sessionName, sessionName); err != nil {
		return err
	}
	if err := client.SendAwaitingVisible(ctx, "\x1b[B"+dir, dir); err != nil {
		return err
	}
	if err := client.Send(strings.Repeat("\x1b[B", createModalCWDToGroupFieldDowns)); err != nil {
		return err
	}
	_, err = client.WaitForFrameFunc(ctx, false, func(frame string) bool { return strings.Contains(frame, "> Group:") })
	return err
}

// groupMarker is what the Group row reads once want is the selected option:
// the name and the cycle list for a group, the name input for the new option.
func groupMarker(want string) string {
	if want == newGroupOptionLabel {
		return "Group: " + newGroupOptionLabel + ": "
	}
	return "Group: " + want + " (left/right cycles"
}

// clientCyclesCreateModalGroupTo presses left or right on the focused Group
// field until its row reads want, waiting after each press for the row to
// change: a second press sent to a client that has not drawn the first goes
// one option too far (#221, #226). One defaultWaitDeadline bounds the whole
// move. It never overshoots onto the new option when want is another one,
// because the caller names the short way round.
func clientCyclesCreateModalGroupTo(ctx context.Context, clientName, direction, want string) error {
	client, err := assertionClient(ctx, clientName)
	if err != nil {
		return err
	}
	marker := groupMarker(want)
	key := map[string]string{"left": "\x1b[D", "right": "\x1b[C"}[direction]
	reads := func(frame string) bool {
		return strings.Contains(dewrapCreateModalGroupRow(frame), marker)
	}
	ctx, cancel := withDefaultWaitDeadline(ctx)
	defer cancel()
	frame := client.Frame(false)
	for attempt := 0; attempt < 8 && !reads(frame); attempt++ {
		before := dewrapCreateModalGroupRow(frame)
		if err := client.Send(key); err != nil {
			return err
		}
		if frame, err = client.WaitForFrameFunc(ctx, false, func(frame string) bool {
			return dewrapCreateModalGroupRow(frame) != before
		}); err != nil {
			return fmt.Errorf("cycle the create modal's Group field to %q: %w\nframe:\n%s", want, err, client.diagFrame(false))
		}
	}
	if _, err := client.WaitForFrameFunc(ctx, false, reads); err != nil {
		return fmt.Errorf("cycle the create modal's Group field to %q: %w", want, err)
	}
	return nil
}

// clientShowsCreateModalGroupOptions waits for the Group row to list exactly
// the options in want, in that order, after "left/right cycles: ".
func clientShowsCreateModalGroupOptions(ctx context.Context, clientName, want string) error {
	client, err := assertionClient(ctx, clientName)
	if err != nil {
		return err
	}
	marker := "(left/right cycles: " + want + ")"
	_, err = client.WaitForFrameFunc(ctx, false, func(frame string) bool {
		return strings.Contains(dewrapCreateModalGroupRow(frame), marker)
	})
	if err != nil {
		return fmt.Errorf("the Group row never listed %q: %w", want, err)
	}
	return nil
}

// clientTypesIntoGroupNameInput types text into the open name input and waits
// until the input shows it.
func clientTypesIntoGroupNameInput(ctx context.Context, clientName, text string) error {
	client, err := assertionClient(ctx, clientName)
	if err != nil {
		return err
	}
	return client.SendAwaitingVisible(ctx, text, newGroupOptionLabel+": "+text)
}

func clientPressesKeyInCreateModal(ctx context.Context, clientName, key string) error {
	client, err := assertionClient(ctx, clientName)
	if err != nil {
		return err
	}
	seq := map[string]string{"enter": "\r", "esc": "\x1b"}[key]
	if err := client.Send(seq); err != nil {
		return err
	}
	time.Sleep(80 * time.Millisecond)
	return nil
}

func clientWaitsForCreatedSession(ctx context.Context, clientName, sessionName string) error {
	client, err := assertionClient(ctx, clientName)
	if err != nil {
		return err
	}
	return waitForCreatedSessionPastStarting(ctx, client, sessionName)
}
