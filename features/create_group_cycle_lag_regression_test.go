package features

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/x/vt"
)

// laggyGroupModal is a scripted stand-in for the deck client's create modal
// behind a synthetic ScreenDriver, in the shape laggyCreateTUI has: it applies
// each key to its model at once (as bubbletea's Update does) and paints the
// view as it was drawn then only lag later (a render loop starved by -race or a loaded host). It
// models the modal's twelve fields and the Group field's cycle order (every
// real group, then default, then "+ new group…", R452), where a left press
// from default reaches the group and a second one lands on the new option.
type laggyGroupModal struct {
	d   *ScreenDriver
	lag time.Duration

	mu      sync.Mutex
	field   int
	options []string
	option  int
	lefts   int

	renders chan laggyGroupPaint
	closed  bool // guarded by mu; renders is closed once it is set
	wg      sync.WaitGroup
}

const laggyGroupField = 11

// laggyGroupPaint is one frame as the model drew it when a key was applied,
// written to the screen only lag after that moment.
type laggyGroupPaint struct {
	at    time.Time
	frame string
}

func startLaggyGroupModal(t *testing.T, lag time.Duration) (*laggyGroupModal, *ScreenDriver) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	d := &ScreenDriver{
		terminal: w,
		screen:   vt.NewEmulator(100, 38),
		done:     make(chan struct{}),
		updated:  make(chan struct{}, 1),
	}
	go d.drainScreenInput()
	t.Cleanup(func() { closeInputPipe(d.screen) })
	m := &laggyGroupModal{
		d:       d,
		lag:     lag,
		field:   1, // the working directory, where the step starts its downs
		options: []string{"tooling", "default", newGroupOptionLabel},
		option:  1,
		renders: make(chan laggyGroupPaint, 4096),
	}
	m.wg.Add(2)
	go m.readKeys(r)
	go m.renderLoop()
	t.Cleanup(func() {
		_ = w.Close()
		m.wg.Wait()
		_ = r.Close()
	})
	m.requestRender()
	return m, d
}

func (m *laggyGroupModal) requestRender() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.closed {
		m.renders <- laggyGroupPaint{at: time.Now(), frame: m.view()}
	}
}

func (m *laggyGroupModal) readKeys(r *os.File) {
	defer m.wg.Done()
	defer func() {
		m.mu.Lock()
		m.closed = true
		close(m.renders)
		m.mu.Unlock()
	}()
	br := bufio.NewReader(r)
	for {
		b, err := br.ReadByte()
		if err != nil {
			return
		}
		key := string(b)
		if b == 0x1b {
			b1, err1 := br.ReadByte()
			b2, err2 := br.ReadByte()
			if err1 != nil || err2 != nil {
				return
			}
			key = string([]byte{b, b1, b2})
		}
		m.mu.Lock()
		switch key {
		case "\x1b[B":
			m.field = min(m.field+1, laggyGroupField)
		case "\x1b[A":
			m.field = max(m.field-1, 0)
		case "\x1b[D":
			if m.field == laggyGroupField {
				m.lefts++
				m.option = (m.option + len(m.options) - 1) % len(m.options)
			}
		}
		m.mu.Unlock()
		m.requestRender()
	}
}

func (m *laggyGroupModal) renderLoop() {
	defer m.wg.Done()
	for paint := range m.renders {
		if wait := time.Until(paint.at.Add(m.lag)); wait > 0 {
			time.Sleep(wait)
		}
		m.d.mu.Lock()
		_, _ = m.d.screen.Write([]byte("\x1b[H\x1b[2J" + paint.frame))
		m.d.mu.Unlock()
		select {
		case m.d.updated <- struct{}{}:
		default:
		}
	}
}

func (m *laggyGroupModal) view() string {
	line := func(text string) string { return fmt.Sprintf("| %-90s |", text) }
	lines := []string{line("Create session")}
	for f := 0; f <= laggyGroupField; f++ {
		marker := "  "
		if f == m.field {
			marker = "> "
		}
		if f != laggyGroupField {
			lines = append(lines, line(fmt.Sprintf("%sField %d: x", marker, f)))
			continue
		}
		value := m.options[m.option] + " (left/right cycles: " + strings.Join(m.options[:len(m.options)-1], ", ") + ")"
		if m.options[m.option] == newGroupOptionLabel {
			value = newGroupOptionLabel + ": "
		}
		lines = append(lines, line(marker+"Group: "+value))
	}
	// The dialog draws more below the row; a step reads the row with the line
	// under it.
	lines = append(lines, line(""))
	return strings.Join(lines, "\r\n")
}

func (m *laggyGroupModal) state() (field int, group string, lefts int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.field, m.options[m.option], m.lefts
}

// TestCycleCreateModalGroupFieldToNeverOvershootsWhenTheFocusRendersLate is
// the regression test for settings.feature:468 (S2) and ctl_tui_sync.feature:63.
// The step sends the downs that focus the Group field and cycles it with left
// presses, each compared against the Group row as it was before the press.
// Against a client that applies every key correctly but paints 200 ms late
// (well past the 75 ms pause the step used to take after the downs), the row
// the cycle first read was the unfocused one, so the focus caret appearing
// counted as its first press taking effect; it pressed left a second time and
// landed on "+ new group…" instead of the group. The cycle must wait for the
// focused row, press left exactly once and stop on the group.
func TestCycleCreateModalGroupFieldToNeverOvershootsWhenTheFocusRendersLate(t *testing.T) {
	modal, d := startLaggyGroupModal(t, 200*time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := d.Send(strings.Repeat("\x1b[B", createModalCWDToGroupFieldDowns)); err != nil {
		t.Fatal(err)
	}
	// The step used to pause a fixed 75 ms here before cycling; the pause is
	// kept so the cycle starts, as it did, before the downs have rendered.
	time.Sleep(75 * time.Millisecond)
	if err := cycleCreateModalGroupFieldTo(ctx, d, "tooling"); err != nil {
		t.Fatalf("cycleCreateModalGroupFieldTo against a client painting 200 ms late: %v\nframe:\n%s", err, d.Frame(false))
	}
	field, group, lefts := modal.state()
	if field != laggyGroupField || group != "tooling" || lefts != 1 {
		t.Fatalf("modal after the cycle: focus on field %d, Group %q after %d left presses; want field %d, Group \"tooling\" after exactly 1", field, group, lefts, laggyGroupField)
	}
}

// startLaggyGroupStep focuses the Group field of a stand-in modal that paints
// lag late, as the scenarios' preceding step does, and returns the context in
// which the step finds it as client "A".
func startLaggyGroupStep(t *testing.T, lag time.Duration) (*laggyGroupModal, *ScreenDriver, context.Context) {
	t.Helper()
	modal, d := startLaggyGroupModal(t, lag)
	ctx := context.WithValue(context.Background(), scenarioHarnessKey{}, &ScenarioHarness{namedClients: map[string]*ScreenDriver{"A": d}})
	if err := d.Send(strings.Repeat("\x1b[B", createModalCWDToGroupFieldDowns)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.WaitForFrameFunc(ctx, false, func(frame string) bool { return strings.Contains(frame, "> Group:") }); err != nil {
		t.Fatal(err)
	}
	return modal, d, ctx
}

// TestClientCyclesCreateModalGroupToPressesAgainOnlyOnAChangedRow is the
// regression test for create_new_group.feature's Esc (#221) and empty-name
// (#226) scenarios. The step pressed an arrow, slept 40 ms and read the Group
// row; against a client that draws the changed row later than that it pressed
// again and went past the group onto "+ new group…".
func TestClientCyclesCreateModalGroupToPressesAgainOnlyOnAChangedRow(t *testing.T) {
	for _, move := range []struct {
		want  string
		lefts int
	}{{"tooling", 1}, {newGroupOptionLabel, 2}} {
		t.Run(move.want, func(t *testing.T) {
			modal, d, ctx := startLaggyGroupStep(t, 200*time.Millisecond)
			if err := clientCyclesCreateModalGroupTo(ctx, "A", "left", move.want); err != nil {
				t.Fatalf("cycle against a client painting 200 ms late: %v\nframe:\n%s", err, d.Frame(false))
			}
			if field, group, lefts := modal.state(); field != laggyGroupField || group != move.want || lefts != move.lefts {
				t.Fatalf("modal after the cycle: focus on field %d, Group %q after %d left presses; want field %d, Group %q after exactly %d", field, group, lefts, laggyGroupField, move.want, move.lefts)
			}
		})
	}
}

// TestClientCyclesCreateModalGroupToHasOneDeadlineForTheWholeMove moves two
// options over a client that takes 300 ms to draw each: either press is inside
// a 500 ms limit, the move of both is not.
func TestClientCyclesCreateModalGroupToHasOneDeadlineForTheWholeMove(t *testing.T) {
	_, _, ctx := startLaggyGroupStep(t, 300*time.Millisecond)
	limit := defaultWaitDeadline
	defaultWaitDeadline = 500 * time.Millisecond
	defer func() { defaultWaitDeadline = limit }()
	err := clientCyclesCreateModalGroupTo(ctx, "A", "left", newGroupOptionLabel)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a move of 600 ms under a 500 ms limit returned %v, want the deadline exceeded", err)
	}
}
