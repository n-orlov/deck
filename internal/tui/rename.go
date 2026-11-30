package tui

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/theme"
	"github.com/n-orlov/deck/internal/tui/lineedit"
)

// This file is task 013's `i` detail dialog's rename action (SPEC §11.4,
// PRD requirement 31, I-8). Rename is reachable ONLY from inside the `i`
// detail dialog: updateDetailView below is the one and only place that
// ever sets m.renaming = true, and there is no case anywhere in this
// package's top-level key switch (Model.Update's main tea.KeyMsg handling)
// that does the same -- a plain top-level "r" keeps meaning resume
// (case "r" there), exactly like "r" inside the `e` env editor already
// means something else again (toggle reveal) purely because envEditing has
// its own dedicated update dispatch the same way m.detail now does.
//
// m.detail stays true for as long as the rename sub-dialog is open: it is
// an action INSIDE detail, not a sibling of it, so cancelling or
// submitting a rename returns to detailView (still showing the selected
// session), never all the way out to the main list.

// updateDetailView handles every key while the `i` detail dialog is open
// and no rename or launch-inputs edit is in progress (m.renaming ==
// false and m.launchInputsEditing == false; see updateRenameDialog and
// updateLaunchInputsDialog, launch_inputs.go, for those nested states).
// detailView itself has no §11.4 fields to submit or cycle, so the only
// shared contract key it binds is esc; "i" (declared inline, mirroring
// detailView's own footer text "i or Esc closes detail"), "r" (this
// task's additional load-bearing key, declared inline exactly as §11.4
// allows), "l" (task 023's own load-bearing key, opening the
// launch-inputs editor exactly as "r" opens rename), "P" (task 007's
// permission-profile picker, moved here from a top-level binding -- see
// its own case below), pgup/
// pgdown (task 078's whole-dialog scroll, requirement 39 residual) and
// "q"/"ctrl+c" (task 079: a bare q while m.detail is true used to be a
// silent no-op here -- helpText's own "q or Ctrl+C quit deck" line in
// the Keys section already promises this unconditionally, matching
// updateHelpView's identical case below, so this is bringing the
// implementation in line with copy that was already shipped, not
// documenting a new binding) are the keys detailView adds beyond that
// shared contract.
func (m Model) updateDetailView(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if cmd, handled := applyDialogContract(msg, dialogContract{
		Cancel: func() {
			m.help = false
			m.detail = false
			m.marked = nil
		},
	}); handled {
		return m, cmd
	}
	switch key := msg.String(); key {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "i":
		m.detail = false
	case "p":
		return m, m.detailTogglePin()
	default:
		if !m.detailOpenKey(key) {
			m.detailScrollKey(key)
		}
	}
	return m, nil
}

// detailOpenKey is detail's sub-dialog openers: r rename, l launch inputs,
// g group move, P profile switch, c pin chooser. It reports whether key was
// one of them.
func (m *Model) detailOpenKey(key string) bool {
	switch key {
	case "r":
		m.detailOpenRename()
	case "l":
		m.detailOpenLaunchInputs()
	case "g":
		m.detailOpenGroupMove()
	case "P":
		m.detailOpenProfileSwitch()
	case "c":
		m.detailOpenPinChooser()
	default:
		return false
	}
	return true
}

// detailScrollKey is detail's scroll keys.
func (m *Model) detailScrollKey(key string) {
	switch key {
	case "pgup":
		// Task 078 (requirement 39 residual): the whole dialog scrolls
		// uniformly via detailBody's own content, never a per-field bound.
		m.detailScroll = m.dialogScrollByPage(m.detailScroll, m.detailBody(), -1)
	case "pgdown":
		m.detailScroll = m.dialogScrollByPage(m.detailScroll, m.detailBody(), 1)
	case "up", "k":
		// R73 (issue #7): one line per press, so the arrows are not a
		// second PgUp/PgDn.
		m.detailScroll = m.dialogScrollByLines(m.detailScroll, m.detailBody(), -1)
	case "down", "j":
		m.detailScroll = m.dialogScrollByLines(m.detailScroll, m.detailBody(), 1)
	}
}

// detailOpenRename is detail's "r": it opens the rename sub-dialog on the
// selected session.
func (m *Model) detailOpenRename() {
	// task cure-01-01 (F1, R137, SPEC §11): this used to check only
	// `len(m.sessions) > 0`, which says nothing about whether the
	// CURSOR currently names one of those sessions -- with the cursor
	// on a group header this opened rename with no session behind it.
	// Routed through the same shared guardSessionScopedKey every
	// top-level session-scoped binding uses, under the literal "r" key
	// (already in sessionScopedKeys for the unrelated top-level resume
	// binding -- both share the one question this guard answers: does
	// the cursor name a session).
	if m.guardSessionScopedKey("r") {
		return
	}
	session, _ := m.selectedSession()
	m.renaming = true
	m.renameEdit = lineedit.NewOffered(session.Name)
	m.renameNote = ""
}

// detailOpenLaunchInputs is detail's "l": it opens the launch-inputs editor.
func (m *Model) detailOpenLaunchInputs() {
	// Task 023 (SPEC §6.2/§11.4, PRD R108): the launch-inputs editor,
	// reachable ONLY from inside `i` detail, exactly like "r" above.
	//
	// task cure-01-01 (F1, R137): same fix as "r" above -- guarded by
	// the shared rule instead of a bare `len(m.sessions) > 0` that
	// ignored the cursor.
	if m.guardSessionScopedKey("l") {
		return
	}
	session, _ := m.selectedSession()
	m.launchInputsEditing = true
	m.launchInputsField = 0
	// Each text field opens on its stored value as an offered value
	// (§11.11): a printable key or a paste replaces it, a caret or
	// editing key accepts it and edits it in place.
	m.launchInputsEdits = [launchInputsTextFieldCount]lineedit.Editor{
		launchInputsFieldPreLaunch:       lineedit.NewOffered(session.PreLaunch),
		launchInputsFieldPostDestroy:     lineedit.NewOffered(session.PostDestroy),
		launchInputsFieldLaunchArgs:      lineedit.NewOffered(launchArgsToText(session.LaunchArgs)),
		launchInputsFieldEventHookEvents: lineedit.NewOffered(eventKindsText(session.EventHookEvents)),
	}
	m.launchInputsLoginShell = session.LoginShell
	m.launchInputsEventHook = eventHookModeOf(session.EventHookEnabled)
	m.launchInputsAdopt = eventHookModeOf(session.HarnessNameAdopt)
	m.launchInputsNote = ""
	m.launchInputsScroll = 0
}

// detailOpenGroupMove is detail's "g": it opens the group-move picker.
func (m *Model) detailOpenGroupMove() {
	// R130 part 2 (SPEC §11): the group-move picker, reachable ONLY
	// from inside `i` detail, exactly like "r"/"l" above. Collision
	// checked against list-level g/G (top/bottom, tui.go's own
	// visibleSessionIndices navigation): both are guarded by
	// !m.detail, so there is no dispatch conflict with this case.
	//
	// task 013/D.2: this used to mutate unconditionally with no check
	// at all -- the one site the guard's own doc comment calls out by
	// name as the defect it exists to close. Routed through the same
	// shared guardSessionScopedKey (session_scoped_guard.go) every
	// top-level session-scoped binding now uses, under the synthetic
	// "detail:g" key so it can never collide with the unrelated
	// top-level `g` (jump to first stop).
	if m.guardSessionScopedKey("detail:g") {
		return
	}
	session, _ := m.selectedSession()
	m.movingGroup = true
	m.moveGroupOptions = m.computeAvailableGroups()
	m.moveGroupValue = sessionGroupID(session)
	m.moveGroupNote = ""
	m.resetMoveGroupName()
}

// detailOpenProfileSwitch is detail's "P": it opens the permission-profile
// picker, or reports why it cannot.
func (m *Model) detailOpenProfileSwitch() {
	// Task 007 (SPEC §5/§8): the permission-profile picker, reachable
	// ONLY from inside `i` detail as of this task -- there is no
	// top-level "P" case anymore (it used to sit alongside "r"/"R"/"p"
	// in Model.Update's main switch). Unlike "r"/"l"/"detail:g" above,
	// this reaches no guardSessionScopedKey at all: "P" was removed
	// from sessionScopedKeys outright (session_scoped_guard.go) rather
	// than given a synthetic "detail:P" entry, because updateDetailView
	// is only ever reached with a session already selected -- the
	// top-level "i" case that sets m.detail true only does so after its
	// own guardSessionScopedKey("i") has already refused a header
	// cursor, and m.selected cannot change while m.detail is true
	// (every key routes through this function first). The explicit ok
	// check below is a defensive belt only, mirroring submitRename's
	// own len(m.sessions)==0 guard, never a reachable refusal path in
	// practice.
	session, ok := m.selectedSession()
	if !ok {
		return
	}
	if m.profileSwitch == nil {
		return
	}
	if !m.canSwitchProfile(session) {
		m.setAttachError("Cannot change permission profile: " + session.Agent + " has no permission profile")
		// cure-01-01-2 (R161): the refusal must be visible in THIS same
		// frame even when the detail dialog was already scrolled away
		// from wherever detailBody appends m.attachError (just above the
		// footer legend, tui.go's detailBody) -- jumping to the body's
		// own last page (dialogMaxScroll, the same clamp
		// framedDialogScrollable applies) always lands on that trailing
		// segment, whether or not the content ever overflowed at all.
		m.detailScroll = m.dialogMaxScroll(m.detailBody())
		return
	}
	m.profileSwitching = true
	m.profileSwitchValue = session.PermissionProfile
	m.profileSwitchNote = ""
}

// detailOpenPinChooser is detail's "c": it opens the conversation lock
// chooser, or reports why it cannot.
func (m *Model) detailOpenPinChooser() {
	// Task 008 (SPEC §8/§9.3): the conversation lock chooser (formerly
	// the top-level `p` pin/start-fresh dialog), reachable ONLY from
	// inside `i` detail as of this task, exactly like "P" above --
	// there is no top-level "c" case for this anymore either (the
	// top-level `c` in Model.Update's main switch is the unrelated
	// group-header collapse toggle, task 119/014; the two never
	// collide because m.detail's own dispatch in Update returns
	// through updateDetailView -- this case -- before that switch is
	// ever reached, exactly the same guarantee "g"/"detail:g" already
	// rely on above). Same defensive belt-and-ok-check reasoning as
	// "P": updateDetailView is only ever reached with a session
	// already selected, so this ok check is never actually refused in
	// practice.
	session, ok := m.selectedSession()
	if !ok {
		return
	}
	if m.resumeMode == nil {
		return
	}
	if !m.canPinResume(session) {
		m.setAttachError("Cannot change resume mode: " + session.Agent + " has no conversation id to lock or restart fresh")
		// cure-01-01-2 (R161): same reasoning as canSwitchProfile's
		// refusal above -- jump to the body's own last page so the
		// refusal (appended just above the footer legend) is visible
		// immediately, whatever detailScroll the dialog carried in.
		m.detailScroll = m.dialogMaxScroll(m.detailBody())
		return
	}
	m.pinning = true
	m.pinValue = session.ResumeState
	if m.pinValue == "" {
		m.pinValue = "auto"
	}
	m.pinNote = ""
}

// detailTogglePin is detail's "p": it schedules the sidebar pin toggle.
func (m *Model) detailTogglePin() tea.Cmd {
	// Task 011 (SPEC §11's pin rule, R159's own detail-dialog leg):
	// the sidebar pin toggle, reachable from inside `i` detail exactly
	// like "P"/"c" above, in addition to (never instead of) the
	// top-level `p` binding (tui.go's own case "p", task 010) -- the two
	// never collide for the same reason "c" and the top-level group
	// collapse toggle do not: m.detail's own dispatch in Update returns
	// through updateDetailView before the top-level switch is ever
	// reached. detailBody's own "Pinned:" field (tui.go) reads
	// session.PinnedAt straight from m.sessions, so the still-open dialog
	// reflects the new value the instant the reload this schedules
	// lands (sessionsPinned's own case in Update, tui.go, never touches
	// m.detail). Same defensive belt-and-ok-check reasoning as "P"/"c":
	// updateDetailView is only ever reached with a session already
	// selected, so this ok check is never actually refused in practice.
	// Unlike the top-level `p`, there is no marked-set batch here --
	// detail is single-session scoped, m.marked has nothing to do
	// with it.
	session, ok := m.selectedSession()
	if !ok {
		return nil
	}
	return m.setSessionsPinnedCmd([]string{session.ID}, session.PinnedAt == 0)
}

// updateRenameDialog handles every key while the rename sub-dialog (task
// 013) is open. It is a single free-text field, so §11.4's tab/shift-tab
// field navigation and left/right/space field-cycling have nothing to do
// here (dialogFields' zero value, like detailView/helpView) -- SpaceTypesText
// always reports true, so space is ordinary typed input (a name containing
// a space) rather than the contract's "change a selection", exactly like
// createView's free-text fields already declare for themselves.
func (m Model) updateRenameDialog(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if cmd, handled := applyDialogContract(msg, dialogContract{
		Fields: dialogFields{SpaceTypesText: func() bool { return true }},
		Cancel: func() {
			m.renaming = false
			m.renameEdit, m.renameNote = lineedit.Editor{}, ""
		},
		Submit: m.submitRename,
	}); handled {
		return m, cmd
	}
	// Every editing key, a typed rune and a bracketed paste belong to the
	// shared line editor (§11.11): the opening name is an offered value, so a
	// printable key or a paste replaces it and a caret or editing key accepts
	// it and edits it in place. A key the editor does not own is left alone.
	if isFieldCopyKey(msg) {
		return m.copyFieldText(m.renameEdit.Value(), false), nil
	}
	if edited, ok := m.renameEdit.Update(nameFieldKey(msg)); ok {
		m.renameEdit = edited.Fit(m.renameFieldWidth(), m.renameEditStyle())
	}
	return m, nil
}

// submitRename dispatches the rename sub-dialog's Enter (SPEC §11.4
// submit) through m.renamer (nil when no renamer is wired, e.g. an
// internal/tui-only test model), mutating the caller's local Model in
// place and returning only the resulting tea.Cmd -- the same shape
// submitCreate/submitEnvEdit already use.
func (m *Model) submitRename() tea.Cmd {
	if m.renamer == nil && m.renamePusher == nil {
		m.renameNote = "renaming is unavailable"
		return nil
	}
	if len(m.sessions) == 0 {
		return nil
	}
	session, _ := m.selectedSession()
	sessionID, newName := session.ID, m.renameEdit.Value()
	renamer, pusher := m.renamer, m.renamePusher
	return func() tea.Msg {
		if pusher != nil {
			updated, pushed, err := pusher(context.Background(), sessionID, newName)
			return sessionRenamed{session: updated, err: err, note: pushed.Note}
		}
		updated, err := renamer(context.Background(), sessionID, newName)
		return sessionRenamed{session: updated, err: err}
	}
}

// WithRenamePusher attaches service.Service.RenameAndPush as the rename
// action: the rename plus the push of the new name into a running harness.
// Without it the plain renamer is used and no push is attempted.
func (m Model) WithRenamePusher(pusher func(context.Context, string, string) (store.Session, service.PushResult, error)) Model {
	m.renamePusher = pusher
	return m
}

// pushNoteShown reports whether the rename push note belongs on the footer:
// it is shown only while the row it describes is the selected one.
func (m Model) pushNoteShown() bool {
	if m.pushNote == "" || !m.hasSelectedSession() {
		return false
	}
	session, _ := m.selectedSession()
	return session.ID == m.pushNoteID
}

// renameView renders the rename sub-dialog: a single free-text field
// prefilled with the session's current name, and the on-screen statement
// SPEC §11.4/PRD requirement 31 both require -- the tmux session name is
// NOT changing, deck's display name and tmux's own session name are
// deliberately decoupled -- so the user is told this rather than left to
// discover it later. Task 021: rendered through styledRenameBody, never
// renameBody itself, the same split styledArchiveConfirmBody/
// styledProfileSwitchBody already draw for their own dialogs, so §11.6's
// tokens land at render time without ever being baked into the plain
// string a test or the box's own word-wrap measures.
func (m Model) renameView() string {
	return m.framedDialog(m.styledRenameBody())
}

// renameFieldLabel is the rename field's label; its width is what the field's
// own cells are budgeted against.
const renameFieldLabel = "New name:  "

// renameFieldWidth is the number of cells the rename field has inside the
// dialog's box once its label has been drawn: the editor scrolls within it, so
// the row never wraps.
func (m Model) renameFieldWidth() int {
	w := m.dialogWidth() - 4 - stringWidth(renameFieldLabel)
	if w < 1 {
		w = 1
	}
	return w
}

// renameEditStyle is how the shared editor is drawn here: the clip marks
// follow DECK_ASCII and an offered value carries the theme's selection
// background (none under NO_COLOR).
func (m Model) renameEditStyle() lineedit.Style {
	sel, _ := m.backgroundSGR(theme.Selection)
	return lineedit.Style{ASCII: m.settings.ASCII, Selection: sel}
}

// renameFieldText is the field's drawn value, caret included (the dialog has
// exactly one field, so it is always the focused one).
func (m Model) renameFieldText() string {
	return m.renameEdit.View(m.renameFieldWidth(), m.renameEditStyle())
}

// renameBody builds renameView's text before framedDialog's box-width
// padTrunc touches it, split out for the same reason archiveConfirmBody
// is: a test can assert the exact wording without a terminal-rendering
// concern in between.
func (m Model) renameBody() string {
	session, _ := m.selectedSession()
	var b strings.Builder
	fmt.Fprintf(&b, "Rename %s\n\n", session.Name)
	fmt.Fprintf(&b, "%s\n", m.detailField(renameFieldLabel, m.renameFieldText()))
	fmt.Fprintf(&b, "\nThis changes only the display name. The tmux session stays named\n%q; it is never renamed, so a rename can never move or disturb a\nlive pane's identity.\n", "deck_"+session.Slug)
	b.WriteString("\nType a new name · Enter confirms · Esc cancels\n")
	b.WriteString(textFieldEditKeysLine + "\n")
	if m.renameNote != "" {
		fmt.Fprintf(&b, "\n%s\n", m.renameNote)
	}
	return b.String()
}

// renameFooterKeyTokens is styledRenameBody's own footer vocabulary (task
// 021), the same shape as archiveConfirmFooterKeyTokens: the leading
// token of each key phrase in renameBody's own submit line ("Type a new
// name · Enter confirms · Esc cancels"), used to decide which
// already-wrapped word gets theme.Key instead of theme.Hint.
var renameFooterKeyTokens = map[string]bool{
	"Enter": true,
	"Esc":   true,
}

// renderRenameFieldRow renders the rename sub-dialog's single "New
// name:" field. Unlike detailField (which self-resets each half and is
// explicitly documented there as never composing under a shared
// selection background), this field is the ONE field the rename dialog
// has, so it is always the focused field whenever the dialog is showing
// -- SPEC.md:1355's "focused field carries the same selection treatment a
// selected list row does" therefore applies unconditionally here, the
// same way task 016 applied it to the create modal's currently-focused
// row (renderCreateRowSegments, tui.go). The label/value foregrounds are
// opened via settingsRenderRowOpen (settings.go) -- which opens each
// segment's colour but never closes it -- and the whole composed string
// is wrapped in exactly one bgColorToken(theme.Selection, ...) reset at
// the end; a per-segment colorToken reset would double as clearing that
// outer background the instant the label's own text ended
// (foregroundSGR's own doc comment, theme_color.go), which is why this
// cannot reuse detailField's plain self-resetting halves.
func (m Model) renderRenameFieldRow() string {
	segs := []settingsRowSegment{
		{Text: renameFieldLabel, Tok: theme.Hint},
		{Text: m.renameFieldText(), Tok: theme.Text},
	}
	return m.bgColorToken(theme.Selection, m.settingsRenderRowOpen(segs))
}

// styledRenameBody re-derives renameBody's exact structure -- same
// title/field/explanation/footer/note order -- but colours each finished
// PHYSICAL line rather than the logical one, exactly like
// styledArchiveConfirmBody: every string below is wrapped via
// m.wrapDialogLines FIRST, and only the strings that call already
// returned are ever coloured, so a colour token can never straddle a
// word-wrap boundary wrapDialogLines has not drawn yet. Token mapping is
// SPEC.md:1355: the title in `title`, the New name field via detailField
// (already hint/text, task 022 -- untouched here), the tmux-name
// explanation in `dimmed`, the footer legend's keys in `key` and the rest
// of it in `hint`, and a failed-submit note in `error`.
func (m Model) styledRenameBody() string {
	session, _ := m.selectedSession()
	var out []string
	colorWhole := func(tok theme.Token, line string) {
		for _, l := range m.wrapDialogLines(line) {
			out = append(out, m.colorToken(tok, l))
		}
	}
	colorFooterLine := func(line string) {
		for _, l := range m.wrapDialogLines(line) {
			fields := strings.Fields(l)
			for i, f := range fields {
				if renameFooterKeyTokens[f] {
					fields[i] = m.colorToken(theme.Key, f)
				} else {
					fields[i] = m.colorToken(theme.Hint, f)
				}
			}
			out = append(out, strings.Join(fields, " "))
		}
	}

	colorWhole(theme.Title, fmt.Sprintf("Rename %s", session.Name))
	out = append(out, "")
	out = append(out, m.renderRenameFieldRow())
	out = append(out, "")
	colorWhole(theme.Dimmed, fmt.Sprintf("This changes only the display name. The tmux session stays named\n%q; it is never renamed, so a rename can never move or disturb a\nlive pane's identity.", "deck_"+session.Slug))
	out = append(out, "")
	colorFooterLine("Type a new name · Enter confirms · Esc cancels")
	out = append(out, m.styledTextFieldEditKeys(m.wrapDialogLines)...)
	if m.renameNote != "" {
		out = append(out, "")
		colorWhole(theme.Error, m.renameNote)
	}
	return strings.Join(out, "\n")
}

// moveGroupCycleOptions returns the `g` move picker's full cycle order
// (R130 part 2), mirroring createGroupCycleOptions exactly: every group in
// m.moveGroupOptions (already alphabetical, case-insensitive --
// store.ListGroups' own order), plus the structural default group
// appended last, matching R129's sidebar order (default always sorts
// after every real group, never among them, since it is not a row at all
// -- store.Group's own doc comment).
func (m Model) moveGroupCycleOptions() []store.Group {
	options := make([]store.Group, 0, len(m.moveGroupOptions)+1)
	options = append(options, m.moveGroupOptions...)
	options = append(options, store.Group{ID: 0, Name: "default"})
	options = append(options, store.Group{ID: newGroupOptionID, Name: newGroupOptionLabel})
	return options
}

// moveGroupName resolves id against moveGroupCycleOptions, falling back to
// "default" for 0 or for any id no longer present in the current cycle set
// (e.g. another client deleted the group while this picker was open) --
// SPEC §11's "a group_id that no longer resolves renders under default
// rather than vanishing" applies here exactly as it does to a session row
// (createGroupName's identical precedent).
func (m Model) moveGroupName(id int64) string {
	if id == newGroupOptionID {
		return m.moveGroupPendingLabel()
	}
	for _, g := range m.moveGroupCycleOptions() {
		if g.ID == id {
			return g.Name
		}
	}
	return "default"
}

// updateMoveGroupDialog handles keys while the `g` group-move picker
// (R130 part 2, reachable ONLY from inside the `i` detail dialog) is
// open. It only ever cycles a locally-held candidate group id and, on
// confirmation, persists it through m.groupMover; it never touches any
// other column -- mirroring updateProfileSwitch's identical shape.
func (m Model) updateMoveGroupDialog(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.moveGroupNaming {
		return m.updateMoveGroupName(msg), nil
	}
	options := m.moveGroupCycleOptions()
	cycle := func(delta int) {
		idx := 0
		for i, g := range options {
			if g.ID == m.moveGroupValue {
				idx = i
				break
			}
		}
		idx = (idx + delta + len(options)) % len(options)
		if options[idx].ID == newGroupOptionID {
			m.openMoveGroupName()
			return
		}
		m.moveGroupValue = options[idx].ID
	}
	if cmd, handled := applyDialogContract(msg, dialogContract{
		Fields: dialogFields{Cycle: cycle},
		Cancel: func() {
			m.movingGroup = false
			m.moveGroupNote = ""
		},
		Submit: m.submitGroupMove,
	}); handled {
		return m, cmd
	}
	return m, nil
}

// submitGroupMove dispatches the group-move picker's Enter (SPEC §11.4
// submit) through m.groupMover (nil when no mover is wired, e.g. an
// internal/tui-only test model), mutating the caller's local Model in
// place and returning only the resulting tea.Cmd -- the same shape
// submitRename/submitProfileSwitch already use.
func (m *Model) submitGroupMove() tea.Cmd {
	if m.groupMover == nil {
		m.moveGroupNote = "moving a session's group is unavailable"
		return nil
	}
	if len(m.sessions) == 0 {
		return nil
	}
	session, _ := m.selectedSession()
	sessionID, mover, resolve := session.ID, m.groupMover, m.moveGroupResolver()
	return func() tea.Msg {
		groupID, err := resolve(context.Background())
		if err != nil {
			return sessionGroupMoved{err: err}
		}
		updated, err := mover(context.Background(), sessionID, groupID)
		return sessionGroupMoved{session: updated, err: err}
	}
}

// moveGroupView renders the `g` group-move picker: a single left/right
// cycle field, mirroring profileSwitchView's shape exactly (task 020's
// own precedent for a single-field cycle dialog -- the closest existing
// analog to a move rather than a free-text edit).
func (m Model) moveGroupView() string {
	return m.framedDialog(m.styledMoveGroupBody())
}

// moveGroupBody builds moveGroupView's text before framedDialog's
// box-width padTrunc touches it, split out for the same reason
// profileSwitchBody/renameBody are: a test can assert the exact wording
// without a terminal-rendering concern in between.
func (m Model) moveGroupBody() string {
	session, _ := m.selectedSession()
	help, footer := m.moveGroupFooter()
	var b strings.Builder
	fmt.Fprintf(&b, "Move %s to a different group\n\n", session.Name)
	fmt.Fprintf(&b, "%s\n", m.detailField("Current group: ", sessionGroupLabel(session)))
	fmt.Fprintf(&b, "%s\n", m.detailField(moveGroupRowLabel, m.moveGroupRowValue(m.moveGroupNames())))
	if help != "" {
		fmt.Fprintf(&b, "%s\n", help)
	}
	fmt.Fprintf(&b, "\n%s\n", footer)
	if m.moveGroupNote != "" {
		fmt.Fprintf(&b, "\n%s\n", m.moveGroupNote)
	}
	return b.String()
}

// styledMoveGroupBody re-derives moveGroupBody's exact structure -- same
// title/fields/footer/note order -- but colours each finished PHYSICAL
// line rather than the logical one, exactly like styledProfileSwitchBody:
// every string is wrapped via m.wrapDialogLines FIRST, so a colour token
// can never straddle a word-wrap boundary wrapDialogLines has not drawn
// yet. Token mapping is SPEC.md:1355: the title in `title`, the footer
// legend's keys in `key` and the rest in `hint`, a failed-submit note in
// `error`, and the "New group:" row (the only field this dialog ever lets
// left/right cycle) carrying the same `selection` treatment a selected
// list row does (renderCreateRowSegments, reused verbatim from
// styledProfileSwitchBody's identical precedent) -- the "Current group:"
// row is not a cycle target, so it renders through the ordinary unfocused
// branch of the same helper.
func (m Model) styledMoveGroupBody() string {
	session, _ := m.selectedSession()
	c := &dialogBodyColorer{m: m}
	c.whole(theme.Title, fmt.Sprintf("Move %s to a different group", session.Name))
	c.out = append(c.out, "")
	c.row("Current group: ", sessionGroupLabel(session), false)
	m.styledMoveGroupRows(c)
	_, footer := m.moveGroupFooter()
	c.out = append(c.out, "")
	c.footerLine(footer, cycleConfirmFooterKeyTokens)
	if m.moveGroupNote != "" {
		c.out = append(c.out, "")
		c.whole(theme.Error, m.moveGroupNote)
	}
	return strings.Join(c.out, "\n")
}

// nameFieldKey is a key for a session-name field (rename, create's Name): a
// bracketed paste has its terminal escape sequences removed whole before the
// line editor sees it, because the editor drops only the ESC byte and would
// keep a sequence's parameter text (`[31m`) as part of the name (SPEC §3.2,
// R458). Every other key is returned as it is.
func nameFieldKey(msg tea.KeyMsg) tea.KeyMsg {
	if msg.Paste {
		msg.Runes = []rune(agent.StripEscapes(string(msg.Runes)))
	}
	return msg
}
