// Package tui implements deck's interactive terminal interface.
package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/interactive"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/skill"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/theme"
	"github.com/n-orlov/deck/internal/tmux"
	"github.com/n-orlov/deck/internal/tui/lineedit"
)

// Model is the base session-list screen. Later modal and action work extends
// this model rather than providing a separate command-line interface.
type Model struct {
	store *store.Store
	// deckExecutable is the absolute path of the running deck binary, the
	// one a session's recorded hook executable is compared with (R204c).
	deckExecutable string
	settings       config.Settings
	// configReloader is the §6.5 config/theme poller (nil: polling off);
	// reloaded is the last successfully re-read Settings and reloadErr the
	// last failed re-read. Detection only: R226b applies, R227 guards.
	configReloader *config.Reloader
	reloaded       *config.Settings
	reloadErr      error
	// reloadHeld is a reload that arrived while the settings takeover held an
	// unsaved edit; reloadApplied counts reloads applied to the model.
	reloadHeld    *config.Settings
	reloadApplied int
	sessions      []store.Session
	startupNote   string
	// skillAutoUpdater is the start-up auto-update of the deck skill (R457);
	// skillUpdateNote is the footer note its outcome leaves.
	skillAutoUpdater func() skill.AutoUpdateResult
	skillUpdateNote  string
	// sessionsReloadNote (R140/GH #36) is the RUNTIME counterpart to
	// startupNote: startupNote is set once at construction from tmuxNote
	// (the start-up tmux-missing/too-old note) and never touched again by a
	// reload, while sessionsReloadNote is set fresh on every sessionsLoaded
	// with a non-nil err and cleared on every successful one, so a
	// transient reload failure never sticks around after the next good
	// load and never borrows the start-up note's "tmux unavailable:"
	// prefix or install-tmux line (sessionsReloadBanner below, not
	// startupBanner, renders it).
	sessionsReloadNote string
	help               bool
	creating           bool
	detail             bool
	// helpScroll/detailScroll are task 078's height-bounding fix (requirement
	// 39 residual): the help overlay and `i` detail view are the only
	// widgets on screen while open, so unlike every bounded §11.4 dialog
	// their content can exceed the frame budget (helpText alone is 273
	// lines at 80x24). Rather than truncate, framedDialogScrollable clips to
	// a scrollable window; these hold the window's top line, reset to 0
	// every time the overlay opens (never sticking across a close/reopen,
	// like envReveal). See eventLogScroll below for the event log's own.
	helpScroll   int
	detailScroll int
	// createScroll is task 016's own instance of the same helpScroll/
	// detailScroll pattern above: the create modal's field set can wrap
	// well past the frame budget (framedDialogScrollable's own doc
	// comment measured it at 29 lines untouched, before this task's own
	// theming/candidate-list growth), so PgUp/PgDn (updateCreate) scroll
	// this window instead of the modal ever truncating its own submit
	// line away. Reset to 0 every time `n` opens the modal, same as the
	// other two never sticking across a close/reopen.
	createScroll int
	// createEdits holds the create modal's six text fields (name, cwd, launch
	// args, env, pre-launch, post-destroy) in the shared line editor (§11.11),
	// indexed by the field's own position (createFieldName ... createFieldPostDestroy);
	// the other slots stay unused. The cwd's prefill is an OFFERED value: the
	// editor's own offered flag is what the "(last used)" label and the
	// first-keystroke-replaces rule read.
	createEdits      [createFieldCount]lineedit.Editor
	createAgent      string
	createProfile    string
	createLoginShell bool
	// createEventHook is the create dialog's event_hook_enabled selection;
	// event_hook_events is the text editor at createFieldEventHookEvents.
	createEventHook eventHookMode
	// createProfileTouched is true once the user has cycled the Permission
	// profile field (field 3) itself in the currently open create modal. It
	// gates cycleCreateField's Agent case (field 2): while false, the value
	// showing in createProfile is only ever "whatever defaultCreateProfile
	// picked for the current agent" (steer 017 item 2 / yolo_default), so an
	// agent change must re-run that default for the new agent; once true,
	// the user's own explicit choice is preserved across an agent change
	// (falling back to options[0] only if it becomes unavailable). Reset to
	// false every time the modal opens fresh, alongside createProfile.
	createProfileTouched bool
	// createProfileRequested is the profile the user last cycled the
	// Permission profile field to explicitly (cycleCreateField's field 3),
	// remembered even after a later Agent change degrades it away, so the
	// modal can keep saying WHY the field no longer reads what was asked
	// for (SPEC §5: "Unsupported profiles degrade to the nearest safe one
	// and say so in the row detail rather than silently lying" -- the
	// create modal is where that request is made, so it is where the
	// sentence has to appear). Empty whenever the value showing is a
	// default rather than a request, and reset every time the modal opens
	// fresh alongside createProfileTouched.
	createProfileRequested string
	// createYoloConfirmed once tracked the explicit "y" confirm the yolo
	// double-gate required before create could submit with profile=="yolo"
	// (SPEC §5 pre-steer-017). Steer 017 item 2 removed that confirm --
	// allow_yolo alone gates yolo's availability now -- so this field is
	// gone; see docs/reports/phase3d-214-yolo-degate.md for the removal.
	// createCWDLastUsed is true only when the cwd's offered prefill came from
	// §11.7 recent_cwds history (as opposed to the no-history
	// directory-deck-started-in fallback), driving createFieldRows' "last
	// used" label. The label shows only while the cwd editor is still
	// offering that value (createEdits[createFieldCWD].Offered()).
	createCWDLastUsed bool
	// lastCreateAgent is SPEC.md:1364-1367's persisted "last agent a create
	// actually succeeded with" (state.db's ui_state, never config.toml),
	// read once in New (mirroring layoutMode/sidebarWidth just above it)
	// and kept current in memory thereafter -- shellCreated's success path
	// updates this field directly alongside the async persisting write, so
	// a render path (createFieldRows, the "n" handler) never touches the
	// store itself. "" means no create has ever succeeded yet.
	lastCreateAgent string
	// createAgentLastUsed is true only when the create modal's Agent field
	// was opened on lastCreateAgent (as opposed to defaultCreateAgent's
	// built-in fallback, used when lastCreateAgent is empty, unparseable --
	// N/A here, it is always a bare string -- or no longer present in
	// m.registry().Kinds()), driving createFieldRows' "(last used)" label
	// on the Agent field, exactly as createCWDLastUsed does for cwd.
	// Cleared the moment the Agent field is cycled (case 2 of
	// cycleCreateField), since the value showing is then a deliberate
	// choice, not the remembered one.
	createAgentLastUsed bool
	// createAvailableAgentKinds is task 005/PRD R112's per-open availability
	// set: computed exactly once, on the "n" open path, by calling
	// availableAgentKindsProber (or falling back to m.registry().Kinds()
	// when no prober has been wired -- every constructor before task 006,
	// and any test that never injects one), and then held here unchanged
	// for the life of the open dialog -- never recomputed from a render
	// path such as createView/createFieldRows, exactly as R112 requires.
	// The Agent field's cycle (cycleCreateField case 2) and its row in
	// createFieldRows both read this instead of m.registry().Kinds(), so
	// the modal only ever offers/cycles a kind that was actually available
	// at the moment "n" was pressed.
	createAvailableAgentKinds []string
	// availableAgentKindsProber is the seam (WithAvailableAgentKindsProber)
	// a caller uses to supply real availability as kind-name data -- e.g.
	// cmd/deck wiring service.Service.AvailableKinds (task 006). nil means
	// "no probe wired", in which case computeAvailableAgentKinds falls back
	// to every registered kind, the exact pre-task-005 behaviour.
	availableAgentKindsProber func() []string
	// lastCreateGroupID is R130's persisted "last group a create actually
	// succeeded into" (state.db's ui_state, never config.toml), mirroring
	// lastCreateAgent exactly: read once in New and kept current in memory
	// thereafter -- shellCreated's success path updates this field directly
	// alongside the async persisting write, so a render path never touches
	// the store itself. 0 means either no create has ever targeted a real
	// group, or (GetLastCreateGroup's own degrade) the remembered group has
	// since been deleted -- both read as "default", exactly as
	// pickCreateGroup requires.
	lastCreateGroupID int64
	// createGroupID is the create modal's Group field (R130): a real
	// groups.id, or 0 for the structural default group (sqlite
	// AUTOINCREMENT ids start at 1, so 0 can never collide with a real
	// group). Mirrors createAgent's own value/zero-value split.
	createGroupID int64
	// createGroupLastUsed is createAgentLastUsed's Group-field counterpart:
	// true only when the field was opened on lastCreateGroupID rather than
	// defaulting, driving createFieldRows' "(last used)" label on the Group
	// field. Cleared the moment the Group field is cycled, since the value
	// showing is then a deliberate choice, not the remembered one.
	createGroupLastUsed bool
	// createGroups is R130's per-open Group cycle set (createAvailableAgentKinds'
	// own precedent): every real group, alphabetical (store.ListGroups' own
	// order), fetched once on the "n" open path and held unchanged for the
	// life of the open dialog -- never re-queried from a render path such as
	// createFieldRows. The structural default group is NOT included here; it
	// is appended by createGroupCycleOptions instead, since it is not a real
	// row (store.Group's own doc comment).
	createGroups []store.Group
	// createGroupNaming is true while the Group field's inline name input is
	// open (R452), createGroupEdit is that input and createGroupNew the name
	// accepted from it, held until the dialog is confirmed.
	createGroupNaming bool
	createGroupEdit   lineedit.Editor
	createGroupNew    string
	// createCWDRecents is the §11.7 recent_cwds snapshot the cwd field is
	// currently cycling through (task 009), fetched once when Ctrl+P/Ctrl+N
	// (task 025) first starts a cycle rather than re-queried on every
	// keypress, so the list a user is cycling through cannot change under
	// them mid-cycle. nil while not cycling.
	createCWDRecents []store.RecentCwd
	// createCWDRecentIndex is the 0-based position within createCWDRecents
	// the field currently shows (rendered 1-based as "recent N/M"), or -1
	// while not cycling at all -- neither an untouched prefill nor a
	// cycled recent entry, just whatever the user has typed (task 009).
	createCWDRecentIndex int
	// createCWDPreCycleEdit snapshots the cwd field's editor from the moment
	// before the first "Ctrl+P" started a cycle, so pressing "Ctrl+N" back
	// past the most recent entry restores exactly what was there -- the
	// offered §11.7 prefill (and so its "last used" label), or whatever the
	// user had already typed, caret included -- rather than leaving the field
	// on recents[0] or blanking it.
	createCWDPreCycleEdit lineedit.Editor
	// createCWDCandidates is task 012's bash-completion-contract listing
	// branch: non-nil only while tab has reached the longest common prefix
	// among the segment's directory matches and at least two still remain
	// (it cannot advance the text any further), so the user picks one
	// explicitly instead of a right-arrow ghost guessing among them (task
	// 011's reasoning against ghosting an ambiguous match applies here
	// too). nil whenever the list is closed -- not open, or just closed by
	// any edit, field change, selection or esc.
	createCWDCandidates []string
	// createCWDCandidateIndex is the 0-based highlighted entry within
	// createCWDCandidates, moved by up/down while the list is open (which
	// suspends the field's own §11.7 recent_cwds cycling for as long as
	// the list is open, exactly as it is already suspended while an
	// ambiguous-match count or a ghost is shown instead).
	createCWDCandidateIndex int
	createField             int
	createError             string
	create                  func(context.Context, service.ShellCreateInput) (store.Session, error)
	createAgentSession      func(context.Context, service.AgentCreateInput) (store.Session, error)
	attach                  func(context.Context, string) (*exec.Cmd, error)
	kill                    func(context.Context, store.Session) error
	acknowledge             func(context.Context, string, store.StatusEpisode) error
	// markSeen is engagement's write (R321, engagement.go); engagement is its shared cell.
	markSeen func(context.Context, string, store.StatusEpisode) (bool, error)
	// markViewed is the R325 viewing write (viewed.go).
	markViewed func(context.Context, string) (bool, error)
	// attachSample is the full-attach engagement watcher's read (R321,
	// attach_engagement.go); WithTmuxClient wires it. Nil runs `a` unwatched.
	attachSample attachSampler
	// attachOutput feeds the output clock during a full attach
	// (WithAttachOutputObserver).
	attachOutput func(context.Context, store.Session) error
	engagement   *engagementState
	reconcile    func(context.Context) error
	// reconciling is true while a tick's reconcile pass is in flight
	// (onReconcileTick).
	reconciling bool
	resume      func(context.Context, string) (store.Session, service.ResumeOutcome, error)
	// restart is task 022's `R` (SPEC §6.2/§6.3): kills the selected
	// session's live pane if one exists and relaunches it with the
	// adapter's resume argv (same conversation id, never a fresh one),
	// clearing env_dirty on success -- the only path that ever applies a
	// pending `e`-editor edit to an already-running process. nil means
	// restarting is unavailable.
	restart func(context.Context, string) (store.Session, service.ResumeOutcome, error)
	// inject is task 023's "inject instead" alternative to restart, offered
	// only for a shell session: it exports the keys changed since env_dirty
	// was last cleared straight into the live, already-running pane's shell
	// (never killing or relaunching it) and clears env_dirty the same way a
	// successful restart does. nil means injecting is unavailable.
	inject func(context.Context, string) (store.Session, []string, error)
	// restartChoosing is true while the `R` restart/inject-instead choice
	// (task 023, shell sessions only) is open; restartChoiceValue is the
	// locally-held candidate ("restart" or "inject"), defaulting to
	// "restart" so an already-existing R workflow needs only one extra
	// Enter to keep behaving exactly as before task 023.
	restartChoosing    bool
	restartChoiceValue string
	restartChoiceNote  string
	// deleteSvc is task 105's `dd` submit path: it kills the selected
	// session's live pane if one exists (never touching its cwd or
	// conversation id/transcript) and then tombstones the row
	// (store.SoftDeleteSession) so it disappears from ListSessions
	// immediately, restorable within task 106's grace window. nil means
	// deleting is unavailable and submitting states so rather than
	// silently doing nothing.
	deleteSvc func(context.Context, store.Session) error
	// restoreSvc is task 106's `u` undo for a completed dd: it clears the
	// tombstone (store.RestoreSession) so the row returns to ListSessions.
	// nil means restoring is unavailable and u is a no-op, exactly like
	// undoSessionID being empty makes u a no-op for the kill-undo path.
	restoreSvc func(context.Context, string) (store.Session, error)
	// reapSvc is task 106's DECK_DELETE_GRACE_MS expiry: it permanently
	// removes a tombstoned row that was never restored
	// (store.ReapSession). nil means the grace-window tick simply clears
	// the toast without reaping -- see deleteGraceExpired.
	reapSvc func(context.Context, string) error
	// purgeSvc is task 110's non-default "purge conversation" choice inside
	// the dd confirm dialog: it deletes exactly the path already resolved
	// by the dialog itself via the session's own adapter's declared
	// TranscriptPaths (task 109) -- it never resolves a path on its own and
	// is never called with an empty one. nil means purging is unavailable;
	// submitting with purge chosen then reports so rather than silently
	// deleting nothing while claiming success.
	purgeSvc func(context.Context, string) error
	// archiveSvc is task 111's `A` submit path (SPEC requirement 27): it
	// kills the selected session's live pane first if one exists (offering
	// "kill and archive" as one action rather than refusing), then sets
	// archived_at (store.ArchiveSession) -- a flag, never a status, so the
	// row keeps whatever Status it ends up with. nil means archiving is
	// unavailable and submitting states so rather than silently doing
	// nothing.
	archiveSvc func(context.Context, store.Session) error
	// unarchiveSvc is R71's `U` (SPEC.md:323-332, issue #8): the reverse of
	// archiveSvc above, clearing archived_at (store.UnarchiveSession via
	// service.Unarchive) so the row returns to ListSessions' default view.
	// It never resumes or relaunches anything -- a row killed on its way
	// into the archive comes back stopped, exactly as restoreSvc's undo of
	// a dd never un-kills the pane it killed. nil means unarchiving is
	// unavailable and `U` says so rather than silently doing nothing.
	unarchiveSvc func(context.Context, string) (store.Session, error)
	// archiveHookReporter/deleteHookReporter are task 042's message-
	// carrying teardown seam (findings §1): an optional pair of functions
	// with the SAME real signature service.Service.Archive/Delete
	// themselves expose -- (string, error), the second return being
	// runPostDestroy's own hook-failure message -- rather than
	// archiveSvc/deleteSvc's action-only (context.Context, store.Session)
	// error shape above, which is kept unchanged for every existing
	// caller and test. When set (WithTeardownHookReporters), the matching
	// dialog's own submit calls the reporter INSTEAD of archiveSvc/
	// deleteSvc to perform the action, and a non-empty message becomes
	// teardownHookNote below. nil (the zero value: every pre-existing
	// constructor and unit test) means archiveSvc/deleteSvc perform the
	// action exactly as before task 042 and no hook-failure toast is ever
	// shown.
	archiveHookReporter func(context.Context, store.Session) (string, error)
	deleteHookReporter  func(context.Context, store.Session) (string, error)
	// teardownHookNote/teardownHookNoteGeneration are that message's own
	// transient toast, on DECK_UNDO_MS and generation-tied exactly like
	// archiveUndoneRebuildNote above: raised by a successful A/dd submit
	// whose reporter reported a non-empty hook-failure message, cleared by
	// its own tick (teardownHookNoteExpired). It reverses nothing itself,
	// so it offers no key -- see teardownHookNoteLines.
	teardownHookNote           string
	teardownHookNoteGeneration int
	// footerNoteStamp/footerNoteClock order the footer slot's sources by
	// when each was last set (footer_note.go), so the newest wins when
	// several are set. Update stamps them; nothing else writes them.
	footerNoteStamp [footerNoteSourceCount]uint64
	footerNoteClock uint64
	// footerNoteSets counts every non-empty assignment to the four plain-text
	// sources (attachError, resumeNote, selectionCopyNote, fieldCopyNote)
	// through their setters, so a note set again with the same text still
	// counts as renewed and becomes the newest (footerNoteRenewal).
	footerNoteSets [footerNoteSourceCount]int

	// updateSrc and updateInd are the update indicator's wiring and state
	// (update_indicator.go, R298).
	updateSrc updateSource
	updateInd updateIndicator
	// updateRecheckAfter replaces the recheck tick's delay
	// (updateRecheckDelay) in a test; nil in production.
	updateRecheckAfter func() time.Duration
	// updateInstall and updateConfirming are R299's ctrl+u flow: the verified
	// update to run, and the confirmation dialog that gates it
	// (update_install.go).
	updateInstall    updateInstaller
	updateConfirming bool
	// updateImmPlan is what the open ctrl+u confirmation told the user about
	// the release's immutability (upd.ImmutableReported / Required /
	// Refused), set when the dialog opened (#104).
	updateImmPlan string
	// updateMirror: the release source the dialog opened for is a
	// DECK_UPDATE_URL mirror (no release API), set with updateImmPlan.
	updateMirror bool
	// pendingDelete is true for exactly one keypress after a lone `d`
	// (SPEC's dd chord): a second `d` opens deleteConfirming; ANY other
	// key (including Esc) clears pendingDelete without performing any
	// destructive action -- the pending indicator itself never touches
	// the store.
	pendingDelete bool
	// deleteConfirming is true while the second `d`'s confirm dialog is
	// open; deleteNote surfaces a failed submit (mirrors pinNote/
	// profileSwitchNote's existing shape) without closing the dialog.
	deleteConfirming bool
	deleteNote       string
	// deleteScroll is task 018's own instance of the same createScroll/
	// envScroll pattern: framedDialogScrollable's viewport offset for the
	// bulk `dd` confirm (bulkDeleteConfirmBody), whose marked-session list
	// can push the dialog past the frame budget the same way the create
	// modal and env editor already can (framedDialogScrollable's own doc
	// comment names "a bulk dd confirm over ~13+ marks" explicitly).
	// PgUp/PgDn (updateBulkDeleteConfirm) move it; every dd that opens the
	// confirm dialog resets it to 0, single-session or marked-set alike, so
	// a reopen never starts scrolled from wherever a previous visit left
	// off. The single-session delete/purge confirm does not yet render
	// through framedDialogScrollable (task 019), but resetting this here
	// unconditionally costs nothing and leaves it ready for that pass.
	deleteScroll int
	// deletePurgeValue is task 110's non-default "purge conversation"
	// choice inside the dd confirm dialog (never offered anywhere else,
	// never default): left/right cycles deletePurgeOptions, reset to
	// "keep" every time the dialog opens. deletePurgePath/deletePurgeOK
	// are resolved once, at that same moment, via the selected session's
	// own adapter's declared TranscriptPaths (task 109) -- never guessed,
	// never re-derived from anything the dialog renders.
	deletePurgeValue string
	deletePurgePath  string
	deletePurgeOK    bool
	// bulkDeletePurgeValue is the same non-default "purge conversation"
	// choice (task 110), offered a second time inside the shared §9.2 bulk
	// `dd` confirm (cure-01-05, R131/SPEC §11): left/right cycles the same
	// deletePurgeOptions, reset to "keep" every time the bulk confirm opens
	// (both the ordinary mark-set path and R131's destructive group-delete
	// hand-off). Unlike the single-session trio above there is no one path
	// to cache -- a batch purge resolves each eligible session's own
	// declared transcript independently, at submit time, via the same
	// transcriptPathFor/purgeSvc seam -- so this is the only field the bulk
	// dialog needs to remember between renders.
	bulkDeletePurgeValue string
	// archiveConfirming is R72's `A` confirm dialog (issue #10,
	// SPEC.md:752): `A` writes NOTHING on the keypress -- it only opens
	// this dialog, and the dialog's own Enter is the first thing that ever
	// reaches archiveSvc, so the kill a live row's archive performs is
	// never a single unconfirmed keystroke (`a`, attach, is one Shift
	// away). archiveNote surfaces a failed submit without closing the
	// dialog, exactly as deleteNote does above. Modelled on
	// deleteConfirming throughout: same dialog contract
	// (applyDialogContract), same suppression of the bare-letter keymap and
	// of the mouse while it is open.
	archiveConfirming bool
	archiveNote       string
	profileSwitch     func(context.Context, string, string) (store.Session, error)
	// selected is the sidebar cursor (task 012/D.1): a sidebarCursor, never
	// a bare int, since it can now rest on a group header as well as a
	// session row -- see sidebarCursor's own doc comment (group.go) for why
	// that type deliberately has no bare-int session-index field. Its zero
	// value (rowCursor(0)) matches the old bare-int field's own zero value,
	// so every fixture that never sets this explicitly keeps selecting row
	// 0 exactly as before.
	selected sidebarCursor
	// selectedByUser (cure-01-01-3, R137/R136/SPEC §11) is set the moment
	// setSelection runs -- the ONE seam every deliberate selection gesture
	// (up/down, PgUp/PgDn, space, `c`/left/right, `g`/`G`, both `/` filter
	// paths, and a sidebar mouse click) assigns m.selected through -- and
	// never cleared again for the life of the model. It exists only to
	// tell a header the zero-value cursor's own automatic startup
	// promotion landed on (selectedByUser still false: nobody has ever
	// navigated) apart from a header the user explicitly walked onto,
	// including one navigated to while the WHOLE sidebar was still
	// header-only. selectVisibleStopAfterReload's hadNoSessionsAtAll
	// promotion (tui.go's sessionsLoaded case) is gated on
	// !selectedByUser so it only ever fires for the automatic case it was
	// built for (TestCure0105FirstSessionUnderHeaderOnlyLoadFollowsSelection)
	// and never steals a header the user deliberately selected
	// (TestReview132ExplicitHeaderOnEmptySidebarSurvivesBackgroundArrival,
	// fail-before 10c5021: "background arrival stole explicitly navigated
	// header on header-only sidebar"). Never persisted (ui_state or
	// otherwise) -- purely in-memory for this run's Model, matching every
	// other in-flight cursor state.
	selectedByUser bool
	// pendingSelectSessionID is requirement 52's one-shot "select the
	// session I just created" intent: submitCreate's shellCreated success
	// path (below) records the new session's id here rather than acting
	// immediately, since the id does not exist in m.sessions until the
	// sessionsLoaded that follows lands. The FIRST sessionsLoaded whose
	// (filtered) m.sessions contains this id selects that row by id --
	// never by index, since attention order can place a brand-new session
	// anywhere -- scrolls it into view, and clears this field so a later
	// sessionsLoaded never re-steals a selection the user has since moved
	// (one-shot). A filter query that excludes the new session leaves both
	// the selection and the query untouched and simply leaves this field
	// set, waiting for a load where the id is visible; if the id never
	// appears at all (session immediately gone), the field is harmlessly
	// left set forever rather than panicking or forcing a selection.
	pendingSelectSessionID string
	// pendingAutoEnterSessionID/pendingAutoEnterTicks are GH #52's
	// auto-enter intent (SPEC §11's newly-created bullet, §9.1): the id of
	// a session this client just created from `n` or brought back with
	// `r`/`R`, which it will enter the interactive preview on once it is
	// selected and its pane is live, and how many previewTicks that wait
	// has left. Armed only when [ui] attach_on_new (create) or
	// [ui] attach_on_resume (resume/restart) is on, cancelled by any key or
	// mouse report, consumed by the one attempt it makes -- see
	// auto_enter.go. In-memory on this Model only, so no other client ever
	// acts on it.
	pendingAutoEnterSessionID string
	pendingAutoEnterTicks     int
	// startCWD is the directory deck itself was started in (os.Getwd() at
	// New(), best-effort -- "" on error), used to prefill the create
	// modal's cwd field when §11.7's recent_cwds history is empty.
	startCWD string
	// collapsedGroups is keyed by group id (task 013/R129 part 3, sessionGroupID),
	// never by display name -- 0 is the implicit default group's sentinel id.
	collapsedGroups map[int64]bool
	attachError     string
	// entryRefusal is SPEC §11.9/R143's (GH #38) refusal state: task 007
	// replaces every entry-refusal use of attachError above with this --
	// see entry_refusal.go for the type, the seven reason kinds and the
	// banner it renders over the preview instead of a footer line.
	// attachError itself is untouched for every OTHER footer note (Cannot
	// kill/archive/restart/..., which R143 never claims).
	entryRefusal entryRefusalState
	// entryRefusalGeneration is cure-01-02-3's (R143/R148, SPEC §11.9) own
	// monotonic counter: setEntryRefusal (entry_refusal.go) increments it
	// and stamps the NEW value onto entryRefusal.generation every time a
	// refusal is set, never on clear. capturePreview stamps each outgoing
	// previewCaptured command with whatever generation is current at the
	// moment the tmux call is ISSUED, so a reply that lands after a fresh
	// refusal has since superseded it (or after the same refusal has since
	// been cleared and re-set for the same session) carries a generation
	// strictly less than m.entryRefusal.generation by the time it arrives
	// -- exactly the signal clearEntryRefusalIfPreviewLive needs to refuse
	// a stale, pre-refusal (or pre-supersession) capture the chance to
	// dismiss a banner it never actually observed the reason for.
	entryRefusalGeneration int
	resumeNote             string
	// selectionCopyNote is the drag-to-copy success counterpart to
	// attachError's failure message (task 207, steering 018's "adjacent"
	// item): commitInteractiveSelection sets it on a successful
	// SetSelectionBuffer write, naming what was copied and that it went to
	// deck's own tmux buffer, and clears it on every other outcome (a
	// failed copy, a click that commits nothing, or the next press) so a
	// stale confirmation from an earlier drag never lingers over a later
	// one.
	selectionCopyNote string
	// fieldCopyNote is alt+w's (R180) outcome -- the same confirmation a drag
	// gives, or the reason nothing was copied (a masked secret, an empty
	// field, a failed tmux write). Every key clears it before anything acts on
	// the key, so it lives exactly until the next keypress; dialogs, the main
	// view and the settings footer each draw it.
	fieldCopyNote string
	// bookmarkChord is true for exactly one key after Alt+M (R275, only with
	// the bookmarks setting on); bookmarkNote is the one-line footer status
	// of the last bookmark key, cleared by the next key.
	bookmarkChord bool
	// bookmarkChordIn is the chord state the CURRENT key found pending:
	// onKeyMsg moves bookmarkChord into it (clearing
	// bookmarkChord) before any layer runs, so every key cancels a pending
	// chord whichever layer consumes it, and only the bookmark layers read it.
	bookmarkChordIn bool
	// bookmarkChordFor is the session Alt+M started on and bookmarkChordForIn
	// is that identity as the CURRENT key found it pending (moved exactly as
	// bookmarkChord is). Delete clears this session's slots, never whatever a
	// reload has since selected (R286).
	bookmarkChordFor, bookmarkChordForIn bookmarkChordTarget
	bookmarkNote                         string
	// bookmarkSlots is the slot table of one frame's sidebar render
	// (session id -> slots held), loaded by sidebarEntries on its own copy of
	// the model and never kept; nil while the bookmarks setting is off.
	bookmarkSlots map[string][]int
	// undoSessionID/undoSessionName track the session killed by the most
	// recent x, so u can undo it (requirement 22) within DECK_UNDO_MS
	// without depending on it still being the current selection -- "undo"
	// undoes the last kill, not "whatever row happens to be selected".
	// undoGeneration invalidates a stale undoExpired tick left over from an
	// earlier kill/undo cycle once a newer one has started or been undone.
	undoSessionID   string
	undoSessionName string
	undoGeneration  int
	// deleteUndoSessionID/deleteUndoSessionName/deleteUndoGeneration mirror
	// undoSessionID/undoSessionName/undoGeneration exactly (task 106), but
	// track a successful dd delete's own DECK_DELETE_GRACE_MS window rather
	// than x's DECK_UNDO_MS one. They are kept independent trackers, never
	// merged with the trio above: dd's internal kill step never emits
	// sessionKilled, so the two undo windows never contend for the same
	// session at once, and u below checks the kill-undo trio first, falling
	// back to this one only when it is empty.
	deleteUndoSessionID   string
	deleteUndoSessionName string
	deleteUndoGeneration  int
	// marked is task 112's `m` mark set (requirement 28), keyed by session
	// id rather than any index or visual position -- a re-sort
	// (attention.go, run on every loadSessions) or a re-group
	// (collapsedGroups, group.go) never moves the underlying data this map
	// keys off, so the set survives either without any special-case code.
	// x and dd consult it FIRST (via markedSessions(), which resolves it
	// through visualOrder() in the sidebar's own painted order, never
	// index arithmetic): non-empty means "act on the whole batch", empty
	// means the pre-existing single-selected-row behaviour. It clears on
	// that action (kill fires immediately; delete clears it the instant
	// the confirm dialog is submitted, before the async kill/tombstone
	// step even runs) and on a plain Esc at the top level.
	marked map[string]bool
	// batchUndoSessionIDs/batchUndoGeneration mirror undoSessionID/
	// undoGeneration exactly, but hold every session ID a marked-set `x`
	// just killed, so a single `u` undoes the WHOLE batch in one action
	// rather than leaving N separate single-session windows the operator
	// would have to undo one press at a time. Never merged with
	// undoSessionID: a plain unmarked x always uses that trio instead, and
	// u below checks undoSessionID first, falling back to this one only
	// when it is empty.
	batchUndoSessionIDs []string
	batchUndoGeneration int
	// batchDeleteUndoSessionIDs/batchDeleteUndoGeneration mirror
	// deleteUndoSessionID/deleteUndoGeneration exactly, for a marked-set
	// dd's own DECK_DELETE_GRACE_MS window, covering every session that
	// dd's bulk submit tombstoned in one shared window rather than N.
	batchDeleteUndoSessionIDs []string
	batchDeleteUndoGeneration int
	// archiveUndoSessionID/archiveUndoSessionName/archiveUndoGeneration are
	// R72's THIRD undo trio (issue #10, SPEC.md:752 "On success a toast says
	// what happened, with `u` to undo"), mirroring the kill trio
	// (undoSessionID, above) and the delete trio (deleteUndoSessionID, above)
	// field for field and generation-tie for generation-tie. Kept a separate
	// tracker rather than merged into either: an archive's undo is
	// UnarchiveSession (R71's `U` service, clearing archived_at), not a
	// resume and not a tombstone restore, so a merged trio would have to
	// guess which reversal a given id wants. It runs on DECK_UNDO_MS, x's
	// window rather than dd's grace window, because nothing is reaped when it
	// expires -- expiry only takes the toast away, exactly as x's does.
	// archiveUndoSessionName is recorded for symmetry with its two siblings
	// and is deliberately NOT rendered in the toast (see
	// archiveUndoNoteLines).
	archiveUndoSessionID   string
	archiveUndoSessionName string
	archiveUndoGeneration  int
	// archiveUndoKilled records whether the archive this window undoes also
	// killed a live pane (the row's status was not "stopped" when the confirm
	// was submitted), so the toast can say what actually happened without
	// re-reading a row that has since left the default list.
	archiveUndoKilled bool
	// archiveUndoHookRan records whether the archive this window undoes also
	// ran a post_destroy teardown hook (SPEC §9.2: the session's own hook, the
	// global config.toml one, or both), captured at archive time from the row
	// the dialog named plus m.settings.PostDestroy. It exists only so the undo
	// itself can say what SPEC.md:508 and help's own Hooks section promise --
	// the row comes back stopped and the NEXT `r` rebuilds whatever that hook
	// released -- without re-reading a row that has since left the list, and
	// without claiming a rebuild when no teardown hook ever ran.
	archiveUndoHookRan bool
	// archiveUndoneRebuildNote/archiveUndoneRebuildGeneration are that
	// promise's own transient toast: raised when an archive undo (`u`)
	// succeeds for an archive whose post_destroy ran, cleared by the
	// generation-guarded [ui] note_timeout tick (footerNoteExpired). It
	// reverses nothing itself, so it offers no key.
	archiveUndoneRebuildNote       bool
	archiveUndoneRebuildGeneration int
	profileSwitching               bool
	profileSwitchValue             string
	profileSwitchNote              string
	// profileSwitchYoloOK once tracked P's own yolo confirm keystroke,
	// mirroring createYoloConfirmed above; removed by the same steer 017
	// item 2 change.
	resumeMode func(context.Context, string, string) (store.Session, error)
	pinning    bool
	pinValue   string
	pinNote    string
	// renamer is task 013's `i`-dialog-only rename action (SPEC §11.4, PRD
	// requirement 31, I-8): it persists a new display name for the
	// selected session and never touches its live tmux session -- deck's
	// display name and tmux's session name are decoupled by
	// service.Rename/store.RenameSession itself (never writes `slug`), not
	// merely by this dialog choosing not to ask. nil means renaming is
	// unavailable and submitting states so rather than silently doing
	// nothing.
	renamer func(context.Context, string, string) (store.Session, error)
	// renamePusher, when set by WithRenamePusher, replaces renamer: the same
	// rename, plus the push of the new name into a running harness (SPEC §8
	// "Pushing a rename"). pushNote is the footer note naming why a push was
	// refused or failed, shown while pushNoteID stays selected and until the
	// next list-mode key.
	renamePusher func(context.Context, string, string) (store.Session, service.PushResult, error)
	pushNote     string
	pushNoteID   string
	// renaming is true while the rename sub-dialog (reachable ONLY from
	// inside the `i` detail dialog, never as a top-level key) is open;
	// m.detail stays true underneath it the whole time, so cancelling or
	// submitting a rename returns to detailView, not the main list.
	// renameEdit is the locally-held candidate name in the shared line
	// editor (§11.11), opened on the session's current name as an offered
	// value: a printable key or a paste replaces it, a caret or editing key
	// accepts it and edits it in place.
	renaming   bool
	renameEdit lineedit.Editor
	renameNote string
	// launchInputsSetter is task 023's `i`-dialog-only launch-inputs editor
	// action (SPEC §6.2/§11.4, PRD R108): it persists the four editable
	// launch inputs (pre_launch, post_destroy, launch_args, login_shell)
	// and marks the row launch_dirty -- store.Store.SetLaunchInputs is the
	// mutator underneath it, never touching agent/cwd/slug/captured_path.
	// nil means editing is unavailable and submitting states so rather
	// than silently doing nothing, exactly like renamer/setSessionEnv.
	launchInputsSetter func(context.Context, string, string, string, []string, bool) (store.Session, error)
	// launchInputsEditing is true while the launch-inputs editor
	// (reachable ONLY from inside the `i` detail dialog, never as a
	// top-level key -- see updateDetailView) is open; m.detail stays true
	// underneath it the whole time, mirroring m.renaming exactly.
	// launchInputsField is the currently focused field, 0-3 in
	// launchInputsFieldRows' own order. The three text fields
	// (launchInputsEdits, one shared line editor each, §11.11) hold exactly
	// what was typed, verbatim -- the two hook commands are deliberately never run
	// through maskEnvValue or any other masking, since SPEC §6.4/§11.4 are
	// explicit that they are commands, not secret values.
	// launchInputsLoginShell is the fourth field, toggled by left/right/
	// space rather than typed. launchInputsNote is a validation error (bad
	// launch_args JSON) or a failed-submit message, retained with the
	// fields exactly as typed so nothing is lost. launchInputsScroll is
	// this dialog's own PgUp/PgDn viewport offset (updateLaunchInputsDialog),
	// reset to 0 every time `l` opens it fresh.
	launchInputsEditing    bool
	launchInputsField      int
	launchInputsEdits      [launchInputsTextFieldCount]lineedit.Editor
	launchInputsLoginShell bool
	// launchInputsEventHook is the fifth field, event_hook_enabled (cycled);
	// the sixth, event_hook_events, is the text editor at its own index.
	launchInputsEventHook eventHookMode
	// launchInputsAdopt is the seventh field, the harness-name adoption
	// override (cycled like the event hook); adoptSetter stores it.
	launchInputsAdopt eventHookMode
	adoptSetter       func(context.Context, string, *bool) (store.Session, error)
	// eventHookSetter stores the session's own event-hook controls
	// (WithEventHookSetter); it never sets a dirty flag.
	eventHookSetter    func(context.Context, string, *bool, []string) (store.Session, error)
	launchInputsNote   string
	launchInputsScroll int
	// groupMover is R130 part 2's `i`-dialog-only `g` move-group action
	// (SPEC §11): service.Service.SetSessionGroup, which moves ONE session
	// into a different group or back to the structural default. nil means
	// moving is unavailable and submitting states so rather than silently
	// doing nothing, exactly like renamer/launchInputsSetter.
	groupMover func(context.Context, string, int64) (store.Session, error)
	// movingGroup is true while the `g` group-move picker (reachable ONLY
	// from inside the `i` detail dialog, never as a top-level key -- see
	// updateDetailView) is open; m.detail stays true underneath it the
	// whole time, mirroring m.renaming/m.launchInputsEditing exactly.
	// moveGroupOptions is this open's own snapshot of the available
	// groups (computeAvailableGroups' own precedent -- fetched once when
	// `g` opens the picker, never re-queried from a render path), always
	// followed by the structural default group via moveGroupCycleOptions,
	// never included in this slice itself (store.Group's own doc comment
	// on why the default is not a row). moveGroupValue is the locally-held
	// candidate group id the picker is cycling through, prefilled with the
	// session's CURRENT group id. moveGroupNote is a failed-submit message.
	movingGroup      bool
	moveGroupOptions []store.Group
	moveGroupValue   int64
	moveGroupNote    string
	// moveGroupNaming is true while the picker's "+ new group…" name input is
	// open (R453), moveGroupEdit is that input and moveGroupNew the name
	// accepted from it, held until the picker is confirmed.
	moveGroupNaming bool
	moveGroupEdit   lineedit.Editor
	moveGroupNew    string
	// envEditing is task 020's `e` env editor (SPEC §6.1/§6.3): a listing
	// of the selected session's effective environment, one row per key,
	// naming which layer (server env, captured_path, config [env], session
	// env) supplied the value actually in force. envCursor selects a row;
	// enter on it opens envEditKey/envEditValue (task 021's write path --
	// non-empty envEditKey means a value is being typed right now). Esc
	// while typing cancels only that edit; esc otherwise closes the whole
	// dialog, changing nothing further. setSessionEnv persists a committed
	// edit (env_dirty, tmux mirror); nil means editing is unavailable and
	// submitting states so rather than silently doing nothing.
	envEditing bool
	envCursor  int
	envEditKey string
	// envEdit is the value being typed, in the shared line editor (§11.11):
	// enter opens it on the row's current value as an offered value, so a
	// printable key or a paste replaces it and a caret or editing key accepts
	// it and edits it in place (see updateEnvDialog).
	envEdit lineedit.Editor
	envNote string
	// envReveal is task 010's per-view explicit reveal toggle (SPEC §6.4,
	// requirement 21): false (the default every time the dialog opens, per
	// "r" below) masks every secret-shaped row's value via maskEnvValue;
	// "r" while browsing (not mid-edit) flips it back off, never sticking
	// across a close/reopen of the dialog.
	envReveal bool

	// createEnvReveal is the create modal's own per-view reveal toggle for
	// its Env field (SPEC §6.4; Ctrl+R on that field). It is false whenever
	// the modal opens.
	createEnvReveal bool
	// envScroll is task 017's own instance of the same createScroll/
	// helpScroll pattern: framedDialogScrollable's viewport offset once
	// the resolved-key list (task 014's height probe: from 16 resolved
	// keys up) pushes the dialog past the frame budget. PgUp/PgDn
	// (updateEnvDialog) move it; opening the dialog always resets it to 0
	// so a reopen never starts scrolled from wherever a previous visit
	// left off.
	envScroll     int
	setSessionEnv func(context.Context, string, string, string) (store.Session, error)
	// eventLogOpen is task 124's `E` event log (SPEC §12/requirement 32,
	// I-9): a read-only, newest-first listing of store.Event rows across
	// every session, each payload run through maskEventPayload -- the same
	// task 010 isSecretShapedKey/maskedSecretPlaceholder predicate the `e`
	// env editor uses -- so a payload that happens to carry a secret-shaped
	// key's value is never shown in the clear here either. There is
	// nothing to submit or cycle (like detailView/helpView); Esc is its
	// only interaction. eventLogScroll is task 078's height-bounding fix
	// (requirement 39 residual, see helpScroll's own comment above), reset
	// to 0 every time `E` opens the log.
	eventLogOpen   bool
	eventLogScroll int
	// eventLogRows/eventLogErr are R61's (steer 3e-001 §6.3) in-memory copy
	// of loadEventLog's ListEvents result: populated exactly once, by the
	// tea.Cmd the "E" key handler dispatches when the dialog opens, and
	// read by eventLogBody/View() -- never re-fetched from m.store while
	// the dialog stays open, no matter how many reconcileTick/previewTick
	// messages land in the meantime. Both reset to zero value the same
	// place eventLogScroll resets, so a reopen never shows a stale error
	// or a stale row set from a previous visit.
	eventLogRows []store.Event
	eventLogErr  error
	// detailDroppedHookSessionID/detailDroppedHookFound/detailDroppedHookEvent
	// are the `i` detail dialog's own R61 (steer 3e-001 §6.3) in-memory copy
	// of loadDetailDroppedHook's LastAlarmingDroppedHook result (R90/task 033).
	// detailDroppedHookSessionID is set to the session's id the moment "i"
	// opens the dialog and dispatches loadDetailDroppedHook for it -- both a
	// pending marker (detailDroppedHookFound stays false until a reply
	// arrives) and, once the matching detailDroppedHookLoaded lands, the
	// name of the session detailDroppedHookEvent actually belongs to. The
	// dialog is exclusive (updateDetailView intercepts every key while
	// m.detail is true, so m.selected cannot change under it), but a reply
	// can still arrive after Esc closed this visit and a DIFFERENT session's
	// "i" reopened it with a new pending id; the Update case below compares
	// the reply's own session id against this field before applying it, so
	// that stale reply is discarded rather than rendered against the wrong
	// row. detailBody/View() only ever read these three fields -- never
	// m.store directly.
	detailDroppedHookSessionID string
	detailDroppedHookFound     bool
	detailDroppedHookEvent     store.Event
	// detailHook* are the `i` dialog's last event-hook result (SPEC §10.3,
	// §11.4), loaded fresh on every open and guarded by session id exactly
	// like detailDropped* above. hookHealth is the health lines' copy,
	// refreshed on every sessions reload.
	detailHookSessionID string
	detailHookFound     bool
	detailHookRun       store.EventHookRun
	hookHealth          hookHealth
	// filtering is task 123's `/` list filter (SPEC §11.3/requirement 33,
	// I-10): true while the filter's own text field has keyboard focus
	// (see updateFilter). filterQuery is the live, incrementally-applied
	// query text. Unlike every full-screen dialog above, filtering never
	// takes over View() -- the sidebar keeps rendering the (now filtered)
	// session list underneath it (filterStatusLine states the filter is
	// in force, per SPEC requirement 33's own wording, so a hidden row is
	// never mistaken for a deleted one), and it stays applied after Enter
	// closes the text field, clearing only on Esc.
	filtering   bool
	filterQuery string
	// filterEdit is the shared line editor (§11.11) holding the `/` field's
	// text and caret while filtering; filterQuery is its applied text.
	filterEdit lineedit.Editor
	// baseSessions is exactly what sessionsLoaded's ListSessions() call
	// returned (SPEC's default view: excludes both tombstoned and
	// archived rows) -- the one thing that handler ever assigns directly.
	// m.sessions, by contrast, is the DISPLAYED list: baseSessions
	// unfiltered when no query is in force, or filteredSessions()'s
	// baseSessions-plus-archivedSessions match set while one is. Kept as
	// two fields, rather than deriving one from the other on the fly at
	// every read site, because every existing selection/navigation/render
	// primitive already reads m.sessions directly (dozens of call sites);
	// recomputing the displayed list at the few places that change what
	// it should contain is far less invasive than teaching all of them
	// about a filter.
	baseSessions []store.Session
	// allGroups is the cure-01-02/R129 fix's own persisted-group cache: the
	// full store.ListGroups() result as of the most recent sessionsLoaded,
	// refreshed on every normal reload exactly like baseSessions is.
	// groupSessions() (group.go) reads this to seed a header for every
	// DEFINED group even when it currently has zero members -- SPEC §11's
	// "a group the user defined but has not filled yet still renders" --
	// which m.sessions alone can never answer, since a group with no
	// sessions leaves no trace there. Empty/nil (never a store error,
	// matching computeAvailableGroups' own degrade) when there is no store
	// or the read fails; a group deleted by another client between two
	// reloads is simply absent here on the next one, same as it would be
	// from a fresh ListGroups call directly.
	allGroups []store.Group
	// archivedSessions caches requirement 33's ONLY route back to an
	// archived row (Store.ListArchivedSessions): fetched fresh every time
	// `/` opens (loadArchivedSessions), so the filter's archived-side
	// search pool is at most one keypress stale. Empty and unread
	// whenever no filter query is in force.
	archivedSessions []store.Session
	// settingsOpen is task 013's `,` full-screen takeover (SPEC §11.5): a
	// category list and the selected category's field list, both walking
	// config.Schema rather than a hand-written field set. It is not a
	// §11.4 dialog (no framedDialog, no shared dialog-contract retrofit --
	// see task 029) and replaces the whole frame the same way m.creating
	// etc already do, so it is checked in the same tea.KeyMsg/View()
	// early-return chain as those, never layered atop mainView.
	settingsOpen bool
	// settingsCategoryIndex/settingsFieldIndex select the left list's
	// category and, within it, the right list's field. Both default to 0
	// ("General", its first field) on open; task 014 adds the tab/left/
	// right/up/down navigation that moves them and the `/` search that
	// can jump either. This task only renders whichever index the state
	// holds, never hand-picks what to render.
	settingsCategoryIndex int
	settingsFieldIndex    int
	// settingsFocus is task 014's tab/left/right target: settingsFocus
	// Categories while the category list drives up/down, settingsFocus
	// Fields once tab/left/right has moved it to the field list — see
	// SPEC §11.5: "tab/left/right switch between the category list and the
	// field list, up/down move within the focused list."
	settingsFocus int
	// settingsSearchActive/settingsSearchEdit/settingsSearchIndex are
	// task 014's `/` fuzzy search: settingsSearchActive is true while the
	// query is being typed and results browsed, settingsSearchEdit holds
	// the typed text in the shared line editor (§11.11), settingsSearchIndex
	// selects among the matches
	// settingsSearchMatches(settingsSearchEdit.Value()) returns (in schema order,
	// searched across every category, per §11.5's "search every field by
	// label and description").
	settingsSearchActive bool
	settingsSearchEdit   lineedit.Editor
	settingsSearchIndex  int
	// settingsEdits is task 015's staged working copy of every schema field's
	// value: a config.FileConfig seeded from m.settings when the takeover
	// opens (settingsEditsFromSettings) and mutated in place as toggle/
	// integer/enum fields are edited. Task 016 hands this to
	// config.WriteConfigFile on save; nothing here writes config.toml or
	// changes a live pane on its own -- editing only ever changes this
	// staged copy, never m.settings itself, so a field labelled
	// restart-to-apply genuinely cannot affect an already-running pane
	// through this path alone.
	settingsEdits config.FileConfig
	// settingsSavedEdits is task 016's "what is actually on disk right
	// now" snapshot: seeded from the same settingsEditsFromSettings call
	// that seeds settingsEdits when `,` opens, and replaced with a copy of
	// settingsEdits only after a successful config.WriteConfigFile. esc
	// compares settingsEdits against THIS, not against m.settings itself
	// (m.settings is only ever refreshed by a restart -- see field kind's
	// own "restart-to-apply" scope, req 19 -- so it would still disagree
	// with settingsEdits right after a save that changed nothing else,
	// wrongly re-prompting to discard a change that is already safely on
	// disk).
	settingsSavedEdits config.FileConfig
	// settingsDiscardConfirm is true while esc's "you have unsaved
	// changes" prompt (SPEC requirement 14/20) is showing: y/enter
	// discards (closes the takeover, leaving config.toml exactly as
	// settingsSavedEdits already has it -- never written to), n/esc
	// dismisses the prompt and returns to editing.
	settingsDiscardConfirm bool
	// settingsNote surfaces ctrl+s's outcome (task 012's atomic writer can
	// fail -- e.g. an unwritable config directory -- and that failure must
	// be visible, not swallowed) and the discard prompt's own text.
	// Mirrors profileSwitchNote/pinNote's existing shape in this package.
	settingsNote string
	// settingsEnvOpen/settingsEnvIndex/settingsEnvEditing/
	// settingsEnvEditingKeyPart/settingsEnvKeyEdit/settingsEnvValueEdit/
	// settingsEnvEditOriginalKey are task 003's [env] entry editor (SPEC
	// requirement 17: the global [env] table is genuinely editable in the
	// takeover, not display-only). settingsEnvOpen is true while the
	// entries list (one row per settingsEdits.Env key, plus a trailing
	// "add entry" row) has taken over the field panel; settingsEnvIndex
	// selects a row in that list. settingsEnvEditing is true while a
	// single entry's key or value is being typed; settingsEnvEditingKeyPart
	// says which of the two text fields (settingsEnvKeyEdit/
	// settingsEnvValueEdit, both shared line editors, §11.11) is currently
	// receiving keys.
	// settingsEnvEditOriginalKey holds the key being edited (empty when
	// adding a new entry), so committing a renamed key removes the old one
	// rather than leaving both. All of this only ever mutates
	// settingsEdits.Env, the same staged copy every other field kind edits
	// -- ctrl+s/esc still govern when (or whether) it reaches config.toml.
	settingsEnvOpen            bool
	settingsEnvIndex           int
	settingsEnvEditing         bool
	settingsEnvEditingKeyPart  bool
	settingsEnvKeyEdit         lineedit.Editor
	settingsEnvValueEdit       lineedit.Editor
	settingsEnvEditOriginalKey string
	// settingsEnvReveal is task 010's per-view explicit reveal toggle (SPEC
	// §6.4, requirement 21): false (reset every time the entries list is
	// opened) masks every secret-shaped entry's value via maskEnvValue;
	// "r" while browsing the entries list (not mid-edit) flips it.
	settingsEnvReveal bool
	// settingsStringEditing/settingsStringEditKey/settingsStringEdit
	// are the free-text (KindString/KindPath) inline editor SPEC.md:532
	// already requires for the two global hook keys: "Both keys are
	// editable in settings (§11.5) like every other flat key". config.Schema
	// declared pre_launch/post_destroy and settings.go's settingsSetString
	// existed, but no keypress ever reached it -- settingsActivateField
	// handled toggle/list/link only -- so the two rows rendered and refused
	// every key, the exact "display-only field" defect requirement 22 and
	// task 003's [env] editor both exist to forbid. settingsStringEditing is
	// true while the selected field's value is being typed;
	// settingsStringEdit is that in-progress text (committed into
	// settingsEdits through settingsSetString only on enter, so esc costs
	// nothing) and settingsStringEditKey pins the FullKey the editor opened
	// on, so a commit can never land on a field other than the one whose
	// value is on screen. Like every other kind's edit, this only ever
	// mutates settingsEdits: ctrl+s/esc still govern whether it reaches
	// config.toml.
	settingsStringEditing bool
	settingsStringEditKey string
	// settingsStringEdit is the text being typed, in the shared line editor
	// (§11.11): enter opens it on the staged value as an offered value, so a
	// printable key or a paste replaces it and a caret or editing key accepts
	// it and edits it in place.
	settingsStringEdit lineedit.Editor
	// settingsGroups/settingsGroupIndex/settingsGroupCreating/
	// settingsGroupRenaming/settingsGroupEditID/settingsGroupEdit/
	// settingsGroupNote back the settings takeover's Groups section (SPEC
	// §11.5, R131 part 1): unlike every other category, Groups is never
	// staged into settingsEdits and never gated by ctrl+s/esc's discard
	// prompt, because §11.5 states groups live in state.db, not
	// config.toml, so "there is nothing for ctrl+s to write or for the
	// discard prompt to revert". settingsGroups is a snapshot fetched (via
	// computeAvailableGroups, the create modal's own precedent) when `,`
	// opens and refreshed after every successful create/rename, never a
	// live per-render store call; settingsGroupIndex selects a row in it.
	// settingsGroupCreating/settingsGroupRenaming say which of "n"/"r"'s
	// two sub-modes (if either) is currently typing into
	// settingsGroupEdit -- settingsGroupEditID is the target group's
	// id while renaming (0, meaningless, while creating). settingsGroupNote
	// surfaces store.CreateGroup/RenameGroup's own validation errors (task
	// 009's validateGroupName) inline, exactly like settingsNote does for
	// ctrl+s, without ever leaving the typing sub-mode on a rejected value
	// so the user can correct it in place.
	settingsGroups        []store.Group
	settingsGroupIndex    int
	settingsGroupCreating bool
	settingsGroupRenaming bool
	settingsGroupEditID   int64
	// settingsGroupEdit is the name being typed, in the shared line editor
	// (§11.11): "n" opens it empty, "r" opens it on the group's current name
	// as an offered value, so a printable key or a paste replaces it and a
	// caret or editing key accepts it and edits it in place.
	settingsGroupEdit lineedit.Editor
	settingsGroupNote string
	// settingsGroupDeleteConfirming/settingsGroupDeleteID/
	// settingsGroupDeleteName back "d"'s own sub-mode (task 019, R131 part
	// 2): opened only on a NON-empty group (an empty one is dropped
	// immediately by settingsStartGroupDelete, no prompt at all, per SPEC
	// §11.5's "an empty group is deleted with no prompt"). While open, "m"
	// moves every member's group_id to NULL (structural default) and drops
	// the group row -- destroying nothing -- and "d" hands off to the
	// EXISTING §9.2 bulk `dd` confirm (updateBulkDeleteConfirm/
	// bulkDeleteConfirmBody) by populating m.marked with the group's
	// members and setting m.deleteConfirming, rather than a second
	// deletion implementation. settingsGroupDeleteName is kept only for the
	// prompt's own wording, since the group row it names may already be
	// gone by the time "m"/"d" actually commits.
	settingsGroupDeleteConfirming bool
	settingsGroupDeleteID         int64
	settingsGroupDeleteName       string
	// settingsGroupDeleteMembers is the group's COMPLETE persisted member
	// set (task 019/R131 part 2 cure), frozen the moment
	// settingsStartGroupDelete opens the confirm: every session whose
	// group_id names this group, read via store.ListSessionsIncludingArchived
	// so an archived member is counted exactly like an active one --
	// neither m.baseSessions (SPEC's default, archive-free view) nor
	// m.sessions (that view further narrowed by any active filter) can
	// answer this. The prompt's own count, the "m" move loop, and the "d"
	// branch's hand-off to the bulk dd path all read this ONE slice rather
	// than three different (and disagreeing) views of "current" membership.
	// Freezing it at open time is safe: the confirm's own keymap swallows
	// every other key, so nothing else can change membership while it is up.
	settingsGroupDeleteMembers []store.Session
	// bulkDeleteGroupID is the group row R131's destructive `d` branch
	// routed into the §9.2 bulk `dd` path, kept only until that batch
	// commits: "the group row goes once the batch commits" (PRD R131). It
	// is set by settingsRouteGroupDeleteToBulkConfirm alone -- an ordinary
	// top-level dd never sets it and so never drops a group -- read (and
	// cleared) exactly once, in the sessionsBulkDeleted branch, and cleared
	// without a store call when the bulk confirm is cancelled instead of
	// submitted. 0 means "this batch is not a group delete".
	// bulkDeleteGroupName is carried alongside for the note's own wording,
	// since the row itself is gone by the time it is read.
	bulkDeleteGroupID   int64
	bulkDeleteGroupName string
	// bulkDeleteSessions is the explicit, already-complete batch a group
	// delete's destructive "d" branch hands to the shared §9.2 bulk dd
	// path (settingsRouteGroupDeleteToBulkConfirm): settingsGroupDeleteMembers
	// as it stood the moment "d" committed, archived members and all. Nil
	// for an ordinary top-level dd (mark-set batch) -- bulkDeleteBatch falls
	// back to markedSessions() in that case. Set once by
	// settingsRouteGroupDeleteToBulkConfirm, read by bulkDeleteBatch alone,
	// and cleared on both the bulk confirm's cancel and submit paths so it
	// can never leak into a later, unrelated dd.
	bulkDeleteSessions []store.Session
	// themePicking is task 025's `t` picker (SPEC §11.6, requirement 27): it
	// does NOT replace the whole frame the way m.creating/m.settingsOpen do
	// -- the point of the picker is that the REAL session list stays on
	// screen and is coloured with whatever theme is currently highlighted
	// (activeTheme() consults themePickerValue while this is true), so
	// mainView keeps rendering and simply grows a themePickerLines() banner
	// (mirroring themeBanner/attachErrorLines' own "extra reserved rows"
	// shape) rather than gaining a second, separate full-screen view.
	themePicking bool
	// themePickerValue is the theme NAME currently highlighted in the
	// picker (never the *theme.Theme itself, so "not found" -- an empty
	// list, or a name that raced a user-theme file being deleted mid-pick
	// -- is representable and handled rather than a nil pointer). esc never
	// writes this anywhere durable; only themePickerConfirm (enter) does,
	// and only after resolving it back to a concrete theme.
	themePickerValue string
	// themePickerNote surfaces enter's outcome (a failed config.toml write,
	// or an empty list making enter a no-op), mirroring profileSwitchNote/
	// pinNote/settingsNote's identical shape elsewhere in this package.
	themePickerNote string
	width           int
	height          int
	agents          *agent.Registry
	// layoutMode and sidebarWidth are the §11.2 layout pin and the
	// persisted sidebar width, both persisted to state.db's ui_state table
	// by persistLayoutMode/persistSidebarWidth (task 016). "" and 0 both
	// mean "use the default", which ComputeLayout already treats as
	// auto/35 respectively.
	layoutMode   string
	sidebarWidth int
	// preCollapseLayoutMode and layoutCycleActive track requirement 33's
	// "click the collapsed strip -> restores the previous non-collapsed
	// mode": preCollapseLayoutMode is the pin the user actually had in
	// force before they started the *current* `|` excursion (not merely
	// the mode one hop back -- side-by-side -> stacked -> collapsed still
	// remembers side-by-side, the mode the excursion began from, not the
	// stacked stop it passed through on the way). layoutCycleActive is
	// true for as long as that excursion is still under way (it clears
	// once `|` wraps back to auto, or the strip is clicked, so the next
	// press anchors fresh from wherever the pin then stands). Both are
	// only read/written by cycleLayoutMode and restoreFromCollapsedStrip
	// -- unset (""/false) means "nothing recorded yet, restore to auto",
	// the same default every other unset pin uses.
	preCollapseLayoutMode string
	layoutCycleActive     bool
	// previewCapture is the read-only preview capture engine (SPEC
	// requirements 21, 22): given the selected row's slug, it returns
	// exactly one tmux.PreviewCapture per call, never attaching a client,
	// spawning a control-mode server, using pipe-pane, or resizing a pane.
	// nil (the zero value, and every constructor below New) leaves the
	// preview exactly as inert as before this task landed.
	previewCapture func(context.Context, string) (tmux.PreviewCapture, error)
	// previewSessionID, previewLive and previewBytes hold the most recent
	// successful capture, keyed by the session it was captured for so a
	// stale reply arriving after the selection moved on is never rendered
	// against the wrong row. Rendering these (crop, geometry line, cell-aware
	// truncation) is tasks 018-021; this task only maintains them.
	previewSessionID string
	previewLive      bool
	previewBytes     []byte
	// previewPaneWidth/previewPaneHeight are the real tmux pane geometry at
	// the moment previewBytes was captured (SPEC requirement 23's "45x22 of
	// 120x40" line, task 018) — independent of previewBytes' own line count,
	// since tmux trims trailing blank lines/columns from a capture.
	previewPaneWidth  int
	previewPaneHeight int
	// previewFitSessionID names the session ID whose window passive fit
	// (SPEC §11, steer 018 item 4) has already settled against -- the
	// coalescing mechanism previewFit uses to fit at most once per
	// SETTLED selection rather than once per row walked while holding an
	// arrow key: previewTick fires every DECK_PREVIEW_MS regardless of how
	// many times m.selected changed since the last tick, and previewFit
	// only issues a fit when the currently selected session's ID differs
	// from this field, which is updated (to the attempted session's ID,
	// whether or not the fit itself succeeded) only once the attempt
	// completes. Deliberately keyed to SELECTION identity, not to the
	// preview panel's own geometry: a sidebar-width, layout-mode or outer-
	// terminal change that leaves the selection unchanged does not retrigger
	// a fit (a sidebar-width or layout-mode change is best-effort, corrected
	// the next time the selection settles, never continuously chased). A
	// HOST terminal resize is the exception (R239): onWindowSizeMsg arms
	// previewRefitPending, which drops this latch once, so the window follows
	// the terminal at once. Reset to
	// "" by exitInteractive so the session interactive mode just left (whose
	// geometry was restored to its PRE-entry size, not the panel's) is
	// re-evaluated on the very next tick even though its ID has not
	// changed.
	previewFitSessionID string
	// previewRefitPending is set by a host resize (onWindowSizeMsg, R239) and
	// consumed by previewFitCandidate: the next time a fit is eligible --
	// no takeover screen or modal over the main frame, no fit outstanding --
	// the latch above is dropped so the selected session is fitted to the
	// NEW panel box. Held while a takeover is open, so a resize that
	// arrives under a modal or the settings view applies when it closes
	// (releaseHeldRefit schedules it in the closing update itself).
	previewRefitPending bool
	// interactivePaneID and interactiveWidth/Height are the pane the
	// interactive grid is drawn from and the box the window was last fitted
	// to; a host resize compares the new preview box against them.
	interactivePaneID string
	interactiveWidth  int
	interactiveHeight int
	// previewFitInFlight names the session ID of the ONE passive fit
	// currently outstanding -- set when previewFit SCHEDULES its command
	// (not when that command runs), cleared when the matching
	// previewFitDone lands (task R63). previewFitSessionID alone cannot
	// coalesce overlapping attempts: it is only written once an attempt
	// COMPLETES, so two previewTicks closer together than one
	// PreviewPane+FitWindowToPane round trip (DECK_PREVIEW_MS is 300ms by
	// default, and a tmux round trip on a loaded host can exceed that)
	// both saw the selection as unsettled and both issued a fit for the
	// SAME session -- two resize-window calls, hence a second SIGWINCH the
	// scenarios that count them (features/preview.feature's "exactly 1")
	// never asked for. While this is non-empty previewFit issues nothing
	// at all, for any session: at most one passive fit is ever in flight,
	// so a later selection simply waits for the next tick after the
	// outstanding one reports. Safe against wedging because every return
	// path inside previewFit's closure owes -- and delivers -- a
	// previewFitDone; deliberately NOT cleared by exitInteractive, whose
	// clearing of previewFitSessionID must not license a second concurrent
	// fit for a session whose first attempt is still outstanding.
	previewFitInFlight string
	// fitSelection mirrors the selected session's ID for the passive fit's
	// goroutine (fitSelectionMirror); created by the first previewFit.
	fitSelection *fitSelectionMirror
	// outputDiscount (R305) is told about every deck-caused resize, attach
	// and forwarded key so the output clock does not count the output they
	// provoke. Nil (a Model built without it) discounts nothing.
	// attachingSessionID is the session a full attach is currently holding.
	outputDiscount     OutputDiscounter
	attachingSessionID string
	// sidebarScroll is the wheel-scroll offset into the sidebar's own
	// content lines (SPEC §11.8, task 028): it moves which lines the
	// panel shows without ever touching m.selected, and is clamped at
	// render/scroll time (never negative, never past the point where the
	// last line would leave the panel's bottom empty).
	sidebarScroll int
	// sidebarScrollDrifted is true once scrollSidebar (mouse.go) has moved
	// sidebarScroll away from the selection without moving the selection
	// itself (SPEC §11: "a wheel drift survives background reloads, and
	// ends at the next key that moves or acts on the selection", R142/GH
	// #40). While true, a background reload (sessionsLoaded) or a live
	// re-sort (resortSessionsLive) must NOT call
	// followSelectionViewport/scrollSessionIntoView -- both would snap the
	// viewport back onto the selection, undoing the drift the very next
	// tick. They instead only re-clamp sidebarScroll to the (possibly
	// shorter) new entry count via clampDriftedSidebarScroll, and the
	// selection keeps tracking its session/group by id exactly as it
	// always has -- only the VIEWPORT stays put; the identity-preserving
	// logic above this flag is untouched. Task 005 (R142) clears it: every
	// navigation key (setSelection) and every session/header-scoped key
	// (guardSessionScopedKey) bring the selection back into view and clear
	// this flag on the very same keypress that acts.
	sidebarScrollDrifted bool
	// draggingSeam is true between a mouse press on the side-by-side
	// seam column and its matching release (SPEC §11.8): while true, a
	// motion event live-adjusts sidebarWidth the same way `<`/`>` do.
	draggingSeam bool
	// tmuxClient is the raw tmux.Client §11.9 interactive mode (task 061,
	// PRD Part II) uses directly, unlike every dependency above, which
	// wraps tmux behind a narrower func field instead (attach, kill,
	// resume, ...): window geometry, ownership, dispatcher construction
	// and the grid transport all take a live Client value as their own
	// parameter, so there is no narrower shape to wrap it in. The zero
	// Client (every constructor above, and every pre-task-061 unit test)
	// has an empty Socket; enterInteractive checks that explicitly and
	// degrades to "unavailable" before ever invoking tmux, exactly like
	// every nil func-field dependency already does.
	tmuxClient tmux.Client
	// interactive is true while §11.9's interactive mode owns the
	// keyboard (PRD II-41): the sidebar keeps rendering, but every
	// keystroke forwards to the live pane instead of driving list
	// navigation, until Ctrl+Q leaves (updateInteractive).
	interactive bool
	// interactiveWindowTarget is the deck_<slug> session name interactive
	// mode claimed ownership of and fit -- every geometry/ownership call
	// (CaptureWindowGeometry, FitWindowToPane, ClaimWindowOwnership,
	// RestoreWindowGeometry) addresses this window target, never the pane
	// id (which SendNamedKey/SendLiteral address instead, via
	// interactiveDispatcher).
	interactiveWindowTarget string
	// interactiveGeometry is the window's own geometry captured before
	// entering (PRD II-7), restored byte-exact on exit (PRD II-9/12).
	interactiveGeometry tmux.WindowGeometry
	// interactiveOwnership is the claimed @deck_isize_owner handle (PRD
	// II-14), released on exit.
	interactiveOwnership *tmux.WindowOwnership
	// interactiveGrid is the live transport (task 042 onward): one
	// long-lived x/vt emulator fed by pipe-pane, closed on exit.
	interactiveGrid *interactive.Session
	// interactiveDispatcher sends every forwarded keystroke (PRD II-28
	// onward): built against the pane id, re-verifying identity before
	// every send.
	interactiveDispatcher *tmux.Dispatcher
	// interactiveScroll holds PRD II-51's bounded scrollback position: 0 is
	// the live bottom (interactiveBodyLines shows exactly what
	// Grid().Render() itself would, unchanged from before task 068), and a
	// positive value is how many lines back into the grid's own bounded
	// scrollback (interactive.ScrollbackMaxLines) the view currently sits.
	// Reset to 0 on every entry (enterInteractive), every exit
	// (exitInteractive) and every keystroke forwarded to the target
	// (updateInteractive) -- scrolled-back history is read-only, so typing
	// or leaving snaps straight back to the live view.
	//
	// It is a POINTER to a one-field cell, not a plain int field, for the
	// reason interactiveScrollState's own doc (interactive_scroll.go)
	// spells out: the offset RENDERING actually uses is only known inside
	// the render itself, and every frame of that render (View, mainView,
	// renderStackedFrame/renderSideBySideFrame, previewBodyLines,
	// interactiveBodyLines) holds its own value-receiver COPY of this
	// Model, discarded the instant the call returns. One shared cell every
	// copy points at is what lets that clamped position survive the render
	// and be the position the next input event starts from (R133,
	// cure-01-01-2). Read it with m.interactiveScrollOffset(), write it
	// with m.setInteractiveScrollOffset(n) -- never by reaching into the
	// cell directly.
	interactiveScroll *interactiveScrollState
	// interactiveSelecting/interactiveSelectDragged/interactiveSelectAnchor*/
	// interactiveSelectCurrent* back the drag-to-copy selection SPEC §11.8
	// describes ("a drag beginning inside the preview selects, and
	// releasing copies") and steer 017 item 3/task 216 scope to §11.9's
	// interactive mode: interactiveSelecting is true from the press that
	// began inside the interactive preview's own content box (previewCellAt,
	// resolved through the SAME layout/hit-test math every other mouse
	// gesture in this package uses, never a second geometry computation)
	// until the matching release; interactiveSelectDragged only becomes
	// true once a MOTION event actually arrived while selecting, so a
	// plain click (press+release, no motion) commits nothing -- "a click
	// over the preview does nothing" (SPEC §11.8) stays true, and only an
	// actual drag is the stated exception. The anchor/current pair is kept
	// in previewCellAt's VIEW-relative (col, row) space (0 at the top-left
	// of the content box as currently rendered) rather than the grid's own
	// absolute row space, because that is the only space a hit-tested mouse
	// cell can be expressed in; commitInteractiveSelection converts both
	// through interactiveGrid.AbsoluteRow (keyed to the SAME
	// interactiveScrollOffset() the drag was performed against) right before
	// extracting text, so a resize or a scroll racing the drag can never
	// silently select the wrong cells.
	interactiveSelecting        bool
	interactiveSelectDragged    bool
	interactiveSelectAnchorCol  int
	interactiveSelectAnchorRow  int
	interactiveSelectCurrentCol int
	interactiveSelectCurrentRow int
	// interactiveSelectRect is true when the press that armed the drag held
	// Alt or Ctrl (rectangularSelectionPress): the selection is the block
	// between the two corner cells rather than the linear run (R203).
	interactiveSelectRect bool
	// interactiveForwardedButtons has the bit of every button whose press
	// began inside the preview and was handed to the pane program, until
	// its release: the motion and release that follow are forwarded too
	// (interactive_button_forward.go). interactiveForwardedLast is the
	// latest of them, the one an X10 release (which names no button) ends.
	interactiveForwardedButtons uint16
	interactiveForwardedLast    tea.MouseButton
	// interactiveForwardedPress is, per forwarded button, the cell its press
	// was sent at and whether motion arrived since: a release with no motion
	// is a click and goes to the press cell (SPEC §11.8).
	interactiveForwardedPress [forwardedButtonSlots]forwardedPress
	// lostAttach is SPEC §11.9's dialog raised when a client is displaced
	// out of interactive mode -- its own claim stolen by `F`, or a full
	// attach arriving and re-expressing its own size (task 118 wires the
	// detection; this field and its dialog are wired ahead of that). It
	// names lostAttachSession, says another client took over, and
	// swallows every key while up except ↵, which dismisses it -- there
	// is nothing to cancel back to since interactive mode is already gone
	// by the time this raises.
	lostAttach bool
	// lostAttachSession is the displaced session's display name, captured
	// at the moment the dialog opens so the view never has to look it up
	// again (the session may no longer be m.sessions[m.selected] by then).
	lostAttachSession string

	// eventHookLive carries the running event-hook settings to the service
	// that dispatches probe, process-death and kill events (WithEventHookLive).
	eventHookLive *service.LiveEventHook
}

// OutputDiscounter is the slice of service.OutputClock the TUI drives (R305):
// deck-caused resizes, attaches and forwarded keys, each of which makes the
// pane print without the agent having done anything.
type OutputDiscounter interface {
	Discount(sessionID string, cause service.DiscountCause, at time.Time)
	AttachStarted(sessionID string, at time.Time)
	AttachEnded(sessionID string, at time.Time)
}

// WithAttachOutputObserver wires the read of the output clock the full-attach
// watcher runs while the client is attached (R305), for the session it holds.
func (m Model) WithAttachOutputObserver(observe func(context.Context, store.Session) error) Model {
	m.attachOutput = observe
	return m
}

// WithOutputDiscounter wires the output clock's discount (R305).
func (m Model) WithOutputDiscounter(d OutputDiscounter) Model {
	m.outputDiscount = d
	return m
}

// discountOutput tells the output clock that deck just did something to the
// session's pane that makes it print (R305). at is the instant taken before
// deck issued the action (R410): the discount span starts there.
func (m Model) discountOutput(sessionID string, cause service.DiscountCause, at time.Time) {
	if m.outputDiscount != nil && sessionID != "" {
		m.outputDiscount.Discount(sessionID, cause, at)
	}
}

// WithTmuxClient attaches the tmux.Client §11.9 interactive mode (task
// 061 onward) uses directly. A Model built without it (every constructor
// above this method, and every pre-task-061 unit test) has the zero
// Client, so Enter simply cannot enter interactive mode -- see
// tmuxClient's own doc comment.
func (m Model) WithTmuxClient(client tmux.Client) Model {
	m.tmuxClient = client
	m.attachSample = client.AttachSample
	return m
}

// WithLaunchInputsSetter attaches task 023's launch-inputs editor action
// (SPEC §6.2/§11.4, PRD R108): service.Service.SetLaunchInputs, which
// persists the four editable launch inputs (pre_launch, post_destroy,
// launch_args, login_shell) in one write and marks the row launch_dirty.
// It is wired here, as a With... method, rather than as a 22nd parameter on
// the NewWith...And-chain above for the same reason WithTmuxClient is (see
// cmd/deck/main.go's own note at the chain's call site): the chain is
// already at the limit of what a positional parameter list can be read at,
// and this dialog reaches the shipped binary through exactly one
// dependency. A Model built without it (every constructor above, and every
// unit test that does not set the field itself) has a nil setter, so the
// editor's Enter reports "editing launch inputs is unavailable" rather than
// silently doing nothing -- see submitLaunchInputs.
func (m Model) WithLaunchInputsSetter(setter func(context.Context, string, string, string, []string, bool) (store.Session, error)) Model {
	m.launchInputsSetter = setter
	return m
}

// WithGroupMover attaches R130 part 2's `i`-dialog-only `g` move-group
// action (SPEC §11): service.Service.SetSessionGroup, which moves ONE
// session into a different group or back to the structural default. It is
// wired here, as a With... method, for the same reason WithLaunchInputsSetter
// is above -- this dialog reaches the shipped binary through exactly one
// dependency, and the NewWith...-chain is already at the limit of what a
// positional parameter list can be read at. A Model built without it
// (every constructor above, and every unit test that does not set the
// field itself) has a nil mover, so the picker's Enter reports "moving a
// session's group is unavailable" rather than silently doing nothing --
// see submitGroupMove.
func (m Model) WithGroupMover(mover func(context.Context, string, int64) (store.Session, error)) Model {
	m.groupMover = mover
	return m
}

// WithTeardownHookReporters attaches task 042's message-carrying teardown
// seam (findings §1): archiveReporter/deleteReporter are the SAME real
// functions service.Service.Archive/Delete already expose
// (func(context.Context, store.Session) (string, error)), so a caller can
// wire them straight in with no adapter that discards the second return
// the way cmd/deck/main.go's pre-task-043 archiveAdapter/deleteAdapter did.
// It is a With... method for the same reason WithLaunchInputsSetter is
// above: wired at exactly one dependency, reached by the shipped binary
// but by no unit test that does not opt in. A Model built without it
// (every pre-existing constructor, and any test that does not call it)
// has nil reporters, so updateArchiveConfirm's/updateDeleteConfirm's own
// submit keeps calling archiveSvc/deleteSvc exactly as before task 042,
// with no hook-failure toast ever shown. Either argument may be nil on
// its own -- e.g. a caller that only wants the archive path's message
// need not supply a delete reporter, and vice versa.
func (m Model) WithTeardownHookReporters(archiveReporter, deleteReporter func(context.Context, store.Session) (string, error)) Model {
	m.archiveHookReporter = archiveReporter
	m.deleteHookReporter = deleteReporter
	return m
}

// WithAvailableAgentKindsProber attaches task 005/PRD R111-R112's per-open
// availability seam: a func returning the kind names available right now,
// called exactly once per "n" press (never from View() or any other render
// path -- computeAvailableAgentKinds is the only caller) and held in
// m.createAvailableAgentKinds for the life of the open create dialog. The
// TUI never learns a binary name this way -- the prober hands back kind
// names, the same data shape m.registry().Kinds() already returns, so
// swapping what is available never requires touching internal/tui (PRD
// requirement 1, same rationale as WithTmuxClient above). A Model built
// without this (every constructor above it, and any test that does not
// call it) computes availability as m.registry().Kinds() instead -- every
// registered kind, i.e. the exact pre-task-005 behaviour -- since wiring
// the real service-backed probe in from cmd/deck is task 006.
func (m Model) WithAvailableAgentKindsProber(prober func() []string) Model {
	m.availableAgentKindsProber = prober
	return m
}

// computeAvailableAgentKinds runs m.availableAgentKindsProber if one has
// been wired, else falls back to every registered kind. Called only from
// the "n" key handler (Update), so its result can be cached once in
// m.createAvailableAgentKinds rather than re-probed on every keystroke or
// render.
func (m Model) computeAvailableAgentKinds() []string {
	if m.availableAgentKindsProber != nil {
		return m.availableAgentKindsProber()
	}
	return m.registry().Kinds()
}

// defaultAgentRegistry returns the stock shell/claude/pi registry used when a
// caller does not supply one, so every existing constructor keeps working
// unchanged.
func defaultAgentRegistry() *agent.Registry {
	r := agent.NewRegistry()
	r.Register(agent.NewShell())
	r.Register(agent.NewClaude())
	r.Register(agent.NewPi())
	return r
}

// defaultCreateAgent picks which registered kind the create modal opens on.
// "shell" is the only adapter that currently supports real session creation
// (see the createAgent != "shell" guard below), so it is preferred whenever
// present; otherwise the first kind in the registry's stable order is used.
// This keeps the modal's opening selection independent of where "shell"
// happens to sort alphabetically among registered kinds.
func defaultCreateAgent(kinds []string) string {
	for _, k := range kinds {
		if k == "shell" {
			return k
		}
	}
	if len(kinds) > 0 {
		return kinds[0]
	}
	return ""
}

// pickCreateAgent chooses which registered kind the create modal opens on
// (task 024, SPEC.md:1364-1367): m.lastCreateAgent -- the kind of the most
// recent session a create actually succeeded with, read once at store-open
// time (see New) and never re-read from the store here, since this runs on
// every "n" and must not touch the store from a render path -- when it is
// still valid against the CURRENT registry, otherwise defaultCreateAgent's
// built-in fallback. "Still valid" covers every way the remembered value
// can go stale at once: missing (never set, ""), or present but no longer
// registered (an adapter removed since, or a hand-edited/unparseable
// state.db value), or registered but not currently AVAILABLE (task 007,
// PRD R112/R113: an adapter the registry knows but whose binary is not on
// PATH right now) -- all of these degrade identically to the fallback
// rather than opening on an agent the modal cannot actually offer. The set
// checked against is the same per-open availability set the Agent field
// itself cycles through: m.createAvailableAgentKinds when the "n" handler
// has already populated it (the normal path -- see the caller in Update),
// else m.computeAvailableAgentKinds()'s own fallback (no prober wired ->
// every registered kind), so a direct call before that field exists still
// behaves exactly as it did before task 005/007. The second result
// reports whether the picked value came from lastCreateAgent, so callers
// can drive the "(last used)" label without re-deriving this comparison
// themselves.
func (m Model) pickCreateAgent() (string, bool) {
	kinds := m.createAvailableAgentKinds
	if kinds == nil {
		kinds = m.computeAvailableAgentKinds()
	}
	if m.lastCreateAgent != "" && contains(kinds, m.lastCreateAgent) {
		return m.lastCreateAgent, true
	}
	return defaultCreateAgent(kinds), false
}

// computeAvailableGroups is pickCreateGroup/the "n" handler's Group-field
// counterpart to computeAvailableAgentKinds: a live store.ListGroups()
// call (already alphabetical, case-insensitive), or nil when there is no
// store attached (most unit tests) or the read fails -- ui_state/groups
// are not load-bearing, so a failure here degrades to "no real groups
// offered", never a panic.
func (m Model) computeAvailableGroups() []store.Group {
	if m.store == nil {
		return nil
	}
	groups, err := m.store.ListGroups(context.Background())
	if err != nil {
		return nil
	}
	return groups
}

// pickCreateGroup chooses which group the create modal's Group field opens
// on (deck-18, GH #156): the group of whatever the sidebar cursor rests on
// -- a session row's group, or a group header's own group -- so pressing
// "n" beside a session creates its sibling, not a session in whichever
// group the previous create happened to use. A cursor in the default group
// opens on 0 (default), and so does a cursor group that no longer resolves
// against the CURRENT available set (m.createGroups, populated by the "n"
// handler just before this runs) -- e.g. one deleted by another client --
// the same degrade createGroupName applies.
//
// Only when the cursor names no group at all (an empty list, or a row
// cursor drifted out of m.sessions' bounds) does it fall back to R130's
// m.lastCreateGroupID -- the group the most recent successful create
// actually targeted, read once at store-open time (see New) and never
// re-read from the store here -- when that still names a group in
// m.createGroups, otherwise 0. Checking it here against the live set also
// catches a group deleted by ANOTHER client since startup. The second
// result reports whether the picked id came from lastCreateGroupID,
// driving the "(last used)" label the same way createAgentLastUsed does
// for Agent; a cursor-derived group is never labelled "last used".
func (m Model) pickCreateGroup() (int64, bool) {
	if gid, ok := m.cursorGroupID(); ok {
		return m.resolveCreateGroup(gid), false
	}
	if id := m.resolveCreateGroup(m.lastCreateGroupID); id != 0 {
		return id, true
	}
	return 0, false
}

// resolveCreateGroup returns id when it names a group in m.createGroups,
// otherwise 0 (the structural default group).
func (m Model) resolveCreateGroup(id int64) int64 {
	if id == 0 {
		return 0
	}
	for _, g := range m.createGroups {
		if g.ID == id {
			return id
		}
	}
	return 0
}

// createGroupCycleOptions returns the Group field's full cycle order
// (R130): every group in m.createGroups (already alphabetical,
// case-insensitive -- store.ListGroups' own order), plus the structural
// default group appended last, matching R129's sidebar order (default
// always sorts after every real group, never among them, since it is not
// a row at all -- store.Group's own doc comment).
func (m Model) createGroupCycleOptions() []store.Group {
	options := make([]store.Group, 0, len(m.createGroups)+1)
	options = append(options, m.createGroups...)
	options = append(options, store.Group{ID: 0, Name: "default"})
	options = append(options, store.Group{ID: newGroupOptionID, Name: newGroupOptionLabel})
	return options
}

// createGroupName resolves id against createGroupCycleOptions, falling
// back to "default" for 0 or for any id no longer present in the current
// cycle set (e.g. a dangling m.createGroupID left over from a delete that
// happened while the dialog was open) -- SPEC §11's "a group_id that no
// longer resolves renders under default rather than vanishing" applies
// here exactly as it does to a session row.
func (m Model) createGroupName(id int64) string {
	if id == newGroupOptionID {
		if m.createGroupNew == "" {
			return "default"
		}
		return m.createGroupNew + " (new)"
	}
	for _, g := range m.createGroupCycleOptions() {
		if g.ID == id {
			return g.Name
		}
	}
	return "default"
}

// createGroupIDPointer converts m.createGroupID's 0-means-default
// convention into the *int64 nil-means-default convention
// store.CreateSessionInput.GroupID (and the two service *CreateInput
// structs) actually use, so submitCreate never has to special-case 0
// itself at either call site.
func (m Model) createGroupIDPointer() *int64 {
	if m.createGroupID <= 0 {
		return nil
	}
	id := m.createGroupID
	return &id
}

// registry returns m.agents, falling back to defaultAgentRegistry() when the
// model was built without one (e.g. via New or any constructor that predates
// registry support).
func (m Model) registry() *agent.Registry {
	if m.agents != nil {
		return m.agents
	}
	return defaultAgentRegistry()
}

type sessionsLoaded struct {
	sessions []store.Session
	err      error
	// hookHealth is the event-hook health lines' facts (script probe and the
	// newest recorded result), read on the same reload as the sessions.
	hookHealth hookHealth
	// groups is cure-01-02's own addition: the persisted group list read
	// alongside sessions on every normal reload, so groupSessions() can
	// render a header for a defined group with zero members. groupsErr
	// deliberately never blocks the sessions half of this message (groups
	// are supplementary, matching computeAvailableGroups' own degrade) --
	// a failed groups read simply leaves m.allGroups at its last-known
	// value, exactly like archivedSessionsLoaded's own error handling.
	groups    []store.Group
	groupsErr error
	// generation (task 002, R143/R148, SPEC §11.9) is
	// Model.entryRefusalGeneration as loadSessions saw it at the moment
	// this reload was ISSUED, not whenever the result happens to land --
	// m.loadSessions is a value-receiver method value, so the Model it
	// closes over is a snapshot taken at bind time, letting it read this
	// field before the tea.Cmd ever runs. clearEntryRefusalIfSessionStarted
	// (entry_refusal.go) uses it exactly like capturePreview's own
	// capturedAtGeneration/clearEntryRefusalIfPreviewLive: a reload issued
	// BEFORE the currently active stopped refusal existed must never clear
	// it just because its result happens to land after the session was
	// since stopped and reloaded again.
	generation int
	// reconciled marks the reload that ends a reconcile tick's pass.
	reconciled bool
}

// Tick types are deliberately separate: reconciliation refreshes durable rows,
// while preview is a future-facing wake-up cadence that must not manufacture an
// out-of-scope preview pane. Animation is likewise optional and never runs
// when DECK_ANIM=0, keeping deterministic frames quiet.
type reconcileTick time.Time
type previewTick time.Time
type animationTick time.Time

type shellCreated struct {
	session store.Session
	err     error
}

// attachFinished ends a full attach; engaged is the engagement trigger the
// attach watcher attributed to one status episode (R321,
// attach_engagement.go), "" when none, and observed is the row at that
// episode: the only episode the trigger may set seen (R319, R322).
type attachFinished struct {
	err      error
	engaged  engagementTrigger
	observed store.Session
	// writes are the seen writes the watcher issued during the attach.
	writes []sessionEngaged
	// at is the instant the client's process was seen to end, taken the
	// moment its wait returned (watchedAttach.Ended, endStampedCommand.Ended),
	// before the output drain, the terminal restore and deck's re-fit: the
	// start of the detach repaint's discount span (R410). Zero when not taken.
	at time.Time
}

// sessionKilled carries the killed session back (not just the error) so a
// successful x can start requirement 22's undo toast/window without a
// second store round-trip to learn which session and name it was.
type sessionKilled struct {
	session store.Session
	err     error
}

// undoExpired fires DECK_UNDO_MS after a successful kill; generation ties it
// to the specific undo window it was scheduled for, so an undo (u) or a
// later kill that has already moved on ignores a stale, already-superseded
// tick instead of clearing a newer toast out from under it.
type undoExpired int

type sessionAcknowledged struct{ err error }

// sessionsPinned carries top-level `p`'s tea.Cmd result back (task 010,
// SPEC §11's pin rule/R159): setSessionsPinnedCmd already performed the
// store write -- store.SetSessionsPinned -- by the time this message
// exists; Update's own case "p" never touches the store directly, only
// decides which ids and which direction (pin vs unpin) the returned
// tea.Cmd should act on.
type sessionsPinned struct{ err error }

// setSessionsPinnedCmd builds the tea.Cmd top-level `p` returns for the
// given ids: nil (no-op) when there is no store or no id to act on,
// otherwise a closure that calls store.SetSessionsPinned exactly once,
// with the store clock's current time when pinned is true (unpinning
// always writes 0, SetSessionsPinned's own contract, so the timestamp
// this passes is simply ignored on that branch). The write happens only
// when the returned func runs -- never while Update itself is still on
// the stack -- matching every other store-mutating keypress here (x, dd,
// A, ...): a tea.Cmd is scheduled, never called inline.
func (m Model) setSessionsPinnedCmd(ids []string, pinned bool) tea.Cmd {
	if m.store == nil || len(ids) == 0 {
		return nil
	}
	db := m.store
	clock := m.settings.Clock
	return func() tea.Msg {
		now := time.Now()
		if clock != nil {
			now = clock.Now()
		}
		return sessionsPinned{err: db.SetSessionsPinned(context.Background(), ids, pinned, now.UnixMilli())}
	}
}

// sessionDeleted carries task 105's dd submit result back: kill the live
// pane (if any) and tombstone the row (store.SoftDeleteSession). A
// successful delete reloads the session list so the now-tombstoned row
// disappears from the sidebar immediately rather than waiting for the
// next reconcile tick. session is carried back (task 106) so a successful
// delete can start the deleteUndoSessionID/Name toast and its
// DECK_DELETE_GRACE_MS window without a second store round-trip, exactly
// as sessionKilled already does for x's undo toast.
type sessionDeleted struct {
	session store.Session
	err     error
	// purgeErr is task 110's non-default purge choice's own outcome,
	// reported separately from err: a purge is only ever attempted after
	// the delete itself has already succeeded (err == nil), so a purge
	// failure never leaves the tombstone half-applied or the dialog stuck
	// open re-litigating a delete that already went through -- it
	// surfaces as a plain error banner instead (see the sessionDeleted
	// case in Update).
	purgeErr error
	// hookMessage is task 042's message-carrying teardown seam (findings
	// §1): non-empty only when deleteHookReporter was set and ran, and
	// only when runPostDestroy actually reported a hook failure -- never
	// set by the plain deleteSvc fallback. A successful delete (err ==
	// nil) with a non-empty hookMessage raises teardownHookNote, its own
	// DECK_UNDO_MS toast (see the sessionDeleted case in Update).
	hookMessage string
}

// sessionArchived carries task 111's `A` submit result back (SPEC
// requirement 27): kill the live pane first if one exists (offering
// "kill and archive" as one action rather than refusing), then set
// archived_at. A successful archive reloads the session list so the
// now-archived row disappears from the sidebar immediately, exactly as
// sessionDeleted already does for dd. session is the row as the confirm
// dialog named it -- i.e. BEFORE the archive's own kill step -- which is
// what lets the success branch start R72's undo window (SPEC.md:752's
// "a toast says what happened, with `u` to undo") and say whether a live
// agent was killed, without a second store round-trip.
type sessionArchived struct {
	session store.Session
	err     error
	// hookMessage mirrors sessionDeleted's own field exactly (task 042):
	// non-empty only when archiveHookReporter was set, ran, and
	// runPostDestroy reported a hook failure.
	hookMessage string
}

// archiveUndoExpired fires DECK_UNDO_MS after a successful `A` submit,
// mirroring undoExpired's generation-tying shape exactly (R72): a stale
// tick left over from an earlier archive/undo cycle that a newer archive or
// an intervening u has already superseded is ignored rather than clearing a
// newer toast. Nothing is reaped when it fires -- unlike
// deleteGraceExpired, an expired archive window leaves the archived row
// exactly where it is and only takes the toast away.
type archiveUndoExpired int

// deleteGraceExpired fires DECK_DELETE_GRACE_MS after a successful dd
// delete, mirroring undoExpired's generation-tying shape exactly (task
// 106): a stale tick left over from an earlier delete/undo cycle that a
// newer delete or an intervening u has already superseded is ignored
// rather than reaping the wrong row or clearing a newer toast.
type deleteGraceExpired int

// teardownHookNoteExpired fires DECK_UNDO_MS after a successful A or dd
// submit raised teardownHookNote (task 042, findings §1), mirroring
// archiveUndoneRebuildNoteExpired's own generation-tying shape exactly: a
// stale tick left over from an earlier hook-failure toast that a newer
// A/dd has already superseded is ignored rather than clearing a newer
// toast. Nothing is reaped or reversed when it fires -- it only takes the
// toast away.
type teardownHookNoteExpired int

// sessionsBulkKilled carries task 112's marked-set `x` result back: every
// marked, non-stopped session's own kill outcome, in markedSessions()'s
// own (visual) order. A successful entry starts ONE shared undo window
// covering the whole batch (batchUndoSessionIDs), never N separate
// single-session windows.
type sessionsBulkKilled struct {
	sessions []store.Session
	errs     []error
}

// batchUndoExpired mirrors undoExpired exactly, but for the batch window
// sessionsBulkKilled started.
type batchUndoExpired int

// sessionsBulkResumed carries a batch `u` undo's resume outcome back for
// every session batchUndoSessionIDs named. sessionIDs and outcomes are
// index-aligned with errs (R117): the passive-fit latch clear on the single-
// session sessionResumed path only fires for the ResumeStarted outcome (a
// pane actually created), never for a no-op resume, and a batch `u` needs
// the same per-session distinction to decide which of its N sessions, if
// any, is the one the latch currently names.
type sessionsBulkResumed struct {
	sessionIDs []string
	outcomes   []service.ResumeOutcome
	errs       []error
}

// sessionsBulkDeleted mirrors sessionsBulkKilled exactly, for a marked-set
// dd's bulk confirm submit: every marked session's own delete outcome, in
// markedSessions()'s own order. A successful entry starts ONE shared
// DECK_DELETE_GRACE_MS window (batchDeleteUndoSessionIDs) covering the
// whole batch. cure-01-05 (R131/SPEC §11): a bulk delete now offers the
// same non-default purge choice the single-session confirm does, resolved
// per session rather than once, so purgeErrs carries each row's own purge
// outcome alongside hookMessages below.
type sessionsBulkDeleted struct {
	sessions []store.Session
	errs     []error
	// hookMessages is index-aligned with sessions, exactly as errs is: entry
	// i is the teardown-hook message service.Delete reported for
	// sessions[i], or "" when that row's hooks all succeeded (or no
	// reporter was wired). A bulk dd runs each row's own post_destroy plus
	// the global one just as a single dd does (SPEC §9.2), so discarding
	// these was the one place a hook failure ran but was never surfaced
	// (task 048: durable `note` events were still written; only the toast
	// was lost). The sessionsBulkDeleted branch joins the non-empty ones,
	// name-prefixed, into the same teardownHookNote a single dd raises.
	hookMessages []string
	// purgeErrs is index-aligned with sessions: entry i is the error the
	// shared purge service returned for sessions[i]'s own declared
	// transcript, or nil when purge was not chosen, that session had no
	// eligible transcript, or the purge itself succeeded. Only ever
	// populated when the delete for that same row succeeded -- exactly the
	// single-session confirm's own rule ("err == nil && purgePath != \"\"").
	purgeErrs []error
}

// batchDeleteGraceExpired mirrors deleteGraceExpired exactly, but for the
// batch window sessionsBulkDeleted started.
type batchDeleteGraceExpired int

// sessionsBulkRestored carries a batch `u` undo's restore outcome back for
// every session batchDeleteUndoSessionIDs named.
type sessionsBulkRestored struct {
	errs []error
}

// sessionsBulkReaped carries every session batchDeleteGraceExpired reaped
// (or failed to reap) back, mirroring sessionReaped's shape for the batch
// case.
type sessionsBulkReaped struct {
	errs []error
}

// sessionRestored carries task 106's `u` undo-of-a-delete result back:
// store.RestoreSession clears the tombstone, and a successful restore
// reloads the session list so the row reappears in the sidebar
// immediately, mirroring sessionResumed's reload-on-success shape.
type sessionRestored struct {
	session store.Session
	err     error
}

// sessionUnarchived carries R71's `U` result back (SPEC.md:323-332, issue
// #8): store.UnarchiveSession cleared archived_at, and a successful
// unarchive reloads BOTH lists -- the default one the row has just
// rejoined and the `/` filter's archived-side pool it has just left -- so
// neither view keeps claiming the row is archived.
//
// teardownHookRan is set only by the archive-undo path (`u` on R72's window,
// never plain `U`) and only when that archive actually ran a post_destroy
// hook, so the success branch can raise the "the next r rebuilds" toast for
// exactly the case SPEC.md:508 describes.
type sessionUnarchived struct {
	session         store.Session
	err             error
	teardownHookRan bool
}

// sessionReaped carries task 106's grace-window expiry result back: a
// failure is surfaced (the row was already gone from the default view, so
// there is nothing to reload) but is not silently swallowed.
type sessionReaped struct{ err error }

// previewCaptured reports one previewCapture tick's result for the session
// selected at the moment the capture was issued (SPEC requirements 21, 22).
// err is only ever a real tmux/transport failure; a session with no live
// pane is reported as capture.Live == false with err == nil, never as an
// error, so a stopped/starting/archived selection does not spam attachError
// every tick.
type previewCaptured struct {
	sessionID string
	capture   tmux.PreviewCapture
	err       error
	// refusalGeneration (cure-01-02-3, R143/R148, SPEC §11.9) is
	// Model.entryRefusalGeneration as capturePreview saw it at the moment
	// this command was ISSUED -- see clearEntryRefusalIfPreviewLive's own
	// comment (entry_refusal.go) for what it is compared against on
	// arrival.
	refusalGeneration int
}

// uiStatePersisted reports the outcome of persisting layout_mode or
// sidebar_width to state.db's ui_state table after a `|`/`<`/`>` keypress
// (task 016, SPEC §11.2). It never touches config.toml.
type uiStatePersisted struct{ err error }

// previewFitDone reports that one previewFit attempt for sessionID has
// completed (SPEC §11, steer 018 item 4) -- whether or not the underlying
// FitWindowToPane call actually issued a resize, and swallowing any error
// it returned: passive fit is stated as best-effort in the spec itself, so
// there is no error state to surface to the user, only a settled/
// unsettled one, which previewFitSessionID (set from sessionID here) is.
//
// noLivePane (task 035) is true ONLY for the closure's no-live-pane return
// (PreviewPane found no pane to fit at all -- stopped, starting, archived,
// or reaped between List and capture). That case never touched the
// window, so it must not be recorded as "settled" the way a real fit
// attempt is: the zero value (false) is deliberately the "treat as
// settled" case, matching every OTHER return path (the tmux.SessionName
// failure and the real FitWindowToPane call) and every pre-existing test
// that constructs previewFitDone{sessionID: ...} without naming this
// field.
//
// foreignLiveClaim (task 124, SPEC §11.9 R102) is true ONLY for the
// closure's foreign-live-claim return: task 103's Client.ProbeWindowOwnership
// read OwnershipOption on the selected session's window and found it held
// by a live pid that is not this process. Exactly like noLivePane, nothing
// was resized, so this must not latch previewFitSessionID either -- the
// claim is a transient state (a preview row someone else's `F` or a plain
// attach happens to be sitting on right now), and latching would cost the
// session its fit for the rest of the model's lifetime the moment that
// claim clears, which is precisely the failure task 035 already fixed for
// the no-live-pane case. It is a separate field, not a second meaning
// piggybacked onto noLivePane, so noLivePane keeps naming exactly the one
// condition its own doc comment states.
//
// clientAttached is true ONLY for the closure's attached-client return: a
// real tmux client is attached to this session right now, so tmux's
// `window-size latest` hands that client the window and no size passive
// fit picks here is one it could keep. Nothing was resized, and -- for the
// same transience reason as foreignLiveClaim -- this must not latch
// either: the row regains its fit the moment that client detaches.
//
// selectionMoved is true when the fit stood down because its session was no
// longer the selected row before it resized anything. It does not latch: the
// row was never fit, so it is fit when it is selected again.
type previewFitDone struct {
	sessionID        string
	noLivePane       bool
	foreignLiveClaim bool
	clientAttached   bool
	selectionMoved   bool
}

// entryRefusalHolderRecheckDone reports the result of one
// entryRefusalHolderCheck probe (task 008/R143, GH #38): sessionID/kind
// name the refusal the probe was issued against, so a stale reply racing
// a selection change or a fresh refusal on the same session cannot clear
// something it says nothing about (guarded in the Update case).
//
// generation (review B1, task 001, R143/R148, SPEC §11.9) is
// Model.entryRefusalGeneration as entryRefusalHolderCheck saw it on the
// refusal instance the probe was actually ISSUED against -- sessionID and
// kind alone are not enough: a holder can leave and come back, producing
// a FRESH refusal of the exact same kind for the exact same session
// before an old probe's delayed reply lands, and that old reply's own
// reasonGone can genuinely be true (the holder really had left when the
// probe ran) without saying anything about the newer instance. Only a
// reply whose generation still equals the CURRENT refusal's own
// generation may clear it (checked in the Update case), exactly like
// previewCaptured's refusalGeneration/clearEntryRefusalIfPreviewLive.
type entryRefusalHolderRecheckDone struct {
	sessionID  string
	kind       entryRefusalKind
	reasonGone bool
	generation int
}

type sessionResumed struct {
	session store.Session
	outcome service.ResumeOutcome
	err     error
	// fromResumeKey marks a resume the user asked for with `r` (GH #52,
	// SPEC §9.1): only that one may arm [ui] attach_on_resume's
	// auto-enter. `u`'s undo of an `x` reaches the same message and
	// resumes exactly like `r`, but it is not a resume the user aimed at a
	// session to work in it, so it leaves this false.
	fromResumeKey bool
}

// sessionRestarted carries the result of task 022's `R` restart: a
// service.ResumeOutcome exactly like sessionResumed's, since a restart is
// implemented as kill-then-resume and shares the same outcome vocabulary
// (started, starting elsewhere, already running, not leasable).
type sessionRestarted struct {
	session store.Session
	outcome service.ResumeOutcome
	err     error
}

// envInjected carries the result of task 023's inject-instead alternative
// to Restart: the keys that were actually exported into the live shell
// pane (nil/empty when there was nothing dirty to inject, which is not an
// error), or the error that left the pane, env_dirty and the store exactly
// as they were before.
type envInjected struct {
	session store.Session
	keys    []string
	err     error
}

type profileSwitched struct {
	session store.Session
	err     error
}

type resumeModeChanged struct {
	session store.Session
	err     error
}

// sessionRenamed is the reply to a committed rename (task 013, SPEC §11.4,
// PRD requirement 31/I-8): Service.Rename's persisted result, or the error
// that kept the store's name column exactly as it was before -- the tmux
// session itself is never part of this round trip either way.
type sessionRenamed struct {
	session store.Session
	err     error
	// note is the rename push's footer note (empty when nothing was pushed).
	note string
}

// envEdited is the reply to a committed `e` env-editor edit (task 021):
// Service.SetSessionEnv's persisted-and-mirrored result, or the error that
// kept the store/tmux state exactly as it was before the edit.
type envEdited struct {
	session store.Session
	err     error
}

// launchInputsSaved is the reply to a committed launch-inputs editor
// submit (task 023, SPEC §6.2/§11.4, PRD R108): launchInputsSetter's
// persisted result (launch_dirty set), or the error that kept the row's
// four launch-input columns exactly as they were before.
type launchInputsSaved struct {
	session store.Session
	err     error
}

// sessionGroupMoved is the reply to a committed `g` group-move picker
// submit (R130 part 2, SPEC §11): groupMover's persisted result, or the
// error that kept sessions.group_id exactly as it was before.
type sessionGroupMoved struct {
	session store.Session
	err     error
}

// New creates a list model. tmux failures are intentionally retained as a
// rendered health state: users must be able to read and quit it.
func New(db *store.Store, settings config.Settings, tmuxNote string) Model {
	m := Model{store: db, settings: settings, startupNote: tmuxNote, createCWDRecentIndex: -1, interactiveScroll: &interactiveScrollState{}, engagement: &engagementState{issued: map[string]store.StatusEpisode{}}, deckExecutable: runningExecutable(), configReloader: newConfigReloader(settings)}
	if wd, err := os.Getwd(); err == nil {
		m.startCWD = wd
	}
	if db != nil {
		m.acknowledge = db.AcknowledgeSession
		m.markSeen = db.MarkStatusSeen
		m.markViewed = db.MarkViewed
		m.loadPersistedUIState(db)
	}
	return m
}

// loadPersistedUIState reads the ui_state values a restarted client starts
// from: layout mode, sidebar width, the last create agent and group, and the
// collapsed groups. Every read failure is non-load-bearing and leaves the
// field at its zero value.
func (m *Model) loadPersistedUIState(db *store.Store) {
	// Task 016: layout_mode and sidebar_width (SPEC §11.2) live only in
	// state.db's ui_state table, read once here so a restarted client
	// (a fresh New(db, ...) call, exactly as acknowledge_test.go's
	// "restarted" model simulates it) renders the persisted pin/width
	// rather than falling back to the in-memory zero values. A read
	// failure is not load-bearing: ui_state degrades to the Go zero
	// value (""/0), which ComputeLayout already treats as auto/default.
	ctx := context.Background()
	if mode, err := db.GetLayoutMode(ctx); err == nil {
		m.layoutMode = mode
	}
	if width, err := db.GetSidebarWidth(ctx); err == nil {
		m.sidebarWidth = width
	}
	// Task 024: the last agent a create actually succeeded with (SPEC.md:
	// 1364-1367). A read failure is likewise not load-bearing -- ""
	// degrades to defaultCreateAgent's own fallback via pickCreateAgent.
	if lastAgent, err := db.GetLastCreateAgent(ctx); err == nil {
		m.lastCreateAgent = lastAgent
	}
	// Task 016 (R130): the last group a create actually succeeded into,
	// mirroring lastCreateAgent's own read exactly. GetLastCreateGroup
	// already degrades a deleted group's id to nil at the store level, so
	// a read failure OR a nil result both leave lastCreateGroupID at its
	// zero value (default), which pickCreateGroup treats identically.
	if lastGroup, err := db.GetLastCreateGroup(ctx); err == nil && lastGroup != nil {
		m.lastCreateGroupID = *lastGroup
	}
	// Task 013 (R129 part 3): collapse state persists in ui_state's
	// collapsed_groups, keyed by group id -- read once here so a
	// restarted client (a fresh New(db, ...) call, exactly as task 016's
	// layoutMode/sidebarWidth reads above) renders the same groups
	// collapsed today that were collapsed yesterday. A read failure is
	// not load-bearing: it degrades to the Go zero value (nothing
	// collapsed), GetCollapsedGroups' own documented default.
	if collapsed, err := db.GetCollapsedGroups(ctx); err == nil {
		m.collapsedGroups = collapsed
	}
}

// NewWithShellCreator creates a list model that can create plain shell sessions.
// Keeping creation behind this small function lets the UI remain a renderer and
// makes failures, including slug collisions, visible rather than fatal.
func NewWithShellCreator(db *store.Store, settings config.Settings, tmuxNote string, creator func(context.Context, service.ShellCreateInput) (store.Session, error)) Model {
	return NewWithShellCreatorAndAttacher(db, settings, tmuxNote, creator, nil)
}

// NewWithShellCreatorAndAttacher creates a model with the two Phase 0 shell
// actions. The attacher returns an exec command so Bubble Tea can temporarily
// release the terminal while tmux owns it, then redraw the list on detach.
func NewWithShellCreatorAndAttacher(db *store.Store, settings config.Settings, tmuxNote string, creator func(context.Context, service.ShellCreateInput) (store.Session, error), attacher func(context.Context, string) (*exec.Cmd, error)) Model {
	return NewWithShellCreatorAttacherAndKiller(db, settings, tmuxNote, creator, attacher, nil)
}

// NewWithShellCreatorAttacherAndKiller creates a model with all implemented
// Phase 0 shell actions. Killing only tears down deck's private tmux session;
// the caller's cwd and its durable session row remain intact and resumable.
func NewWithShellCreatorAttacherAndKiller(db *store.Store, settings config.Settings, tmuxNote string, creator func(context.Context, service.ShellCreateInput) (store.Session, error), attacher func(context.Context, string) (*exec.Cmd, error), killer func(context.Context, store.Session) error) Model {
	return NewWithShellCreatorAttacherKillerAndReconciler(db, settings, tmuxNote, creator, attacher, killer, nil)
}

// NewWithShellCreatorAttacherKillerAndReconciler adds the released liveness
// pass to the list refresh. Running it immediately before loading rows means
// an external tmux disappearance reaches the visible client in one configured
// reconciliation cadence, rather than waiting a second refresh interval.
func NewWithShellCreatorAttacherKillerAndReconciler(db *store.Store, settings config.Settings, tmuxNote string, creator func(context.Context, service.ShellCreateInput) (store.Session, error), attacher func(context.Context, string) (*exec.Cmd, error), killer func(context.Context, store.Session) error, reconciler func(context.Context) error) Model {
	return NewWithShellCreatorAttacherKillerReconcilerAndResumer(db, settings, tmuxNote, creator, attacher, killer, reconciler, nil)
}

// NewWithShellCreatorAttacherKillerReconcilerAndResumer adds the `r` resume
// action (SPEC §8/§9.3). A resumed row is left `starting`; the TUI never
// renders `running` for it, a caller that lost the launch-lease race
// (service.ResumeStartingElsewhere) is shown "starting elsewhere", and a
// caller whose tmux session already exists (service.ResumeAlreadyRunning,
// requirement 46) is shown "already running" — neither is an error.
func NewWithShellCreatorAttacherKillerReconcilerAndResumer(db *store.Store, settings config.Settings, tmuxNote string, creator func(context.Context, service.ShellCreateInput) (store.Session, error), attacher func(context.Context, string) (*exec.Cmd, error), killer func(context.Context, store.Session) error, reconciler func(context.Context) error, resumer func(context.Context, string) (store.Session, service.ResumeOutcome, error)) Model {
	return NewWithShellCreatorAttacherKillerResumerAndProfileSwitcher(db, settings, tmuxNote, creator, attacher, killer, reconciler, resumer, nil)
}

// NewWithShellCreatorAttacherKillerResumerAndProfileSwitcher adds the `P`
// profile-switch action (SPEC §5/§8, task 020). Switching a session's
// permission profile only ever persists the new value; it never touches a
// live pane, and the TUI states plainly that the change applies on the
// session's next launch/restart rather than implying the running agent's
// mode changed.
func NewWithShellCreatorAttacherKillerResumerAndProfileSwitcher(db *store.Store, settings config.Settings, tmuxNote string, creator func(context.Context, service.ShellCreateInput) (store.Session, error), attacher func(context.Context, string) (*exec.Cmd, error), killer func(context.Context, store.Session) error, reconciler func(context.Context) error, resumer func(context.Context, string) (store.Session, service.ResumeOutcome, error), profileSwitcher func(context.Context, string, string) (store.Session, error)) Model {
	return NewWithShellCreatorAttacherKillerResumerProfileSwitcherAndResumeModer(db, settings, tmuxNote, creator, attacher, killer, reconciler, resumer, profileSwitcher, nil)
}

// NewWithShellCreatorAttacherKillerResumerProfileSwitcherAndResumeModer adds
// the `p` pin/start-fresh dialog (SPEC §8/§9.3, task 021). resumeModer picks
// resume_state ("pinned" pins to the session's own current conversation id,
// sticky across a deck restart; "fresh-once" arms exactly one fresh
// conversation launch and reverts to "auto" once that launch has actually
// happened; "auto" clears any pin). None of these ever touch a live pane;
// they only take effect on the session's next resume.
func NewWithShellCreatorAttacherKillerResumerProfileSwitcherAndResumeModer(db *store.Store, settings config.Settings, tmuxNote string, creator func(context.Context, service.ShellCreateInput) (store.Session, error), attacher func(context.Context, string) (*exec.Cmd, error), killer func(context.Context, store.Session) error, reconciler func(context.Context) error, resumer func(context.Context, string) (store.Session, service.ResumeOutcome, error), profileSwitcher func(context.Context, string, string) (store.Session, error), resumeModer func(context.Context, string, string) (store.Session, error)) Model {
	return NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAndAgentCreator(db, settings, tmuxNote, creator, attacher, killer, reconciler, resumer, profileSwitcher, resumeModer, nil)
}

// NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAndAgentCreator adds real coding-agent creation (task 022) to the create modal's Enter
// handler. Until agentCreator is wired, choosing claude/pi in the create
// modal keeps the pre-task-022 "not available yet" refusal (agentCreator ==
// nil); once wired, Enter on a non-shell Agent field calls
// service.CreateAgent with every other create-modal field (permission
// profile, launch_args, env, pre_launch, login_shell) exactly as typed.
func NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAndAgentCreator(db *store.Store, settings config.Settings, tmuxNote string, creator func(context.Context, service.ShellCreateInput) (store.Session, error), attacher func(context.Context, string) (*exec.Cmd, error), killer func(context.Context, store.Session) error, reconciler func(context.Context) error, resumer func(context.Context, string) (store.Session, service.ResumeOutcome, error), profileSwitcher func(context.Context, string, string) (store.Session, error), resumeModer func(context.Context, string, string) (store.Session, error), agentCreator func(context.Context, service.AgentCreateInput) (store.Session, error)) Model {
	m := New(db, settings, tmuxNote)
	m.create, m.attach, m.kill, m.reconcile, m.resume, m.profileSwitch, m.resumeMode, m.createAgentSession = creator, attacher, killer, reconciler, resumer, profileSwitcher, resumeModer, agentCreator
	return m
}

// NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorAndRegistry is identical to
// NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAndAgentCreator but additionally accepts the agent registry that drives the create
// modal's Agent field and capability lookups (SPEC requirement: adding an
// adapter must not require touching internal/tui). When registry is nil the
// model falls back to defaultAgentRegistry() (shell/claude/pi), so this is a
// pure superset of the existing constructor.
func NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorAndRegistry(db *store.Store, settings config.Settings, tmuxNote string, creator func(context.Context, service.ShellCreateInput) (store.Session, error), attacher func(context.Context, string) (*exec.Cmd, error), killer func(context.Context, store.Session) error, reconciler func(context.Context) error, resumer func(context.Context, string) (store.Session, service.ResumeOutcome, error), profileSwitcher func(context.Context, string, string) (store.Session, error), resumeModer func(context.Context, string, string) (store.Session, error), agentCreator func(context.Context, service.AgentCreateInput) (store.Session, error), registry *agent.Registry) Model {
	m := NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAndAgentCreator(db, settings, tmuxNote, creator, attacher, killer, reconciler, resumer, profileSwitcher, resumeModer, agentCreator)
	m.agents = registry
	return m
}

// NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryAndPreviewCapturer additionally wires the read-only preview capture engine (SPEC
// requirements 21, 22, task 017). previewCapturer is called with the
// selected row's slug once per DECK_PREVIEW_MS tick; tmux.Client.CapturePreview
// is the released implementation — a single capture-pane per tick, no
// client attach, no control-mode server, no pipe-pane, no resize. nil keeps
// the preview exactly as inert as every constructor above this one leaves
// it.
func NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryAndPreviewCapturer(db *store.Store, settings config.Settings, tmuxNote string, creator func(context.Context, service.ShellCreateInput) (store.Session, error), attacher func(context.Context, string) (*exec.Cmd, error), killer func(context.Context, store.Session) error, reconciler func(context.Context) error, resumer func(context.Context, string) (store.Session, service.ResumeOutcome, error), profileSwitcher func(context.Context, string, string) (store.Session, error), resumeModer func(context.Context, string, string) (store.Session, error), agentCreator func(context.Context, service.AgentCreateInput) (store.Session, error), registry *agent.Registry, previewCapturer func(context.Context, string) (tmux.PreviewCapture, error)) Model {
	m := NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorAndRegistry(db, settings, tmuxNote, creator, attacher, killer, reconciler, resumer, profileSwitcher, resumeModer, agentCreator, registry)
	m.previewCapture = previewCapturer
	return m
}

// NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerAndEnvSetter adds the `e` env editor's write path (task 021, SPEC §6.1/§6.3):
// envSetter persists one session-env key/value edit (env_dirty) and
// mirrors it into the live tmux pane's environment table for future panes
// only, never the pane's already-running process. Until envSetter is
// wired, committing an edit in the `e` dialog fails with "editing the
// environment is unavailable" rather than silently doing nothing.
func NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerAndEnvSetter(db *store.Store, settings config.Settings, tmuxNote string, creator func(context.Context, service.ShellCreateInput) (store.Session, error), attacher func(context.Context, string) (*exec.Cmd, error), killer func(context.Context, store.Session) error, reconciler func(context.Context) error, resumer func(context.Context, string) (store.Session, service.ResumeOutcome, error), profileSwitcher func(context.Context, string, string) (store.Session, error), resumeModer func(context.Context, string, string) (store.Session, error), agentCreator func(context.Context, service.AgentCreateInput) (store.Session, error), registry *agent.Registry, previewCapturer func(context.Context, string) (tmux.PreviewCapture, error), envSetter func(context.Context, string, string, string) (store.Session, error)) Model {
	m := NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryAndPreviewCapturer(db, settings, tmuxNote, creator, attacher, killer, reconciler, resumer, profileSwitcher, resumeModer, agentCreator, registry, previewCapturer)
	m.setSessionEnv = envSetter
	return m
}

// NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterAndRestarter adds the `R` restart action (task 022, SPEC §6.2/§6.3): restarter kills
// the selected session's live pane if one exists and relaunches it with
// the adapter's resume argv (the SAME conversation id -- never a fresh
// one), carrying whatever environment is currently persisted on the row,
// including a pending `e`-editor edit; on success it also clears
// env_dirty (the `env↻` badge), since only this explicit, user-driven
// restart ever applies a pending edit to an already-running process. Until
// restarter is wired, `R` fails with "restarting is unavailable" rather
// than silently doing nothing.
func NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterAndRestarter(db *store.Store, settings config.Settings, tmuxNote string, creator func(context.Context, service.ShellCreateInput) (store.Session, error), attacher func(context.Context, string) (*exec.Cmd, error), killer func(context.Context, store.Session) error, reconciler func(context.Context) error, resumer func(context.Context, string) (store.Session, service.ResumeOutcome, error), profileSwitcher func(context.Context, string, string) (store.Session, error), resumeModer func(context.Context, string, string) (store.Session, error), agentCreator func(context.Context, service.AgentCreateInput) (store.Session, error), registry *agent.Registry, previewCapturer func(context.Context, string) (tmux.PreviewCapture, error), envSetter func(context.Context, string, string, string) (store.Session, error), restarter func(context.Context, string) (store.Session, service.ResumeOutcome, error)) Model {
	m := NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerAndEnvSetter(db, settings, tmuxNote, creator, attacher, killer, reconciler, resumer, profileSwitcher, resumeModer, agentCreator, registry, previewCapturer, envSetter)
	m.restart = restarter
	return m
}

// NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterRestarterAndInjector adds task 023's `R` inject-instead alternative for shell sessions:
// injector exports the env keys changed since env_dirty was last cleared
// directly into the selected session's live, already-running shell pane
// (never killing or relaunching it), then clears env_dirty exactly as a
// successful restart does. Until injector is wired, choosing "inject" in
// the `R` choice dialog fails with "injecting the environment is
// unavailable" rather than silently doing nothing; the dialog itself is
// only ever offered for a shell session (Restart, above, is unaffected).
func NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterRestarterAndInjector(db *store.Store, settings config.Settings, tmuxNote string, creator func(context.Context, service.ShellCreateInput) (store.Session, error), attacher func(context.Context, string) (*exec.Cmd, error), killer func(context.Context, store.Session) error, reconciler func(context.Context) error, resumer func(context.Context, string) (store.Session, service.ResumeOutcome, error), profileSwitcher func(context.Context, string, string) (store.Session, error), resumeModer func(context.Context, string, string) (store.Session, error), agentCreator func(context.Context, service.AgentCreateInput) (store.Session, error), registry *agent.Registry, previewCapturer func(context.Context, string) (tmux.PreviewCapture, error), envSetter func(context.Context, string, string, string) (store.Session, error), restarter func(context.Context, string) (store.Session, service.ResumeOutcome, error), injector func(context.Context, string) (store.Session, []string, error)) Model {
	m := NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterAndRestarter(db, settings, tmuxNote, creator, attacher, killer, reconciler, resumer, profileSwitcher, resumeModer, agentCreator, registry, previewCapturer, envSetter, restarter)
	m.inject = injector
	return m
}

// NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterRestarterInjectorAndDeleter adds task 105's `dd` delete action (SPEC §9/§11.4): deleter kills the
// selected session's live pane if one exists and tombstones the row
// (store.SoftDeleteSession) so it disappears from ListSessions
// immediately, restorable within task 106's grace window. It never
// touches the session's cwd or its conversation id/transcript. Until
// deleter is wired, submitting the confirm dialog fails with "deleting is
// unavailable" rather than silently doing nothing.
func NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterRestarterInjectorAndDeleter(db *store.Store, settings config.Settings, tmuxNote string, creator func(context.Context, service.ShellCreateInput) (store.Session, error), attacher func(context.Context, string) (*exec.Cmd, error), killer func(context.Context, store.Session) error, reconciler func(context.Context) error, resumer func(context.Context, string) (store.Session, service.ResumeOutcome, error), profileSwitcher func(context.Context, string, string) (store.Session, error), resumeModer func(context.Context, string, string) (store.Session, error), agentCreator func(context.Context, service.AgentCreateInput) (store.Session, error), registry *agent.Registry, previewCapturer func(context.Context, string) (tmux.PreviewCapture, error), envSetter func(context.Context, string, string, string) (store.Session, error), restarter func(context.Context, string) (store.Session, service.ResumeOutcome, error), injector func(context.Context, string) (store.Session, []string, error), deleter func(context.Context, store.Session) error) Model {
	m := NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterRestarterAndInjector(db, settings, tmuxNote, creator, attacher, killer, reconciler, resumer, profileSwitcher, resumeModer, agentCreator, registry, previewCapturer, envSetter, restarter, injector)
	m.deleteSvc = deleter
	return m
}

// NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterRestarterInjectorDeleterRestorerAndReaper adds task 106's grace-window half of `dd` (SPEC §9.2, requirements 2/23):
// restorer clears a tombstone (store.RestoreSession) so u can undo a
// completed delete within DECK_DELETE_GRACE_MS, and reaper permanently
// removes a tombstoned row (store.ReapSession) once that window's own
// tea.Tick fires without an intervening u. Both windows are scheduled
// against a real tea.Tick, not m.settings.Clock, so they keep advancing
// even while DECK_CLOCK is frozen -- exactly like DECK_UNDO_MS's own
// undoExpired tick already does for x (task 102). Until restorer/reaper
// are wired, u is a no-op for a deleted session and the grace-window tick
// clears the toast without ever reaping the row.
func NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterRestarterInjectorDeleterRestorerAndReaper(db *store.Store, settings config.Settings, tmuxNote string, creator func(context.Context, service.ShellCreateInput) (store.Session, error), attacher func(context.Context, string) (*exec.Cmd, error), killer func(context.Context, store.Session) error, reconciler func(context.Context) error, resumer func(context.Context, string) (store.Session, service.ResumeOutcome, error), profileSwitcher func(context.Context, string, string) (store.Session, error), resumeModer func(context.Context, string, string) (store.Session, error), agentCreator func(context.Context, service.AgentCreateInput) (store.Session, error), registry *agent.Registry, previewCapturer func(context.Context, string) (tmux.PreviewCapture, error), envSetter func(context.Context, string, string, string) (store.Session, error), restarter func(context.Context, string) (store.Session, service.ResumeOutcome, error), injector func(context.Context, string) (store.Session, []string, error), deleter func(context.Context, store.Session) error, restorer func(context.Context, string) (store.Session, error), reaper func(context.Context, string) error) Model {
	m := NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterRestarterInjectorAndDeleter(db, settings, tmuxNote, creator, attacher, killer, reconciler, resumer, profileSwitcher, resumeModer, agentCreator, registry, previewCapturer, envSetter, restarter, injector, deleter)
	m.restoreSvc = restorer
	m.reapSvc = reaper
	return m
}

// NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterRestarterInjectorDeleterRestorerReaperAndPurger adds task 110's non-default "purge conversation" choice inside the dd
// confirm dialog (SPEC.md:684-691, requirement 26): purger deletes exactly
// the path the dialog itself already resolved via the session's own
// adapter's declared TranscriptPaths (task 109) -- it is never called with
// a guessed or inferred path, and never with an empty one. Until purger is
// wired, choosing "purge" and submitting leaves the tombstone applied (as
// dd always has) but reports "purging the transcript is unavailable"
// rather than silently deleting nothing while claiming success.
func NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterRestarterInjectorDeleterRestorerReaperAndPurger(db *store.Store, settings config.Settings, tmuxNote string, creator func(context.Context, service.ShellCreateInput) (store.Session, error), attacher func(context.Context, string) (*exec.Cmd, error), killer func(context.Context, store.Session) error, reconciler func(context.Context) error, resumer func(context.Context, string) (store.Session, service.ResumeOutcome, error), profileSwitcher func(context.Context, string, string) (store.Session, error), resumeModer func(context.Context, string, string) (store.Session, error), agentCreator func(context.Context, service.AgentCreateInput) (store.Session, error), registry *agent.Registry, previewCapturer func(context.Context, string) (tmux.PreviewCapture, error), envSetter func(context.Context, string, string, string) (store.Session, error), restarter func(context.Context, string) (store.Session, service.ResumeOutcome, error), injector func(context.Context, string) (store.Session, []string, error), deleter func(context.Context, store.Session) error, restorer func(context.Context, string) (store.Session, error), reaper func(context.Context, string) error, purger func(context.Context, string) error) Model {
	m := NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterRestarterInjectorDeleterRestorerAndReaper(db, settings, tmuxNote, creator, attacher, killer, reconciler, resumer, profileSwitcher, resumeModer, agentCreator, registry, previewCapturer, envSetter, restarter, injector, deleter, restorer, reaper)
	m.purgeSvc = purger
	return m
}

// NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterRestarterInjectorDeleterRestorerReaperPurgerAndArchiver adds task 111's `A` (SPEC requirement 27): archiver kills the selected
// session's live pane first if one exists (offering "kill and archive" as
// one action rather than refusing) and then sets archived_at
// (store.ArchiveSession) -- a flag, never a status. Until archiver is
// wired, A reports "archiving is unavailable" rather than silently doing
// nothing.
func NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterRestarterInjectorDeleterRestorerReaperPurgerAndArchiver(db *store.Store, settings config.Settings, tmuxNote string, creator func(context.Context, service.ShellCreateInput) (store.Session, error), attacher func(context.Context, string) (*exec.Cmd, error), killer func(context.Context, store.Session) error, reconciler func(context.Context) error, resumer func(context.Context, string) (store.Session, service.ResumeOutcome, error), profileSwitcher func(context.Context, string, string) (store.Session, error), resumeModer func(context.Context, string, string) (store.Session, error), agentCreator func(context.Context, service.AgentCreateInput) (store.Session, error), registry *agent.Registry, previewCapturer func(context.Context, string) (tmux.PreviewCapture, error), envSetter func(context.Context, string, string, string) (store.Session, error), restarter func(context.Context, string) (store.Session, service.ResumeOutcome, error), injector func(context.Context, string) (store.Session, []string, error), deleter func(context.Context, store.Session) error, restorer func(context.Context, string) (store.Session, error), reaper func(context.Context, string) error, purger func(context.Context, string) error, archiver func(context.Context, store.Session) error) Model {
	m := NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterRestarterInjectorDeleterRestorerReaperAndPurger(db, settings, tmuxNote, creator, attacher, killer, reconciler, resumer, profileSwitcher, resumeModer, agentCreator, registry, previewCapturer, envSetter, restarter, injector, deleter, restorer, reaper, purger)
	m.archiveSvc = archiver
	return m
}

// NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterRestarterInjectorDeleterRestorerReaperPurgerArchiverAndRenamer adds task 013's rename action (SPEC §11.4, PRD requirement 31, I-8),
// reachable ONLY from inside the `i` detail dialog, never as a top-level
// key: renamer persists a new display name (service.Rename/
// store.RenameSession) and never touches the session's live tmux session
// -- deck's display name and tmux's own session name are decoupled by
// design, and the dialog states so on screen. Until renamer is wired, the
// rename sub-dialog reports "renaming is unavailable" rather than silently
// doing nothing.
func NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterRestarterInjectorDeleterRestorerReaperPurgerArchiverAndRenamer(db *store.Store, settings config.Settings, tmuxNote string, creator func(context.Context, service.ShellCreateInput) (store.Session, error), attacher func(context.Context, string) (*exec.Cmd, error), killer func(context.Context, store.Session) error, reconciler func(context.Context) error, resumer func(context.Context, string) (store.Session, service.ResumeOutcome, error), profileSwitcher func(context.Context, string, string) (store.Session, error), resumeModer func(context.Context, string, string) (store.Session, error), agentCreator func(context.Context, service.AgentCreateInput) (store.Session, error), registry *agent.Registry, previewCapturer func(context.Context, string) (tmux.PreviewCapture, error), envSetter func(context.Context, string, string, string) (store.Session, error), restarter func(context.Context, string) (store.Session, service.ResumeOutcome, error), injector func(context.Context, string) (store.Session, []string, error), deleter func(context.Context, store.Session) error, restorer func(context.Context, string) (store.Session, error), reaper func(context.Context, string) error, purger func(context.Context, string) error, archiver func(context.Context, store.Session) error, renamer func(context.Context, string, string) (store.Session, error)) Model {
	m := NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterRestarterInjectorDeleterRestorerReaperPurgerAndArchiver(db, settings, tmuxNote, creator, attacher, killer, reconciler, resumer, profileSwitcher, resumeModer, agentCreator, registry, previewCapturer, envSetter, restarter, injector, deleter, restorer, reaper, purger, archiver)
	m.renamer = renamer
	return m
}

// NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterRestarterInjectorDeleterRestorerReaperPurgerArchiverRenamerAndUnarchiver adds R71's `U` (SPEC.md:323-332, issue #8): unarchiver clears archived_at
// (service.Unarchive/store.UnarchiveSession) so a row hidden by `A`
// returns to the default list. It is the promised way out that resume's
// own archived-row refusal names, and it is reached through requirement
// 33's `/` filter, the only place an archived row is displayed at all.
// Until unarchiver is wired, `U` reports "unarchiving is unavailable"
// rather than silently doing nothing.
func NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterRestarterInjectorDeleterRestorerReaperPurgerArchiverRenamerAndUnarchiver(db *store.Store, settings config.Settings, tmuxNote string, creator func(context.Context, service.ShellCreateInput) (store.Session, error), attacher func(context.Context, string) (*exec.Cmd, error), killer func(context.Context, store.Session) error, reconciler func(context.Context) error, resumer func(context.Context, string) (store.Session, service.ResumeOutcome, error), profileSwitcher func(context.Context, string, string) (store.Session, error), resumeModer func(context.Context, string, string) (store.Session, error), agentCreator func(context.Context, service.AgentCreateInput) (store.Session, error), registry *agent.Registry, previewCapturer func(context.Context, string) (tmux.PreviewCapture, error), envSetter func(context.Context, string, string, string) (store.Session, error), restarter func(context.Context, string) (store.Session, service.ResumeOutcome, error), injector func(context.Context, string) (store.Session, []string, error), deleter func(context.Context, store.Session) error, restorer func(context.Context, string) (store.Session, error), reaper func(context.Context, string) error, purger func(context.Context, string) error, archiver func(context.Context, store.Session) error, renamer func(context.Context, string, string) (store.Session, error), unarchiver func(context.Context, string) (store.Session, error)) Model {
	m := NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterRestarterInjectorDeleterRestorerReaperPurgerArchiverAndRenamer(db, settings, tmuxNote, creator, attacher, killer, reconciler, resumer, profileSwitcher, resumeModer, agentCreator, registry, previewCapturer, envSetter, restarter, injector, deleter, restorer, reaper, purger, archiver, renamer)
	m.unarchiveSvc = unarchiver
	return m
}

// Init implements tea.Model: it returns the startup command batch.
func (m Model) Init() tea.Cmd {
	commands := []tea.Cmd{
		m.loadSessions,
		tea.Tick(m.settings.Reconcile, func(t time.Time) tea.Msg { return reconcileTick(t) }),
		tea.Tick(m.settings.Preview, func(t time.Time) tea.Msg { return previewTick(t) }),
	}
	if cmd := m.updateCheckCmd(); cmd != nil {
		commands = append(commands, cmd)
	}
	if cmd := m.updateRecheckCmd(); cmd != nil {
		commands = append(commands, cmd)
	}
	if cmd := m.skillAutoUpdateCmd(); cmd != nil {
		commands = append(commands, cmd)
	}
	if m.configReloader != nil {
		commands = append(commands, m.configPollTickCmd())
	}
	if m.settings.Animation {
		commands = append(commands, tea.Tick(m.settings.Preview, func(t time.Time) tea.Msg { return animationTick(t) }))
	}
	// task 016/R155, SPEC's "Display" bullet: a named profile sets the
	// terminal title `deck: <name>`; default sets none, as it never has --
	// so this command is only ever appended, never appended-then-cleared.
	if m.isNamedProfile() {
		commands = append(commands, tea.SetWindowTitle(fmt.Sprintf("deck: %s", m.settings.Profile)))
	}
	return tea.Batch(commands...)
}

// isNamedProfile reports whether m's settings resolved to a profile other
// than default (SPEC §3.4/R155): Settings.Profile is documented as "never
// empty" (config.go), but the empty check is kept anyway so a zero-value
// Settings in a hand-built test Model reads as default rather than named.
func (m Model) isNamedProfile() bool {
	return m.settings.Profile != "" && m.settings.Profile != config.DefaultProfile
}

func (m Model) loadSessions() tea.Msg {
	// generation (task 002, R143/R148, SPEC §11.9): captured here, at the
	// moment this reload is ISSUED -- see sessionsLoaded.generation's own
	// doc comment above for why m being a value receiver makes this safe.
	generation := m.entryRefusalGeneration
	if m.store == nil {
		return sessionsLoaded{generation: generation}
	}
	rows, err := m.store.ListSessions(context.Background())
	// cure-01-02: fetched on the SAME reload as sessions (never a separate
	// tea.Cmd), so a group created/renamed/deleted by another client is at
	// most one reload stale, exactly matching sessions' own staleness --
	// see groupSessions' own comment for why m.sessions alone cannot answer
	// "does this defined group have zero members right now".
	groups, groupsErr := m.store.ListGroups(context.Background())
	return sessionsLoaded{sessions: rows, err: err, groups: groups, groupsErr: groupsErr, generation: generation, hookHealth: m.loadHookHealth()}
}

// archivedSessionsLoaded carries task 123's fresh ListArchivedSessions
// result back into Update (SPEC requirement 33/I-10): loadArchivedSessions
// is issued every time `/` opens, so the filter's archived-side search
// pool is at most one keypress stale.
type archivedSessionsLoaded struct {
	sessions []store.Session
	err      error
}

// loadArchivedSessions is the `/` filter's own fetch of requirement 33's
// ONLY route back to an archived row: store.ListArchivedSessions, mirroring
// loadSessions' own no-store-attached degrade (an empty result, never a
// panic).
func (m Model) loadArchivedSessions() tea.Msg {
	if m.store == nil {
		return archivedSessionsLoaded{}
	}
	rows, err := m.store.ListArchivedSessions(context.Background())
	return archivedSessionsLoaded{sessions: rows, err: err}
}

// capturePreview issues exactly one read-only capture-pane for the
// currently selected row (SPEC requirement 21, task 017), or nil when there
// is no engine wired, no row to capture, the model is interactive (R185),
// or the preview panel is not shown
// this frame (requirement 27: no capture tick runs while the preview is
// below its floor and the sidebar has taken its space — task 021). The
// command captures the slug selected at the moment the tick fired, not
// whatever is selected when the reply arrives, so a selection change
// mid-flight cannot mislabel a frame.
func (m Model) capturePreview() tea.Cmd {
	if m.previewCapture == nil || !m.hasSelectedSession() {
		return nil
	}
	// R185 (GH #49): while interactive the grid is what the preview shows,
	// so no passive capture-pane runs at all.
	if m.interactive {
		return nil
	}
	if !m.computeLayout().PreviewShown {
		return nil
	}
	session, _ := m.selectedSession()
	capture := m.previewCapture
	generation := m.entryRefusalGeneration
	return func() tea.Msg {
		result, err := capture(context.Background(), session.Slug)
		return previewCaptured{sessionID: session.ID, capture: result, err: err, refusalGeneration: generation}
	}
}

// previewFitApplies reports whether passive preview fit is on and has
// something to act on at all: not interactive, a tmux socket configured, a
// selected session, and a preview panel actually shown.
func (m *Model) previewFitApplies() bool {
	return m.settings.PreviewFit && !m.interactive && m.tmuxClient.Socket != "" &&
		m.hasSelectedSession() && m.computeLayout().PreviewShown
}

// previewFitCandidate is previewFit's eligibility guard: it reports the
// selected session and the preview panel's content size when a passive fit
// should be scheduled for it now, and ok=false when any precondition fails.
func (m *Model) previewFitCandidate() (session store.Session, width, height int, ok bool) {
	if !m.previewFitApplies() {
		return store.Session{}, 0, 0, false
	}
	session, _ = m.selectedSession()
	if m.previewRefitPending && m.previewFitInFlight == "" && !m.takeoverActive() {
		m.previewFitSessionID, m.previewRefitPending = "", false
	}
	if session.ID == m.previewFitSessionID || m.previewFitInFlight != "" {
		return store.Session{}, 0, 0, false
	}
	width, height = m.previewContentSize()
	if width <= 0 || height < interactiveMinInnerRows {
		return store.Session{}, 0, 0, false
	}
	return session, width, height, true
}

// previewFit is steer 018 item 4's passive-preview fit (SPEC §11: "The
// preview fits the selected session's window to the panel"), issued
// alongside capturePreview on every previewTick. It returns nil -- issuing
// no tmux call at all -- whenever any of the properties SPEC §11 states
// are not met:
//
//   - [ui] preview_fit is off, there is no tmux client wired, no row is
//     selected, or the preview panel is not shown this frame (the same
//     guards capturePreview itself already applies);
//   - m.interactive is true: interactive mode OWNS the window's geometry
//     (claimed, recorded, restored on exit) and runs its own
//     FitWindowToPane at entry -- passive fit must never race that, or fit
//     a window a moment before/after ClaimWindowOwnership/
//     RestoreWindowGeometry touches the very same target;
//   - a passive fit is already in flight (m.previewFitInFlight non-empty):
//     previewFitSessionID is only written when an attempt COMPLETES, so
//     without this second half of the guard two ticks inside one tmux
//     round trip both issue a fit for the same still-unsettled selection
//     and the window is resized twice (task R63);
//   - the selected session's ID already matches m.previewFitSessionID:
//     this selection has already settled and been fit (or found not
//     applicable), so nothing re-issues a fit merely because the panel's
//     OWN geometry changed under a sidebar-width/layout-mode/terminal-
//     resize gesture with the selection unchanged (a host terminal resize
//     is the exception: previewRefitPending drops the latch once, R239);
//   - the preview content box is below interactiveMinInnerRows (SPEC
//     §11's "skipped below §11.9's 7-inner-row floor") or has no width:
//     a box that small is left cropped, exactly like interactive mode's
//     own entry refusal for the same floor, and never causes deck to enter
//     interactive mode as a side effect of navigating (this function never
//     starts a transport or claims ownership, only resize-window).
//
// An attached client is not an entry refusal here the way it is for
// enterInteractive (case 1): that refusal exists because interactive mode
// "needs a held size for its grid to stay correct" (SPEC §11.9), a
// property passive fit does not have -- it is best-effort, and "any
// attaching client re-expresses its own size under window-size latest and
// simply wins" is the stated, accepted outcome. Passive fit does read
// SessionAttachedCount, but to STAND DOWN rather than to refuse an entry:
// with a client attached there is no size to win, only a reflow to inflict
// on it, so the closure skips the resize and issues the unpin alone (see
// the attached-client return below).
//
// "Any attaching client simply wins" is only true because the fit UNPINS
// (FitWindowToPaneUnlessResized, below). `resize-window` writes `window-size
// manual` into the window options, which shadow the global `latest`, so a
// plain fit leaves the window unable to follow any later client at all:
// the operator's own report of this was pressing `a` on a row whose
// preview had been fitted and getting the full attach cropped to the
// preview panel's box -- and staying cropped, until an unrelated
// interactive mode exit happened to unset the option. Passive fit picks a
// size; it does not get to hold it against a client that actually wants
// the terminal.
//
// It DOES, however, stand down for a foreign LIVE claim (task 103's probe,
// task 124, SPEC §11.9 R102): after the round trip lands, the closure
// checks Client.ProbeWindowOwnership on the very same window it is about
// to resize, and issues no resize-window at all if that reads
// tmux.ClaimForeignLive. This is deliberately NOT a latching refusal --
// unlike previewFitSessionID's own coalescing, a foreign claim is read
// fresh on every attempt via previewFitDone's foreignLiveClaim (which,
// exactly like task 035's noLivePane, is never recorded as "settled"). A
// transient claim (someone else's `F` steal, or a plain attach that has
// since detached again) must not cost the session its fit for the rest of
// the model's lifetime merely because one tick happened to land while the
// claim was held -- the same reasoning task 035 already established for a
// momentarily-dead pane, applied here to a momentarily-claimed window. A
// probe transport error is treated the same as every other best-effort
// read in this function: fall through and attempt the fit anyway, rather
// than refuse on an unconfirmed read.
//
// The receiver is a POINTER because scheduling a fit is itself a state
// change: previewFitInFlight has to be marked before the command is handed
// to the event loop, or the very next tick can slip past the guard.
func (m *Model) previewFit() tea.Cmd {
	session, width, height, ok := m.previewFitCandidate()
	if !ok {
		return nil
	}
	client := m.tmuxClient
	slug := session.Slug
	sessionID := session.ID
	discounter := m.outputDiscount
	// Marked here, at SCHEDULING time, so a tick that fires while this
	// command is still running finds the guard closed. EVERY early return
	// inside the closure below therefore OWES a previewFitDone for this
	// same sessionID -- that message is the only thing that clears the
	// marker, and a path that returns anything else (or nil) wedges passive
	// fit for the rest of the session's lifetime.
	m.previewFitInFlight = sessionID
	if m.fitSelection == nil {
		m.fitSelection = &fitSelectionMirror{}
	}
	selection := m.fitSelection
	selection.set(sessionID)
	return func() tea.Msg {
		return fitSelectedPreviewPane(client, slug, sessionID, width, height, discounter, selection)
	}
}

// fitSelectionMirror is the selected session's ID as the event loop last left
// it, readable from the goroutine a passive fit runs on. Update publishes it
// at the end of every message (publishFitSelection), so by the time a frame
// shows a new selection, a fit for the old one already reads that it moved.
// A nil mirror reads as "still selected".
type fitSelectionMirror struct{ id atomic.Value }

func (s *fitSelectionMirror) set(id string) { s.id.Store(id) }

func (s *fitSelectionMirror) holds(id string) bool {
	if s == nil {
		return true
	}
	current, _ := s.id.Load().(string)
	return current == id
}

// publishFitSelection writes the model's selected session into its
// fitSelectionMirror, once one exists.
func publishFitSelection(next tea.Model) tea.Model {
	model, ok := next.(Model)
	if !ok || model.fitSelection == nil {
		return next
	}
	session, _ := model.selectedSession()
	model.fitSelection.set(session.ID)
	return model
}

// fitPreviewPane is fitSelectedPreviewPane with no selection to consult: the
// fit runs as if its session stays selected.
func fitPreviewPane(client tmux.Client, slug, sessionID string, width, height int, discounter OutputDiscounter) tea.Msg {
	return fitSelectedPreviewPane(client, slug, sessionID, width, height, discounter, nil)
}

// fitSelectedPreviewPane is the command previewFit schedules: it fits the
// session's window to the panel, or stands down. EVERY return owes a
// previewFitDone for sessionID, the only thing that clears previewFitInFlight.
//
// It never undoes a resize another process made (SPEC §11). It reads the
// window's size before anything else, and the fit stops without issuing
// another resize-window when, at any read before a resize, the window is not
// at the size the fit last saw or set (someone else resized it: settled, the
// next fit waits for the selection to change, like any resize after a fit),
// or the session is no longer the selected row (not settled: the row is fit
// when it is selected again).
func fitSelectedPreviewPane(client tmux.Client, slug, sessionID string, width, height int, discounter OutputDiscounter, selection *fitSelectionMirror) tea.Msg {
	ctx := context.Background()
	pane, ok, err := client.PreviewPane(ctx, slug)
	if err != nil || !ok {
		// No live pane (stopped/starting/archived/reaped) or a read
		// error: nothing to fit, and nothing to retry until the
		// selection changes again -- the same best-effort treatment
		// capturePreview's own previewCaptured{err} gives a transport
		// failure (it does not spam attachError every tick either).
		//
		// noLivePane: true (task 035) -- nothing was resized here, so
		// this return must NOT latch previewFitSessionID the way a
		// real fit attempt does. Without this, a session that has no
		// live pane right now permanently loses eligibility for every
		// future fit for the rest of the model's lifetime, even after
		// its pane later becomes live again while the row stays (or is
		// re-)selected -- see docs/reports/phase3g-034-previewfit-derivation.
		return previewFitDone{sessionID: sessionID, noLivePane: true}
	}
	windowTarget, err := tmux.SessionName(slug)
	if err != nil {
		return previewFitDone{sessionID: sessionID}
	}
	from, err := client.ReadWindowView(ctx, windowTarget)
	if err != nil {
		return previewFitDone{sessionID: sessionID}
	}
	if !selection.holds(sessionID) {
		return previewFitDone{sessionID: sessionID, selectionMoved: true}
	}
	if done, standDown := previewFitStandDown(ctx, client, windowTarget, sessionID, from, discounter); standDown {
		return done
	}
	// The fit no-ops (0 resize-window calls) when the pane already
	// matches width/height, so a settled selection whose window some
	// other action (an attaching client, a prior fit) has already brought
	// to the panel's own size costs nothing beyond the display-message
	// reads that discover that.
	//
	// Its unpin is what makes passive fit's "owning and restoring
	// nothing" true rather than merely intended -- see
	// FitWindowToPaneUnpinned's doc comment, and the paragraph on the crop
	// it removes above.
	issuedAt := time.Now() // R410: taken before the resize is issued
	keep := func() bool { return selection.holds(sessionID) }
	resizes, stop, _ := client.FitWindowToPaneUnlessResized(ctx, windowTarget, pane.ID, from, width, height, keep)
	if resizes > 0 && discounter != nil {
		// R305: the resize makes the pane's program redraw (SIGWINCH);
		// that output is deck's, not the agent's.
		discounter.Discount(sessionID, service.DiscountResize, issuedAt)
	}
	return previewFitDone{sessionID: sessionID, selectionMoved: stop == tmux.FitUnwanted}
}

// previewFitStandDown reports the two reasons passive fit must not resize.
//
// Task 103/124: a foreign LIVE claim on this window (someone else's `F`
// steal, or a plain attach) means passive fit must stand down -- resizing a
// window another live process now holds races whatever that process is doing
// with it. foreignLiveClaim: true (not noLivePane) so this does NOT latch
// previewFitSessionID: the claim is read fresh on every attempt, exactly like
// task 035's no-live-pane return, so the session regains eligibility the
// moment the claim clears without waiting for the selection to change.
//
// A real tmux client is attached to this session (a full `a` attach,
// someone's plain `tmux attach`): under `window-size latest` that client owns
// the window's size, so a fit here picks a size it cannot hold -- the unpin
// below hands it straight back -- and the two resizes it costs are a visible
// reflow of a terminal somebody is looking at. So skip the resize and issue
// only the unpin, which is the part that matters while a client is attached:
// it releases any pin an EARLIER preview fit left on the window, so the
// attach cannot stay cropped to a preview-sized box. That is SPEC §3.3's
// promise that deck's own preview never crops a full attach, kept from the
// preview side too, not only from `a`'s. A foreign live claim is handled
// first, so an interactive holder's deliberate pin is never the one released
// here. clientAttached, exactly like foreignLiveClaim, does NOT latch: the
// attach is transient and the row must regain its fit the moment the client
// detaches.
func previewFitStandDown(ctx context.Context, client tmux.Client, windowTarget, sessionID string, from tmux.WindowView, discounter OutputDiscounter) (previewFitDone, bool) {
	if state, perr := client.ProbeWindowOwnership(ctx, windowTarget); perr == nil && state == tmux.ClaimForeignLive {
		return previewFitDone{sessionID: sessionID, foreignLiveClaim: true}, true
	}
	if attached, aerr := client.SessionAttachedCount(ctx, windowTarget); aerr == nil && attached > 0 {
		// R305/R411: releasing a pin resizes the window back under the
		// attached client, so the pane repaints; the instant is taken before
		// the unpin is issued.
		if discounter != nil {
			discounter.Discount(sessionID, service.DiscountResize, time.Now())
		}
		// Only while the window still looks as this fit read it (size, pin and
		// whether the pin is window-local): a resize or pin another process made
		// since is theirs.
		_, _ = client.UnpinWindowSizeIfAt(ctx, windowTarget, from)
		return previewFitDone{sessionID: sessionID, clientAttached: true}, true
	}
	return previewFitDone{}, false
}

// Task 012: one eligibility predicate per action, each taking the
// candidate session and nothing else, so the key cases below (and any
// batch/marked-set variant of the same action) share exactly one place
// that decides whether the action applies to a given row instead of
// deciding it inline in the case body. Where the switch case currently
// has no per-session refusal (Y/A/dd today act on any selected row; the
// service, not this switch, is the authority), the predicate is
// unconditionally true -- it still exists so a future restriction has
// one place to land rather than being added ad hoc to the case body.

// canAcknowledge reports whether Y may act on session: only a row that is
// not yet acknowledged (R176). Both the footer's Y slot and the Y key
// handler consult this one predicate, so Y is never offered or acted on for
// a row that has nothing left to acknowledge.
func canAcknowledge(session store.Session) bool {
	return !session.StatusSeen()
}

// canKill reports whether x may act on session: any row that is not
// already stopped. Both the footer's x slot and the single-row key
// handler (case "x" below) consult this exact function -- the handler
// used to defer to the service's own verdict instead, back when a
// stopped row could still be hiding a live tmux pane under
// `remain-on-exit failed` (#6). That gap is closed on the reconcile side
// now: internal/service/reconcile.go's crashed-pane collect-on-sight
// (reconcile.go:68-79) tears down a dead pane's tmux session regardless
// of the stored status, and repairTerminalRowWithLivePane (SPEC §7,
// reconcile.go:215-235) corrects a stopped row -- or an error row that
// itself already carries a pane-exit or tmux/user-sourced verdict -- back to
// a non-terminal status once it still has a genuinely live pane; a hook- or
// probe-sourced error with no pane-exit verdict is left alone (finding F40,
// task 901), since SPEC §7's transition table allows that error with no pane
// death at all. Either way a row this predicate reads as stopped has already
// had its corpse collected or its row repaired by the time the UI sees it,
// so canKill no longer needs a live service round trip to be trustworthy.
func canKill(session store.Session) bool {
	return session.Status != "stopped"
}

// canUnarchive reports whether U may act on session: only a row that is
// actually archived.
func canUnarchive(session store.Session) bool {
	return session.ArchivedAt != 0
}

// canArchive reports whether A may act on session at all: only a row that
// is not already archived, mirroring canUnarchive's complement so the two
// never both accept the same row. This is the single R80/review-finding-2
// definition of A's eligibility -- both the footer's curated A/U slot
// (task 014, SPEC §11.3: "the eligible one of A/U") and the `A` key
// handler (case "A" below) consult this exact function, never a parallel
// copy of its logic, so "the footer offers A" and "pressing A does
// something" can never disagree about the same row. The name says nothing
// about the footer on purpose: the predicate belongs to the action, not to
// one of its two callers (it used to be named for the footer while the
// handler still had a second, always-true predicate of its own -- the very
// parallel definition finding 2 rejected).
func canArchive(session store.Session) bool {
	return session.ArchivedAt == 0
}

// canResume reports whether r may act on session: a stopped row, or an ended
// error row that never got a conversation id (service.CanResume, R486).
func (m Model) canResume(session store.Session) bool {
	caps, _ := m.agentCapabilities(session.Agent)
	return service.CanResume(session, caps)
}

// canRestart reports whether R may act on session: any row that is not
// already stopped (r resumes a stopped one, and an ended id-less error row).
func canRestart(session store.Session) bool {
	return session.Status != "stopped"
}

// canDelete reports whether dd may act on session. Deleting accepts any
// row, live or archived (the live pane is killed first, in the same
// action), so this is always true.
func canDelete(_ store.Session) bool {
	return true
}

// canReachPane reports whether the two pane-reaching keys -- `↵` (enter
// interactive mode) and `a` (attach) -- may act on session. Both handlers
// (enterInteractive, attachSelected) refuse a stopped row with the same
// "resume it first" message, because a stopped session has no pane to
// reach at all, so that one session-level rule lives here and both of
// them plus the footer (task 013) read it from the same place. The
// refusals that are NOT properties of the selection -- no tmux socket, a
// preview box below interactiveMinInnerRows, a bystander already attached
// to the window -- deliberately stay in enterInteractive: they are
// properties of the terminal and of the tmux server, and §11.3's
// eligibility question is asked of the selection.
func canReachPane(session store.Session) bool {
	return session.Status != "stopped"
}

// canShowDetail reports whether i may act on session: the detail dialog
// describes any row there is, live, stopped or archived, so its handler's
// only refusal is an empty list -- which footerRowEligible answers before
// this is ever consulted.
func canShowDetail(_ store.Session) bool {
	return true
}

// canSwitchProfile reports whether P may act on session: only an agent
// that has a permission profile at all (SPEC §5/§8 -- a shell session has
// none, and case "P" says exactly that when asked). It hangs off Model
// rather than being a bare function because the answer comes from
// m.agentCapabilities, which is configuration, not row state.
func (m Model) canSwitchProfile(session store.Session) bool {
	_, applicable := m.agentCapabilities(session.Agent)
	return applicable
}

// canPinResume reports whether p may act on session: only an agent whose
// adapter assigns a conversation id, since pinning is a statement about
// which conversation the next launch resumes.
func (m Model) canPinResume(session store.Session) bool {
	caps, applicable := m.agentCapabilities(session.Agent)
	return applicable && caps.AssignsConversationID
}

// resumableWithNoConversationIDYet reports whether session's adapter is
// resumable but mints its own conversation id (SPEC §8.2/PRD R125, codex
// today) and the row has not yet had one adopted from its own first hook.
// This is a normal STATE, not a launch failure: codex mints its conversation
// id on the agent's first prompt, never at launch, so a row can sit here for
// a while with a live pane. `R` consults this before ever calling Restart,
// which would kill a pane that could hold a conversation deck cannot name.
// `r` does not: a row whose process has ended is relaunched plainly (R486).
func (m Model) resumableWithNoConversationIDYet(session store.Session) bool {
	caps, applicable := m.agentCapabilities(session.Agent)
	return applicable && caps.MintsOwnConversationID() && session.ConversationID == ""
}

// Update implements tea.Model: it routes one message to its handler and
// returns the next model and command.
func (m Model) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	i1Trace("enter", message, m.selected)
	i1TraceSessions(m)
	// cure-01-01-2 (R133): heal the stored scroll offset against the
	// grid's REAL current scrollback length on every message, not only
	// inside scrollInteractiveByLines/Page (cure-01-01's narrower fix).
	// Nothing notifies Update when a resize reseeds the grid with a
	// shorter or empty real history, or when interactive_transport =
	// capture's poll loop replaces it wholesale with a visible-only
	// re-seed -- both change what RenderRows would clamp to without
	// either scroll helper ever running, so the ONLY reliable place left
	// to catch a stored offset gone stale-high that way is whatever
	// message happens to arrive next. healInteractiveScrollOffsetFromRender
	// is itself a no-op whenever m.interactive is false or no live grid
	// with a real emulator is installed, so this never snaps an offset
	// that has nothing real to clamp against.
	m = m.healInteractiveScrollOffsetFromRender()
	prev := m
	next, cmd := m.dispatchMessage(message)
	next, cmd = m.releaseHeldReload(next, cmd)
	next, cmd = releaseHeldRefit(next, cmd)
	next = observeDwellAfterUpdate(next)
	next = publishFitSelection(next)
	return stampFooterNotes(prev, next, cmd)
}

// releaseHeldRefit applies a host resize that was held back because a modal
// or the settings takeover covered the preview (R239 case 5, SPEC §11): the
// transition that closes the last covering screen, or the fit that was in
// flight finishing, schedules the re-fit in that same update, with no
// previewTick or further user event. Nothing is scheduled while a screen
// still covers the preview or a fit is in flight, and previewFit itself
// keeps its own eligibility guards (fit applies, size above the floor).
func releaseHeldRefit(next tea.Model, cmd tea.Cmd) (tea.Model, tea.Cmd) {
	model, ok := next.(Model)
	if !ok || !model.previewRefitPending || model.previewFitInFlight != "" || model.takeoverActive() {
		return next, cmd
	}
	fit := model.previewFit()
	if fit == nil {
		return model, cmd
	}
	return model, tea.Batch(cmd, fit)
}

// messageHandler is one entry of the Update dispatch table: the handler
// for one concrete message type, with the type assertion already done.
type messageHandler func(Model, tea.Msg) (tea.Model, tea.Cmd)

// handlerFor adapts a typed per-message handler (a Model method expression)
// to the table's uniform signature.
func handlerFor[T tea.Msg](handle func(Model, T) (tea.Model, tea.Cmd)) messageHandler {
	return func(m Model, msg tea.Msg) (tea.Model, tea.Cmd) {
		return handle(m, msg.(T))
	}
}

// messageHandlers maps a message's concrete type to its handler. It is
// filled in by init, not a package-level initialiser: the handlers reach
// Update again (a coalesced key replays through it), and an initialiser
// would make that an initialisation cycle.
var messageHandlers map[reflect.Type]messageHandler

func init() {
	messageHandlers = map[reflect.Type]messageHandler{
		reflect.TypeFor[tea.WindowSizeMsg]():              handlerFor(Model.onWindowSizeMsg),
		reflect.TypeFor[sessionsLoaded]():                 handlerFor(Model.onSessionsLoaded),
		reflect.TypeFor[archivedSessionsLoaded]():         handlerFor(Model.onArchivedSessionsLoaded),
		reflect.TypeFor[eventLogLoaded]():                 handlerFor(Model.onEventLogLoaded),
		reflect.TypeFor[detailDroppedHookLoaded]():        handlerFor(Model.onDetailDroppedHookLoaded),
		reflect.TypeFor[shellCreated]():                   handlerFor(Model.onShellCreated),
		reflect.TypeFor[attachFinished]():                 handlerFor(Model.onAttachFinished),
		reflect.TypeFor[sessionKilled]():                  handlerFor(Model.onSessionKilled),
		reflect.TypeFor[undoExpired]():                    handlerFor(Model.onUndoExpired),
		reflect.TypeFor[sessionsPinned]():                 handlerFor(Model.onSessionsPinned),
		reflect.TypeFor[sessionAcknowledged]():            handlerFor(Model.onSessionAcknowledged),
		reflect.TypeFor[sessionEngaged]():                 handlerFor(Model.onSessionEngaged),
		reflect.TypeFor[sessionViewed]():                  handlerFor(Model.onSessionViewed),
		reflect.TypeFor[sessionArchived]():                handlerFor(Model.onSessionArchived),
		reflect.TypeFor[archiveUndoExpired]():             handlerFor(Model.onArchiveUndoExpired),
		reflect.TypeFor[footerNoteExpired]():              handlerFor(Model.onFooterNoteExpired),
		reflect.TypeFor[skillAutoUpdated]():               handlerFor(Model.onSkillAutoUpdated),
		reflect.TypeFor[updateChecked]():                  handlerFor(Model.onUpdateChecked),
		reflect.TypeFor[updateRecheckTick]():              handlerFor(Model.onUpdateRecheckTick),
		reflect.TypeFor[updateInstalledMsg]():             handlerFor(Model.onUpdateInstalled),
		reflect.TypeFor[updateFailedMsg]():                handlerFor(Model.onUpdateFailed),
		reflect.TypeFor[teardownHookNoteExpired]():        handlerFor(Model.onTeardownHookNoteExpired),
		reflect.TypeFor[sessionDeleted]():                 handlerFor(Model.onSessionDeleted),
		reflect.TypeFor[deleteGraceExpired]():             handlerFor(Model.onDeleteGraceExpired),
		reflect.TypeFor[sessionRestored]():                handlerFor(Model.onSessionRestored),
		reflect.TypeFor[sessionUnarchived]():              handlerFor(Model.onSessionUnarchived),
		reflect.TypeFor[sessionReaped]():                  handlerFor(Model.onSessionReaped),
		reflect.TypeFor[sessionsBulkKilled]():             handlerFor(Model.onSessionsBulkKilled),
		reflect.TypeFor[batchUndoExpired]():               handlerFor(Model.onBatchUndoExpired),
		reflect.TypeFor[sessionsBulkResumed]():            handlerFor(Model.onSessionsBulkResumed),
		reflect.TypeFor[sessionsBulkDeleted]():            handlerFor(Model.onSessionsBulkDeleted),
		reflect.TypeFor[batchDeleteGraceExpired]():        handlerFor(Model.onBatchDeleteGraceExpired),
		reflect.TypeFor[sessionsBulkReaped]():             handlerFor(Model.onSessionsBulkReaped),
		reflect.TypeFor[sessionsBulkRestored]():           handlerFor(Model.onSessionsBulkRestored),
		reflect.TypeFor[uiStatePersisted]():               handlerFor(Model.onUIStatePersisted),
		reflect.TypeFor[sessionResumed]():                 handlerFor(Model.onSessionResumed),
		reflect.TypeFor[sessionRestarted]():               handlerFor(Model.onSessionRestarted),
		reflect.TypeFor[envInjected]():                    handlerFor(Model.onEnvInjected),
		reflect.TypeFor[profileSwitched]():                handlerFor(Model.onProfileSwitched),
		reflect.TypeFor[resumeModeChanged]():              handlerFor(Model.onResumeModeChanged),
		reflect.TypeFor[sessionRenamed]():                 handlerFor(Model.onSessionRenamed),
		reflect.TypeFor[launchInputsSaved]():              handlerFor(Model.onLaunchInputsSaved),
		reflect.TypeFor[sessionGroupMoved]():              handlerFor(Model.onSessionGroupMoved),
		reflect.TypeFor[envEdited]():                      handlerFor(Model.onEnvEdited),
		reflect.TypeFor[reconcileTick]():                  handlerFor(Model.onReconcileTick),
		reflect.TypeFor[previewTick]():                    handlerFor(Model.onPreviewTick),
		reflect.TypeFor[configPollTick]():                 handlerFor(Model.onConfigPollTick),
		reflect.TypeFor[configPolled]():                   handlerFor(Model.onConfigPolled),
		reflect.TypeFor[interactiveDisplacementChecked](): handlerFor(Model.onInteractiveDisplacementChecked),
		reflect.TypeFor[previewFitDone]():                 handlerFor(Model.onPreviewFitDone),
		reflect.TypeFor[entryRefusalHolderRecheckDone]():  handlerFor(Model.onEntryRefusalHolderRecheckDone),
		reflect.TypeFor[previewCaptured]():                handlerFor(Model.onPreviewCaptured),
		reflect.TypeFor[animationTick]():                  handlerFor(Model.onAnimationTick),
		reflect.TypeFor[tea.FocusMsg]():                   handlerFor(Model.onWindowFocus),
		reflect.TypeFor[tea.BlurMsg]():                    handlerFor(Model.onWindowBlur),
		reflect.TypeFor[tea.KeyMsg]():                     handlerFor(Model.onKeyMsg),
		reflect.TypeFor[tea.MouseMsg]():                   handlerFor(Model.onMouseMsg),
	}
}

// dispatchMessage routes message to the handler registered for its concrete
// type; a message with none goes straight to updateTail.
func (m Model) dispatchMessage(message tea.Msg) (tea.Model, tea.Cmd) {
	if handle, ok := messageHandlers[reflect.TypeOf(message)]; ok {
		return handle(m, message)
	}
	return m.updateTail(message)
}

// updateTail is what Update does with a message after (or instead of) its
// own handler: Shift+PgUp/PgDn, which bubbletea reports as an unknown CSI
// sequence, scroll the interactive scrollback by a page; anything else is
// ignored.
func (m Model) updateTail(message tea.Msg) (tea.Model, tea.Cmd) {
	if dir, ok := shiftPageScrollDir(message); ok {
		return m.scrollInteractiveByPage(dir)
	}
	return m, nil
}

// takeoverActive reports whether a modal or full-screen view (the settings
// takeover included) replaces the main frame, i.e. the preview is not on
// screen.
func (m Model) takeoverActive() bool {
	for _, screen := range viewScreens {
		if screen.active(m) {
			return true
		}
	}
	return false
}

// onWindowSizeMsg takes the host terminal's new size. R239 (#75): until this
// was fixed the handler stored the size and returned, so the tmux window
// behind the preview was only re-fitted when the selection changed (the
// previewFitSessionID latch) and an interactive grid was never resized at
// all; both waited for an unrelated click. A resize to the size already held
// does nothing (no tmux call).
func (m Model) onWindowSizeMsg(msg tea.WindowSizeMsg) (tea.Model, tea.Cmd) {
	previousWidth, previousHeight := m.width, m.height
	m.width, m.height = msg.Width, msg.Height
	if msg.Width == previousWidth && msg.Height == previousHeight {
		return m, nil
	}
	if !m.interactive {
		if previousWidth == 0 && previousHeight == 0 {
			// The first size ever reported: the first previewTick fits.
			return m, nil
		}
		m.previewRefitPending = true
		return m, m.previewFit()
	}
	return m.onWindowSizeInteractive()
}

// onWindowSizeInteractive is the interactive half of onWindowSizeMsg.
func (m Model) onWindowSizeInteractive() (tea.Model, tea.Cmd) {
	// PRD Part II requirement 48/task 204 (review finding F3's second
	// half): the floor check in enterInteractive only ever ran AT
	// ENTRY. previewTitle/previewContentSize recompute the preview
	// box's inner size on every render, so a terminal shrink WHILE
	// already interactive was never re-checked against
	// interactiveMinInnerRows at all -- deck stayed interactive and
	// simply rendered into a box below the measured floor, the same
	// degrade-instead-of-refuse defect 201/203 fixed for entry.
	// Checked here, right after m.width/m.height take the new size and
	// before anything else looks at them, using the exact same
	// previewContentSize arithmetic and interactiveMinInnerRows
	// constant enterInteractive's own floor check uses, so the two can
	// never disagree about what counts as below the floor.
	if m.interactive {
		if width, height := m.previewContentSize(); width <= 0 || height < interactiveMinInnerRows {
			session, _ := m.interactiveTargetSession()
			next, cmd := m.exitInteractive()
			m = next.(Model)
			// Kept short (task 009/R143, GH #38) for the same reason
			// enterInteractiveBody's own row-floor message is: the
			// banner draws this inside the preview panel's own width,
			// which at the requirement's own 80x9 godog fixture leaves
			// too little room for the old, longer sentence to survive
			// centerTruncate's ellipsis without losing the "N inner
			// rows"/"7-row floor" phrases this package's own tests and
			// features/interactive_refusals.feature assert on.
			m.setEntryRefusal(session.ID, entryRefusalShrank, fmt.Sprintf("%d inner rows, below the %d-row floor", height, interactiveMinInnerRows))
			return m, cmd
		}
	}
	m.resizeInteractiveToPreview()
	return m, nil
}

func (m Model) onSessionsLoaded(msg sessionsLoaded) (tea.Model, tea.Cmd) {
	if msg.reconciled {
		m.reconciling = false
	}
	// cure-01-02: applied regardless of msg.err, matching
	// archivedSessionsLoaded's own error-preserves-the-last-good-frame
	// convention -- a failed groups read leaves m.allGroups at its
	// previous value rather than wiping it, and a groups-read failure
	// never blocks the sessions half of this message from applying.
	if msg.groupsErr == nil {
		m.allGroups = msg.groups
		m.refreshSettingsGroupsAfterReload()
	}
	m.hookHealth = msg.hookHealth
	if msg.err != nil {
		m.sessionsReloadNote = "Cannot read sessions: " + msg.err.Error()
	} else {
		m.sessionsReloadNote = ""
		m.applyReloadedSessions(msg)
	}
	return m, nil
}

// refreshSettingsGroupsAfterReload is onSessionsLoaded's refresh of the settings
// takeover's Groups panel; the caller has established the groups read succeeded.
func (m *Model) refreshSettingsGroupsAfterReload() {
	if !m.settingsOpen || !m.settingsOnGroupsCategory() {
		return
	}
	// B2: the settings takeover's own Groups panel (m.settingsGroups)
	// is a live per-render store snapshot (computeAvailableGroups'
	// own doc comment) recomputed only from the Groups-panel key
	// paths themselves (create/rename/delete commits) -- the
	// ORDINARY periodic/on-demand reload that lands here never
	// touched it, so a create/rename/delete applied from a second
	// client (the shared-state-db precedent this package already
	// tests, group_shared_state_db_test.go) stayed invisible in an
	// already-open Groups panel until the user next pressed n/r/d
	// themselves. Refreshed here too, gated on the panel actually
	// being open on the groups category (never unconditionally --
	// there is no reason to pay a live store.ListGroups() call while
	// the panel is closed or on some other category), and reselected
	// by the currently selected row's durable group id (never by
	// index -- an edit elsewhere in the list must not silently move
	// the selection off the group the user is looking at). Only on a
	// successful groups read: msg.groupsErr != nil must leave
	// m.settingsGroups at its previous value, exactly like
	// m.allGroups just above -- a transient read failure is not a
	// reason to blank out an already-open panel. This never touches
	// m.settingsGroupCreating/Renaming/EditID/EditValue (the n/r
	// typing sub-mode) or m.settingsEdits (staged scalar edits): the
	// ordinary reload has never reset either, and this fix keeps it
	// that way.
	var selectedGroupID int64
	if g, ok := m.settingsSelectedGroup(); ok {
		selectedGroupID = g.ID
	}
	m.settingsGroups = m.computeAvailableGroups()
	if selectedGroupID != 0 {
		m.selectSettingsGroupByID(selectedGroupID)
	}
	if m.settingsGroupIndex >= len(m.settingsGroups) && m.settingsGroupIndex > 0 {
		m.settingsGroupIndex--
	}
}

// applyReloadedSessions is onSessionsLoaded's success path: it installs the
// freshly loaded session list and re-derives selection, scroll and the entry
// refusal from it.
func (m *Model) applyReloadedSessions(msg sessionsLoaded) {
	// cure-01-01-3 (R143/R148, SPEC §11.9): the pre-reload selected
	// session identity, captured before m.baseSessions/m.sessions/
	// m.selected are touched below by ANYTHING this branch does --
	// the sort/resort, the preserve-by-id-then-clamp dance, the
	// header promotion, and the newly-created-session intent below
	// all move m.selected through this same reload, and
	// clearEntryRefusalIfSelectedSessionChanged (entry_refusal.go)
	// needs the BEFORE value to tell a genuine identity change
	// (refused alpha's row now selecting freshly-created beta, or
	// the selected row disappearing outright) apart from a resort
	// that lands the SAME session at a new index or cursor.
	prevSelectedSession, prevSelectedOK := m.selectedSession()
	// SPEC requirements 28/29/30 (task 023's sort, task 024's
	// grouping): every load renders in attention order, not
	// store order, so the sidebar's group order itself follows
	// each group's most urgent member (see SPEC §11's
	// illustration: "service-a" leads with two waiting rows,
	// "infra" follows with only an error) exactly as
	// groupSessions' own "first appearance in m.sessions"
	// bucketing already promises once m.sessions is in this
	// order.
	var selectedID string
	selectedWasRow := false
	if idx, ok := m.selected.SessionIndex(); ok {
		selectedWasRow = true
		if idx >= 0 && idx < len(m.sessions) {
			selectedID = m.sessions[idx].ID
		}
	}
	// cure-01-05 follow-up (task 022 sweep): fail-before was
	// cmd/deck's TestDeckBinaryRefreshesAllConcurrentClients timing
	// out waiting for "resumable" at 2bb61a8 -- a concurrent client
	// that starts before any session exists has its zero-value
	// rowCursor(0) promoted to a header cursor by the header-only-
	// load fix below (cursorNamesVisibleStop/nearestVisibleSelection),
	// and that header stays selected forever after, even once a
	// session appears in its own, still-uncollapsed bucket:
	// cursorNamesVisibleStop trivially returns true for any header
	// whose bucket still exists, so the transition was never caught.
	// selectedGroupHadNoRows (group.go) captures that, from the
	// PRE-reload session list (m.sessions, not yet overwritten
	// below), BEFORE selectVisibleStopAfterReload gets a chance to
	// act on it further down.
	selectedGroupHadNoRows := m.selectedGroupHadNoRows()
	// cure-01-01-2 (R136/SPEC §11): selectedGroupHadNoRows alone
	// cannot tell a deliberate navigation stop on an existing,
	// still-empty header (other groups already have visible rows)
	// apart from the ONE case the promotion below actually exists
	// for -- a brand new client whose zero-value cursor got
	// auto-promoted to a header because there was NOTHING ELSE to
	// select yet (TestCure0105FirstSessionUnderHeaderOnlyLoadFollowsSelection,
	// task 022 sweep). hadNoSessionsAtAll captures that distinction
	// from the SAME pre-reload m.sessions: true only when the WHOLE
	// sidebar was header-only, never merely this one bucket among
	// others. A user who pressed g/Down/etc to land on an existing
	// empty header while other sessions were already on screen
	// keeps that header across a background arrival with no local
	// creation intent (TestReview113ExplicitHeaderSurvivesBackgroundArrival).
	hadNoSessionsAtAll := len(m.sessions) == 0
	// sortSessionsByAttentionStable, not the plain
	// sortSessionsByAttention: a genuine tie on both rank and
	// StatusAt (task 005/I-1's finding -- two co-created sessions
	// promoted running in the same reconcile pass round to the
	// same millisecond) must not silently swap two rows' relative
	// order out from under an in-flight k/m/j idiom just because
	// their random UUIDs happen to compare the "wrong" way; see
	// sortSessionsByAttentionStable's own doc comment
	// (internal/tui/attention.go) and
	// docs/reports/phase3d-i1-rootcause.md.
	//
	// Task 123/I-10: sorted into baseSessions, never m.sessions
	// directly, so a filter query in force survives the periodic
	// reconcile tick's own reload instead of being silently
	// clobbered by it the moment ListSessions' own (archive-free)
	// result lands.
	//
	// Task 305 (R53), REMOVED by task 011 (R129): this used to
	// compute attentionOrder unconditionally so a non-attention
	// render could still borrow it for workspace GROUP order via
	// reorderPreservingGrouping (deleted this task). R129 makes
	// group order alphabetical, case-insensitive, default always
	// last (internal/tui/group.go's groupSortsBefore) --
	// deliberately not attention-ranked -- so attentionOrder is
	// only ever needed for the order==SortOrderAttention branch
	// itself now; grouping (when on) buckets whatever m.baseSessions
	// ends up as here, with each bucket's OWN row order following
	// that same resolved order untouched (groupSessions' own
	// first-appearance-within-a-bucket rule).
	m.baseSessions = m.sortReloaded(msg.sessions)
	m.sessions = m.filteredSessions()
	// A header cursor (task 012/D.1) needs none of this: its own
	// identity is a durable group id, never an m.sessions index, so
	// a reload that changes which indices exist never invalidates
	// it -- this preserve-by-id/clamp dance is a ROW cursor's own
	// problem exclusively.
	m.preserveSelectedRow(selectedWasRow, selectedID)
	// cure-01-05 (R137/F6): the preserve-by-id/clamp dance above only
	// ever produces a row index that is IN BOUNDS -- it says nothing
	// about whether that row (or an untouched header cursor) is a
	// stop this reload's own sidebar still renders as visible. A
	// persisted fold can land a restart's very first reload on a row
	// hidden by its own collapsed group; a filter query that costs a
	// selected header its last match removes that header's bucket
	// entirely; and a header-only load (every group has zero members)
	// leaves a fresh model's zero-value row cursor naming no row at
	// all. cursorNamesVisibleStop catches all three, and
	// nearestVisibleSelection walks onto whatever visible stop -- a
	// header included -- sits nearest, never a hidden row or an
	// absent header (SPEC's own "selection never lands on a hidden
	// row" for §11.8, extended here to a header whose bucket the
	// filter itself removed), and selectVisibleStopAfterReload
	// (group.go) also walks a still-valid header cursor onto its own
	// bucket's first row when selectedGroupHadNoRows says this reload
	// is the one that just gave that header something to show (task
	// 022 sweep follow-up above). cure-01-01-3 (R136/R137, SPEC
	// §11): this promotion exists ONLY for the automatic
	// zero-value-cursor case
	// (TestCure0105FirstSessionUnderHeaderOnlyLoadFollowsSelection) --
	// gated on !m.selectedByUser so a header the user actually walked
	// onto (g/Down etc, setSelection's own seam) keeps its identity
	// across a background arrival even when the WHOLE sidebar was
	// header-only at the time
	// (TestReview132ExplicitHeaderOnEmptySidebarSurvivesBackgroundArrival,
	// fail-before 10c5021).
	m.selectVisibleStopAfterReload(selectedGroupHadNoRows && hadNoSessionsAtAll && !m.selectedByUser)
	// Requirement 52: the one-shot new-session intent (see
	// pendingSelectSessionID's doc comment) overrides the
	// preserved-selection result above whenever the id it is
	// waiting for has actually arrived in the FILTERED list --
	// never m.baseSessions -- so a live filter query that hides
	// the new session leaves the selection (and the query)
	// untouched instead of yanking the view to a row the filter
	// itself is hiding. cure-01-01-2 (R137): the new session's own
	// group may be folded (a create issued while the sidebar has
	// that group collapsed) -- selecting a row its own fold hides
	// satisfies neither "selects the newly created session" nor
	// "exposes its complete row", so the group is unfolded first,
	// exactly as if the user had pressed Right/c themselves.
	m.applyPendingSelectIntent()
	// cure-01-05 (R136/SPEC §11: "the viewport follows the
	// selection"): whatever m.selected ended up as above -- the SAME
	// row/header the preserve-by-id path kept, the stop
	// cursorNamesVisibleStop's fallback just normalized onto, or
	// pendingSelectSessionID's own fresh row -- may have moved to a
	// different rendered position than it held before this reload
	// (a rename that changes a header's alphabetical slot is the
	// clearest case), so the scroll offset a PRIOR render computed is
	// not assumed to still be valid. followSelectionViewport is a
	// no-op when the selection is already fully in view.
	//
	// R142/GH #40: a live wheel drift is the one exception -- while
	// m.sidebarScrollDrifted, this reload must keep the wheel's own
	// offset (only re-clamped to the possibly-changed entry count,
	// clampDriftedSidebarScroll) rather than snapping the viewport
	// back onto the selection, which m.selected above already keeps
	// tracking by id off screen.
	m.followReloadedSelection()
	// SPEC §11.9 (task 008/R143, GH #38): "clears ... when a later
	// tick finds the reason gone (... the session started)" for the
	// entryRefusalStopped kind -- read against the JUST-refreshed
	// m.sessions above, not the pre-reload snapshot.
	m.clearEntryRefusalIfSessionStarted(msg.generation)
	// cure-01-01-3 (R143/R148, SPEC §11.9): every other lifetime edge
	// this reload can cause -- the preserve-by-id dance landing on a
	// DIFFERENT session (never possible by id, but the clamp-to-last
	// fallback and the visible-stop normalization above can both
	// change WHICH session ends up selected), the selected row
	// disappearing outright (removed mid-refusal, restored later),
	// and the newly-created-session intent (pendingSelectSessionID)
	// landing on its own fresh row -- are all just "the selected
	// session's identity differs from what it was before this
	// reload" to clearEntryRefusalIfSelectedSessionChanged, compared
	// against prevSelectedSession/prevSelectedOK captured at the top
	// of this branch, before any of the above ran. A resort that
	// preserves the SAME selected session (TestIndependentSameSession
	// ResortKeepsRefusal) leaves this a no-op, exactly like
	// setSelection's own c != m.selected guard.
	m.clearEntryRefusalIfSelectedSessionChanged(prevSelectedSession.ID, prevSelectedOK)
}

// sortReloaded is the sort onSessionsLoaded applies to a freshly loaded
// session list, honouring the resolved [ui] sort_order.
func (m *Model) sortReloaded(loaded []store.Session) []store.Session {
	order, _ := m.effectiveSortOrder()
	switch order {
	case SortOrderAttention:
		return sortSessionsByAttentionStableHeld(m.baseSessions, loaded, m.engagementHold())
	default:
		return sortSessionsByOrder(m.baseSessions, loaded, order, m.settings.OutputBucket)
	}
}

// preserveSelectedRow keeps a selected ROW on its session across a reload (by
// id), clamping to the last row when that session is gone.
func (m *Model) preserveSelectedRow(selectedWasRow bool, selectedID string) {
	if selectedWasRow {
		if idx := indexOfSessionID(m.sessions, selectedID); idx >= 0 {
			m.selected = rowCursor(idx)
		} else if idx, _ := m.selected.SessionIndex(); idx >= len(m.sessions) {
			m.selected = rowCursor(max(0, len(m.sessions)-1))
		}
	}
}

// applyPendingSelectIntent fulfils the one-shot new-session selection intent
// once its session id has arrived in the filtered list.
func (m *Model) applyPendingSelectIntent() {
	if m.pendingSelectSessionID != "" {
		if idx := indexOfSessionID(m.sessions, m.pendingSelectSessionID); idx >= 0 {
			if gid := sessionGroupID(m.sessions[idx]); m.isGroupCollapsed(gid) {
				m.setGroupCollapsed(gid, false)
			}
			m.selected = rowCursor(idx)
			m.pendingSelectSessionID = ""
			// cure-01-03 (R142, SPEC §11): fulfilling this one-shot
			// new-session selection intent is itself an intentional
			// selection-follow operation -- SPEC's own "the
			// newly-created session is selected and visible" rule --
			// so it ends any wheel drift in force and always brings the
			// new row into view, rather than deferring to the plain
			// drift-preserving branch below (which exists for an
			// ordinary background reload/re-sort that names no new
			// selection intent at all).
			m.sidebarScrollDrifted = false
			m.scrollSessionIntoView(idx)
		}
	}
}

// followReloadedSelection re-clamps a wheel-drifted sidebar or otherwise keeps
// the viewport on the selection after a reload.
func (m *Model) followReloadedSelection() {
	if m.sidebarScrollDrifted {
		m.clampDriftedSidebarScroll()
	} else {
		m.followSelectionViewport()
	}
}

func (m Model) onArchivedSessionsLoaded(msg archivedSessionsLoaded) (tea.Model, tea.Cmd) {
	// Task 123/I-10: refreshes the filter's archived-side search pool.
	// A failed fetch leaves the previous pool in place rather than
	// wiping it to empty, matching sessionsLoaded's own
	// error-preserves-the-last-good-frame convention elsewhere in
	// this switch.
	//
	// cure-01-01-2 (R136/SPEC §11): this used to only clamp a raw row
	// index into bounds, which says nothing about whether that index
	// (or an untouched header cursor) still names a visible stop --
	// an archive match disappearing can empty a selected header's
	// bucket entirely, or leave a row cursor's OWN session gone while
	// the survivor's group is folded. Mirrors sessionsLoaded's own
	// preserve-by-id-then-normalize dance immediately above; no
	// pendingSelectSessionID override applies here (an archived-pool
	// refresh is never a local creation) and no header ever gains a
	// row from this path, so selectVisibleStopAfterReload's promotion
	// branch is never armed (false).
	//
	// cure-01-01-3 (R143/R148, SPEC §11.9): prevSelectedSession/
	// prevSelectedOK, captured here before anything below touches
	// m.sessions/m.selected, is sessionsLoaded's own identical
	// "before" snapshot for clearEntryRefusalIfSelectedSessionChanged
	// -- an archived-list refresh is exactly as capable of moving the
	// selection onto a different session (or off the selected row
	// entirely) as an ordinary session-list refresh is.
	prevSelectedSession, prevSelectedOK := m.selectedSession()
	var selectedID string
	selectedWasRow := false
	if idx, ok := m.selected.SessionIndex(); ok {
		selectedWasRow = true
		if idx >= 0 && idx < len(m.sessions) {
			selectedID = m.sessions[idx].ID
		}
	}
	if msg.err == nil {
		m.archivedSessions = msg.sessions
	}
	m.sessions = m.filteredSessions()
	if selectedWasRow {
		if idx := indexOfSessionID(m.sessions, selectedID); idx >= 0 {
			m.selected = rowCursor(idx)
		} else if idx, _ := m.selected.SessionIndex(); idx >= len(m.sessions) {
			m.selected = rowCursor(max(0, len(m.sessions)-1))
		}
	}
	m.selectVisibleStopAfterReload(false)
	// R142/GH #40: an archived-pool refresh is a background reload
	// too, so a live wheel drift keeps its own (re-clamped) offset
	// here exactly as it does in sessionsLoaded above.
	if m.sidebarScrollDrifted {
		m.clampDriftedSidebarScroll()
	} else {
		m.followSelectionViewport()
	}
	// cure-01-01-3 (R143/R148, SPEC §11.9): see sessionsLoaded's own
	// identical call above -- an archived-list refresh clears a
	// previous entry refusal exactly when the selected session's
	// identity actually changed, and retains it when the same session
	// stayed selected across the refresh.
	m.clearEntryRefusalIfSelectedSessionChanged(prevSelectedSession.ID, prevSelectedOK)
	return m, nil
}

func (m Model) onEventLogLoaded(msg eventLogLoaded) (tea.Model, tea.Cmd) {
	// R61 (steer 3e-001 §6.3): the ONE place loadEventLog's result is
	// consumed. m.eventLogRows/m.eventLogErr are what eventLogBody
	// renders; a stale reply arriving after Esc already closed the
	// dialog is harmless (the fields are simply unused until the next
	// "E" reopens and resets them again).
	m.eventLogRows = msg.events
	m.eventLogErr = msg.err
	return m, nil
}

func (m Model) onDetailDroppedHookLoaded(msg detailDroppedHookLoaded) (tea.Model, tea.Cmd) {
	// R90/task 033, R61: the ONE place loadDetailDroppedHook's result is
	// consumed. Applied only when msg.sessionID still names the pending
	// target the "i" key handler set (see detailDroppedHookSessionID's
	// own comment) -- a mismatch means this reply belongs to a session
	// the dialog has since moved past, and is discarded rather than
	// rendered against the wrong row. A read error also leaves
	// detailDroppedHookFound false: this field is supplementary detail,
	// not a state the dialog needs to report failing to load the way
	// eventLogErr does for the whole `E` log.
	if msg.sessionID == m.detailDroppedHookSessionID && msg.err == nil {
		m.detailDroppedHookFound = msg.found
		m.detailDroppedHookEvent = msg.event
		m.detailHookFound, m.detailHookRun = msg.hookFound, msg.hookRun
	}
	return m, nil
}

func (m Model) onShellCreated(msg shellCreated) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.createError = msg.err.Error()
		return m, nil
	}
	m.creating, m.createError = false, ""
	// Requirement 52: record the freshly created session's id as a
	// one-shot select-this-row intent (see pendingSelectSessionID's
	// doc comment) -- it does not exist in m.sessions yet, so the
	// selection itself is applied once loadSessions' own
	// sessionsLoaded actually contains it, never here.
	m.pendingSelectSessionID = msg.session.ID
	// GH #52: the same create also arms the auto-enter intent
	// (armAutoEnter, auto_enter.go), keyed by the same id, under
	// [ui] attach_on_new.
	m.armAutoEnter(msg.session.ID, m.settings.AttachOnNew)
	// Task 024 (SPEC.md:1364-1367): a create only ever promotes the
	// default on SUCCESS, never on submit -- this is the one branch
	// where that already holds (the err != nil branch above returns
	// before reaching here, and Esc/abandon never produces this msg at
	// all). msg.session.Agent, not m.createAgent, is what actually got
	// created -- store.CreateSession/service.CreateAgent are the ones
	// that set it ("shell" for the shell path, service.shell.go:114),
	// so this is correct even if the dialog's own fields have since
	// moved on. Updating m.lastCreateAgent here (not only via the
	// async persist below) is what lets the very next "n" in this same
	// run see it without a store round trip in that render path.
	m.lastCreateAgent = msg.session.Agent
	cmds := []tea.Cmd{m.loadSessions, m.persistLastCreateAgent(msg.session.Agent)}
	// R130's counterpart: EVERY successful create updates the remembered
	// group, including one into the structural default group -- "the last
	// group created into" means the last one, not the last NAMED one, so a
	// create into default must leave the next modal (and the next launch)
	// opening on default rather than on a named group the user has since
	// moved off. msg.session.GroupID == nil IS default, recorded as id 0
	// (SetLastCreateGroup's own doc comment: 0 clears the ui_state row,
	// which GetLastCreateGroup reads back as default). msg.session.GroupID,
	// not m.createGroupID, is what actually got created, for the same
	// reason msg.session.Agent is used above.
	createdGroupID := int64(0)
	if msg.session.GroupID != nil {
		createdGroupID = *msg.session.GroupID
	}
	m.lastCreateGroupID = createdGroupID
	cmds = append(cmds, m.persistLastCreateGroup(createdGroupID))
	return m, tea.Batch(cmds...)
}

func (m Model) onAttachFinished(msg attachFinished) (tea.Model, tea.Cmd) {
	if m.outputDiscount != nil && m.attachingSessionID != "" {
		// R410: the instant the client's exit was seen (msg.at), taken as its
		// wait returned, before the drain, the terminal restore and the re-fit.
		endedAt := msg.at
		if endedAt.IsZero() {
			endedAt = time.Now()
		}
		m.outputDiscount.AttachEnded(m.attachingSessionID, endedAt)
	}
	// The trigger engages the episode the watcher observed it on, never the
	// row as a reload delivered since has it: a newer prompt sharing the
	// stamp, or one dated by a stepped-back clock, stays unseen.
	var engaged tea.Cmd
	if msg.engaged != "" && m.attachingSessionID != "" && msg.observed.ID == m.attachingSessionID {
		engaged = m.engageRow(msg.engaged, msg.observed)
	}
	m.attachingSessionID = ""
	m.reportEngagementWrites(msg.writes)
	if msg.err != nil {
		m.setAttachError("Cannot attach: " + msg.err.Error())
	}
	// The attach just resized this window to the departing client's own
	// terminal (that is the whole point of releaseForeignPreviewPin),
	// and tmux leaves it there when the client detaches -- so the row
	// the user comes back to is the one row passive fit's coalescing
	// would otherwise never re-fit, exactly the case SPEC §11 already
	// carves out for a relaunch: "a fit already satisfied for the
	// selected session must not suppress the fit the new pane needs".
	// Clearing the latch licenses precisely one fit on the next tick.
	// It is not conditioned on msg.err: a failed ExecProcess may still
	// have attached, and briefly, before it failed.
	m.previewFitSessionID = ""
	// Steer 005: tea.ExecProcess (attachSelected, above) brackets the real
	// tmux client's attach with bubbletea's own ReleaseTerminal/
	// RestoreTerminal (ExecProcess doc, tea.go:184-188), which restores only
	// altScreenWasActive/bpWasActive/reportFocus -- there is no
	// mouseWasActive field anywhere in bubbletea v1, so mouse reporting
	// enabled once at startup via tea.WithMouseCellMotion() (cmd/deck/main.go)
	// never comes back after tmux's own DECRST-on-detach turns it off. Emit
	// the same tea.EnableMouseCellMotion the startup ProgramOption would have
	// enabled, gated by the SAME m.settings.Mouse condition so a user who
	// asked for mouse off ([ui] mouse=false / DECK_MOUSE=0) does not get it
	// silently switched back on by one attach/detach cycle.
	if m.settings.Mouse {
		return m, tea.Batch(m.loadSessions, tea.EnableMouseCellMotion, engaged)
	}
	return m, tea.Batch(m.loadSessions, engaged)
}

// reportEngagementWrites surfaces the first failed seen write a full attach's
// watcher issued while it ran.
func (m *Model) reportEngagementWrites(writes []sessionEngaged) {
	for _, write := range writes {
		if write.err != nil {
			m.setAttachError("Cannot mark seen: " + write.err.Error())
			return
		}
	}
}

func (m Model) onSessionKilled(msg sessionKilled) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.setAttachError("Cannot kill: " + msg.err.Error())
		return m, nil
	}
	m.setAttachError("")
	m.undoSessionID = msg.session.ID
	m.undoSessionName = msg.session.Name
	m.undoGeneration++
	generation := m.undoGeneration
	return m, tea.Batch(m.loadSessions, tea.Tick(m.settings.Undo, func(_ time.Time) tea.Msg { return undoExpired(generation) }))
}

func (m Model) onUndoExpired(msg undoExpired) (tea.Model, tea.Cmd) {
	if int(msg) == m.undoGeneration {
		m.undoSessionID, m.undoSessionName = "", ""
	}
	return m, nil
}

func (m Model) onSessionsPinned(msg sessionsPinned) (tea.Model, tea.Cmd) {
	// task 010 (SPEC §11's pin rule, R159): the store write already
	// happened inside the tea.Cmd (setSessionsPinnedCmd) that produced
	// this message -- this case only reports the outcome and reloads,
	// mirroring sessionAcknowledged just below. A pin/unpin never opens
	// an undo toast (SPEC names none for it, unlike x/A/dd) -- pressing
	// p again is its own undo.
	if msg.err != nil {
		m.setAttachError("Cannot update pin: " + msg.err.Error())
		return m, nil
	}
	m.setAttachError("")
	return m, m.loadSessions
}

func (m Model) onSessionAcknowledged(msg sessionAcknowledged) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.setAttachError("Cannot acknowledge: " + msg.err.Error())
		return m, nil
	}
	m.setAttachError("")
	return m, m.loadSessions
}

func (m Model) onSessionArchived(msg sessionArchived) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		// R72: a failed submit stays in the dialog and says why, exactly as
		// sessionDeleted's own failure does with deleteNote -- closing the
		// dialog on failure would leave the operator with a vanished dialog
		// and an unarchived row.
		m.archiveNote = "Cannot archive: " + msg.err.Error()
		m.setAttachError("Cannot archive: " + msg.err.Error())
		return m, nil
	}
	m.archiveConfirming = false
	m.archiveNote = ""
	m.setAttachError("")
	// R72 (SPEC.md:752): a successful archive says what happened and offers
	// `u`, on its own DECK_UNDO_MS window. msg.session is the row the dialog
	// named, captured before the archive's kill step, so its status here is
	// the pre-archive one -- "not stopped" is exactly the case where the
	// archive also killed a live agent, which is what the toast reports.
	m.archiveUndoSessionID = msg.session.ID
	m.archiveUndoSessionName = msg.session.Name
	m.archiveUndoKilled = msg.session.Status != "stopped"
	// SPEC §9.2: Archive runs the session's own post_destroy and then the
	// global one, so either being configured means a teardown hook ran for
	// this archive -- which is what makes the undo's own toast ("the next r
	// rebuilds") true rather than noise on a session with no hook at all.
	m.archiveUndoHookRan = msg.session.PostDestroy != "" || m.settings.PostDestroy != ""
	m.archiveUndoGeneration++
	archiveGeneration := m.archiveUndoGeneration
	// The archive half of task 012's M10 (kill_delete_undo.feature:561,
	// sweep at 27aed642e3e): the frame rendered for THIS message raises the
	// "Killed and archived" toast, so it must not also still list the row
	// the toast says was archived -- a client sampling it saw both together.
	// Hide the row in this same Update, exactly as onSessionDeleted does;
	// m.loadSessions below stays the authoritative reconciliation.
	m.dropSessionRow(msg.session.ID)
	cmds := []tea.Cmd{m.loadSessions, tea.Tick(m.settings.Undo, func(_ time.Time) tea.Msg { return archiveUndoExpired(archiveGeneration) })}
	if msg.hookMessage != "" {
		// task 042 (findings §1): the archive itself already committed --
		// runPostDestroy's own hook failure never blocks or reverses it --
		// so this toast is purely informational, on its own DECK_UNDO_MS
		// window, exactly like archiveUndoneRebuildNoteLines above.
		m.teardownHookNote = msg.hookMessage
		m.teardownHookNoteGeneration++
		teardownGeneration := m.teardownHookNoteGeneration
		cmds = append(cmds, tea.Tick(m.settings.Undo, func(_ time.Time) tea.Msg { return teardownHookNoteExpired(teardownGeneration) }))
	}
	return m, tea.Batch(cmds...)
}

func (m Model) onArchiveUndoExpired(msg archiveUndoExpired) (tea.Model, tea.Cmd) {
	if int(msg) == m.archiveUndoGeneration {
		m.archiveUndoSessionID, m.archiveUndoSessionName = "", ""
		m.archiveUndoKilled = false
		m.archiveUndoHookRan = false
	}
	return m, nil
}

func (m Model) onTeardownHookNoteExpired(msg teardownHookNoteExpired) (tea.Model, tea.Cmd) {
	if int(msg) == m.teardownHookNoteGeneration {
		m.teardownHookNote = ""
	}
	return m, nil
}

func (m Model) onSessionDeleted(msg sessionDeleted) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.deleteNote = "Cannot delete: " + msg.err.Error()
		return m, nil
	}
	m.deleteConfirming = false
	m.deleteNote = ""
	m.deletePurgeValue = ""
	m.deletePurgePath = ""
	m.deletePurgeOK = false
	if msg.purgeErr != nil {
		m.setAttachError("Deleted, but purge failed: " + msg.purgeErr.Error())
	} else {
		m.setAttachError("")
	}
	m.deleteUndoSessionID = msg.session.ID
	m.deleteUndoSessionName = msg.session.Name
	m.deleteUndoGeneration++
	generation := m.deleteUndoGeneration
	// task 012 (M10, kill_delete_undo.feature:75, CI run 36828007039):
	// SPEC.md:1085 promises the deleted row is "Hidden immediately", but
	// the only thing that used to make that happen was scheduling
	// m.loadSessions below as its own tea.Cmd -- a goroutine whose
	// sessionsLoaded result lands on a LATER Update call. The frame
	// rendered for THIS message (closing the confirm dialog and raising
	// the "Deleted — press u to undo" toast) still carried the stale,
	// pre-delete session list, so a client sampling a frame in that
	// window could see the undo toast and the deleted row's own
	// still-"starting" sidebar line together. Remove the just-deleted
	// session from m.baseSessions/m.sessions synchronously, in the same
	// Update call, so this frame already reflects the deletion; the
	// m.loadSessions reload below still runs to pick up any other
	// concurrent change and remains the authoritative reconciliation.
	m.dropSessionRow(msg.session.ID)
	cmds := []tea.Cmd{m.loadSessions, tea.Tick(m.settings.DeleteGrace, func(_ time.Time) tea.Msg { return deleteGraceExpired(generation) })}
	if msg.hookMessage != "" {
		// task 042 (findings §1): mirrors the sessionArchived branch above
		// exactly -- the delete itself already committed, so this toast is
		// purely informational, on its own DECK_UNDO_MS window (never tied
		// to DeleteGrace, which reaps the tombstone, not this note).
		cmds = append(cmds, m.raiseTeardownHookNote(msg.hookMessage))
	}
	return m, tea.Batch(cmds...)
}

// dropSessionRow removes a just-deleted or just-archived session from
// baseSessions and the derived view, then keeps the cursor on the row it was
// on (by id), or clamps it into range when that row was the dropped one.
func (m *Model) dropSessionRow(deletedID string) {
	var selectedID string
	selectedWasRow := false
	if idx, ok := m.selected.SessionIndex(); ok {
		selectedWasRow = true
		if idx >= 0 && idx < len(m.sessions) {
			selectedID = m.sessions[idx].ID
		}
	}
	filtered := m.baseSessions[:0:0]
	for _, s := range m.baseSessions {
		if s.ID != deletedID {
			filtered = append(filtered, s)
		}
	}
	m.baseSessions = filtered
	m.sessions = m.filteredSessions()
	if !selectedWasRow {
		return
	}
	if idx := indexOfSessionID(m.sessions, selectedID); idx >= 0 {
		m.selected = rowCursor(idx)
	} else if idx, _ := m.selected.SessionIndex(); idx >= len(m.sessions) {
		m.selected = rowCursor(max(0, len(m.sessions)-1))
	}
}

// raiseTeardownHookNote shows a delete's post-destroy hook message and
// returns the tick that expires it on its own DECK_UNDO_MS window.
func (m *Model) raiseTeardownHookNote(message string) tea.Cmd {
	m.teardownHookNote = message
	m.teardownHookNoteGeneration++
	teardownGeneration := m.teardownHookNoteGeneration
	return tea.Tick(m.settings.Undo, func(_ time.Time) tea.Msg { return teardownHookNoteExpired(teardownGeneration) })
}

func (m Model) onDeleteGraceExpired(msg deleteGraceExpired) (tea.Model, tea.Cmd) {
	if int(msg) != m.deleteUndoGeneration || m.deleteUndoSessionID == "" {
		return m, nil
	}
	sessionID := m.deleteUndoSessionID
	m.deleteUndoSessionID, m.deleteUndoSessionName = "", ""
	if m.reapSvc == nil {
		return m, nil
	}
	return m, func() tea.Msg {
		return sessionReaped{err: m.reapSvc(context.Background(), sessionID)}
	}
}

func (m Model) onSessionRestored(msg sessionRestored) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.setAttachError("Cannot restore: " + msg.err.Error())
		return m, nil
	}
	m.setAttachError("")
	return m, m.loadSessions
}

func (m Model) onSessionUnarchived(msg sessionUnarchived) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.setAttachError("Cannot unarchive: " + msg.err.Error())
		return m, nil
	}
	m.setAttachError("")
	if msg.teardownHookRan {
		// SPEC.md:508 / help's Hooks section: a post_destroy that ran is not
		// undone by u -- the row comes back stopped and the next r rebuilds
		// whatever the hook released. Say so; the note expires on the footer
		// notes' [ui] note_timeout tick (R283), which Update schedules.
		m.archiveUndoneRebuildNote = true
		m.archiveUndoneRebuildGeneration++
	}
	// Both loads, not just loadSessions: the row is in m.sessions only
	// because m.archivedSessions still holds it (requirement 33's
	// filter pool), so refreshing the default list alone would leave a
	// stale archived copy behind it -- filteredSessions de-duplicates
	// by id, keeping the fresh baseSessions row, and the archived pool
	// drops it on its own reload.
	return m, tea.Batch(m.loadSessions, m.loadArchivedSessions)
}

func (m Model) onSessionReaped(msg sessionReaped) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.setAttachError("Cannot reap: " + msg.err.Error())
	}
	return m, nil
}

func (m Model) onSessionsBulkKilled(msg sessionsBulkKilled) (tea.Model, tea.Cmd) {
	var succeeded []string
	var firstErr error
	for i, s := range msg.sessions {
		if msg.errs[i] != nil {
			if firstErr == nil {
				firstErr = msg.errs[i]
			}
			continue
		}
		succeeded = append(succeeded, s.ID)
	}
	if firstErr != nil {
		m.setAttachError("Cannot kill: " + firstErr.Error())
	} else {
		m.setAttachError("")
	}
	if len(succeeded) == 0 {
		return m, m.loadSessions
	}
	m.batchUndoSessionIDs = succeeded
	m.batchUndoGeneration++
	generation := m.batchUndoGeneration
	return m, tea.Batch(m.loadSessions, tea.Tick(m.settings.Undo, func(_ time.Time) tea.Msg { return batchUndoExpired(generation) }))
}

func (m Model) onBatchUndoExpired(msg batchUndoExpired) (tea.Model, tea.Cmd) {
	if int(msg) == m.batchUndoGeneration {
		m.batchUndoSessionIDs = nil
	}
	return m, nil
}

func (m Model) onSessionsBulkResumed(msg sessionsBulkResumed) (tea.Model, tea.Cmd) {
	// R117: mirrors the single-session sessionResumed clear -- only the
	// sessions this batch actually launched a pane for (ResumeStarted,
	// no error) are eligible to invalidate the latch, and only when the
	// latch currently names one of them. This runs BEFORE the error
	// report and independently of it: a batch `u` can restore some
	// sessions and fail on others, and the restored ones still created
	// panes whose geometry the latch would otherwise keep stale.
	for i, id := range msg.sessionIDs {
		if i < len(msg.errs) && msg.errs[i] != nil {
			continue
		}
		if i < len(msg.outcomes) && msg.outcomes[i] == service.ResumeStarted && id == m.previewFitSessionID {
			m.previewFitSessionID = ""
			break
		}
	}
	m.setAttachError("")
	for _, err := range msg.errs {
		if err != nil {
			m.setAttachError("Cannot resume: " + err.Error())
			break
		}
	}
	return m, m.loadSessions
}

func (m Model) onSessionsBulkDeleted(msg sessionsBulkDeleted) (tea.Model, tea.Cmd) {
	sum := summariseBulkDelete(msg)
	m.deleteConfirming = false
	m.deleteNote = ""
	m.setAttachError(bulkDeleteAttachError(sum.firstErr, sum.firstPurgeErr))
	cmds := []tea.Cmd{m.loadSessions}
	if len(sum.hookNotes) > 0 {
		// Same DECK_UNDO_MS window and same generation counter as the
		// single-row A/dd toasts above (never DeleteGrace, which reaps
		// the tombstones rather than clearing this note).
		m.teardownHookNote = strings.Join(sum.hookNotes, "; ")
		m.teardownHookNoteGeneration++
		teardownGeneration := m.teardownHookNoteGeneration
		cmds = append(cmds, tea.Tick(m.settings.Undo, func(_ time.Time) tea.Msg { return teardownHookNoteExpired(teardownGeneration) }))
	}
	// R131's destructive branch: the batch has now committed, so the
	// group row settings routed here goes too -- only when every member's
	// delete actually succeeded, since a group that still holds a live
	// member must keep its row (a partial failure leaves both the row and
	// the surviving members alone, with firstErr already on screen).
	// Cleared unconditionally: this batch is over either way, and a later
	// ordinary dd must never inherit it.
	m.deleteBulkGroup(sum.firstErr)
	if len(sum.succeeded) == 0 {
		return m, tea.Batch(cmds...)
	}
	m.batchDeleteUndoSessionIDs = sum.succeeded
	m.batchDeleteUndoGeneration++
	generation := m.batchDeleteUndoGeneration
	cmds = append(cmds, tea.Tick(m.settings.DeleteGrace, func(_ time.Time) tea.Msg { return batchDeleteGraceExpired(generation) }))
	return m, tea.Batch(cmds...)
}

// bulkHookNote is one bulk row's hook message, name-prefixed here and bare in
// the single-row branch: a bulk dd's note can carry several rows, so which
// row a failure belongs to is only recoverable from the prefix.
func bulkHookNote(s store.Session, message string) string {
	label := s.Name
	if label == "" {
		label = s.ID
	}
	return label + ": " + message
}

// summariseBulkDelete folds a bulk delete's per-row results into the ids that
// were deleted, the first delete error, the first purge error and the
// teardown-hook notes.
// bulkDeleteSummary is a bulk delete's per-row results folded together.
type bulkDeleteSummary struct {
	succeeded     []string
	firstErr      error
	firstPurgeErr error
	hookNotes     []string
}

func summariseBulkDelete(msg sessionsBulkDeleted) bulkDeleteSummary {
	var sum bulkDeleteSummary
	// cure-01-05: mirrors firstErr exactly, but for the batch's own purge
	// outcomes -- only ever populated for a row whose delete succeeded
	// (msg.purgeErrs' own doc), so this never masks a delete failure the
	// firstErr branch below already reports.
	// task 048: the hook messages are collected for EVERY row, whether
	// that row's delete errored or not -- runPostDestroy is fail-open
	// and its message is about the hook, not about the delete, so a row
	// that failed to delete can still have a hook worth reporting.
	for i, s := range msg.sessions {
		if i < len(msg.hookMessages) && msg.hookMessages[i] != "" {
			sum.hookNotes = append(sum.hookNotes, bulkHookNote(s, msg.hookMessages[i]))
		}
		if i < len(msg.purgeErrs) && msg.purgeErrs[i] != nil && sum.firstPurgeErr == nil {
			sum.firstPurgeErr = msg.purgeErrs[i]
		}
		if msg.errs[i] != nil {
			if sum.firstErr == nil {
				sum.firstErr = msg.errs[i]
			}
			continue
		}
		sum.succeeded = append(sum.succeeded, s.ID)
	}
	return sum
}

// bulkDeleteAttachError is the attach-error line for a finished bulk delete.
func bulkDeleteAttachError(firstErr, firstPurgeErr error) string {
	switch {
	case firstErr != nil:
		return "Cannot delete: " + firstErr.Error()
	case firstPurgeErr != nil:
		return "Deleted, but purge failed: " + firstPurgeErr.Error()
	default:
		return ""
	}
}

// deleteBulkGroup finishes a settings-routed group delete (R131's destructive
// branch): the group row goes once every member's delete succeeded.
func (m *Model) deleteBulkGroup(firstErr error) {
	groupID := m.bulkDeleteGroupID
	if groupID == 0 {
		return
	}
	groupName := m.bulkDeleteGroupName
	m.bulkDeleteGroupID = 0
	m.bulkDeleteGroupName = ""
	if firstErr == nil && m.store != nil {
		if err := m.store.DeleteGroup(context.Background(), groupID); err != nil {
			m.setAttachError("Cannot delete group " + groupName + ": " + err.Error())
		} else if m.settingsOpen {
			// Only meaningful if something reopened settings in the
			// meantime; `,` recomputes this snapshot on open anyway.
			m.settingsGroups = m.computeAvailableGroups()
		}
	}
}

func (m Model) onBatchDeleteGraceExpired(msg batchDeleteGraceExpired) (tea.Model, tea.Cmd) {
	if int(msg) != m.batchDeleteUndoGeneration || len(m.batchDeleteUndoSessionIDs) == 0 {
		return m, nil
	}
	ids := m.batchDeleteUndoSessionIDs
	m.batchDeleteUndoSessionIDs = nil
	if m.reapSvc == nil {
		return m, nil
	}
	reapSvc := m.reapSvc
	return m, func() tea.Msg {
		result := sessionsBulkReaped{}
		for _, id := range ids {
			result.errs = append(result.errs, reapSvc(context.Background(), id))
		}
		return result
	}
}

func (m Model) onSessionsBulkReaped(msg sessionsBulkReaped) (tea.Model, tea.Cmd) {
	for _, err := range msg.errs {
		if err != nil {
			m.setAttachError("Cannot reap: " + err.Error())
			return m, nil
		}
	}
	return m, nil
}

func (m Model) onSessionsBulkRestored(msg sessionsBulkRestored) (tea.Model, tea.Cmd) {
	for _, err := range msg.errs {
		if err != nil {
			m.setAttachError("Cannot restore: " + err.Error())
			return m, m.loadSessions
		}
	}
	m.setAttachError("")
	return m, m.loadSessions
}

func (m Model) onUIStatePersisted(msg uiStatePersisted) (tea.Model, tea.Cmd) {
	// A failed write to ui_state is not load-bearing (SPEC §11.2): the
	// pin/width already changed in memory and keeps rendering; only the
	// error note surfaces so a persistent failure is still visible.
	if msg.err != nil {
		m.setAttachError("Cannot persist layout: " + msg.err.Error())
	}
	return m, nil
}

// replaceListedSession swaps the freshly returned row for the listed one
// with the same id, if the list still shows it.
func (m *Model) replaceListedSession(session store.Session) {
	for i := range m.sessions {
		if m.sessions[i].ID == session.ID {
			m.sessions[i] = session
			return
		}
	}
}

func (m Model) onSessionResumed(msg sessionResumed) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.setAttachError("Cannot resume: " + msg.err.Error())
		m.setResumeNote("")
		return m, nil
	}
	m.setAttachError("")
	if msg.outcome == service.ResumeStartingElsewhere {
		m.setResumeNote("starting elsewhere")
		return m, nil
	}
	if msg.outcome == service.ResumeAlreadyRunning {
		// Requirement 46: deck already owns this pane. Adopting it as an
		// honest no-op means refreshing the row from whatever the service
		// returned (untouched) rather than pretending a launch happened.
		m.setResumeNote("already running")
		m.replaceListedSession(msg.session)
		return m, nil
	}
	m.setResumeNote("")
	if msg.outcome == service.ResumeNotLeasable {
		// The resume command was dispatched from a stale stopped frame.
		// Render the durable status/reason returned by the service rather
		// than describing it as a launch in another client.
		m.replaceListedSession(msg.session)
		return m, nil
	}
	// R117: every outcome above (ResumeStartingElsewhere,
	// ResumeAlreadyRunning, ResumeNotLeasable) is a no-op that created
	// no pane, so previewFitSessionID is deliberately left untouched for
	// each of them -- falling through to here means the outcome is
	// service.ResumeStarted (the only remaining value), i.e. a pane was
	// actually (re)created. If that is the session the passive-fit
	// latch currently names as already settled, the latch is now stale
	// (the pane it fit, if any, is gone; the new one has never been
	// measured) and must be cleared so the very next preview tick -- with
	// no selection change required -- issues a fresh fit for it.
	// previewFitInFlight is untouched: a relaunch never races an
	// in-flight passive fit for a DIFFERENT still-latched session, and
	// if one happened to be in flight for this very session its own
	// previewFitDone still owns clearing that marker.
	if msg.session.ID == m.previewFitSessionID {
		m.previewFitSessionID = ""
	}
	// GH #52 (SPEC §9.1): a pane was actually started, so an `r` arms
	// the auto-enter intent under [ui] attach_on_resume -- the same
	// intent a create arms (auto_enter.go), waiting for this client's
	// list to show the row no longer stopped and its pane live.
	if msg.fromResumeKey {
		m.armAutoEnter(msg.session.ID, m.settings.AttachOnResume)
	}
	return m, m.loadSessions
}

func (m Model) onSessionRestarted(msg sessionRestarted) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.setAttachError("Cannot restart: " + msg.err.Error())
		return m, nil
	}
	m.setAttachError("")
	if msg.outcome == service.ResumeStartingElsewhere {
		m.setAttachError("Cannot restart: a launch for this session is already starting elsewhere")
		return m, nil
	}
	if msg.outcome == service.ResumeAlreadyRunning {
		// Requirement 46's already-running honest no-op applies here too:
		// a concurrent client may have already relaunched the pane between
		// this restart's kill and its own resume attempt.
		m.replaceListedSession(msg.session)
		return m, nil
	}
	if msg.outcome == service.ResumeNotLeasable {
		m.replaceListedSession(msg.session)
		return m, nil
	}
	// A successful restart also closes task 023's restart/inject-instead
	// choice dialog, if that is how this restart was chosen -- a no-op
	// when R restarted directly (non-shell session, no dialog ever
	// opened).
	m.restartChoosing = false
	m.restartChoiceNote = ""
	// cure-01-07 (R145): the restarted row itself (env_dirty and
	// launch_dirty already cleared in the store before Restart
	// returned) replaces the stale in-memory copy in the SAME update
	// that closes the dialog, so the first frame without the dialog
	// never shows the `env*`/`launch*` badge the store has already
	// cleared -- rather than waiting on the loadSessions below
	// (TestRestartSuccessDropsEnvBadgeInTheFrameTheDialogCloses).
	m.replaceSessionByID(msg.session)
	// R117: mirrors sessionResumed's own clear immediately above -- a
	// restart that reaches here (every no-pane outcome above already
	// returned) killed the old pane and created a new one, so the same
	// staleness applies and the latch is cleared under the same
	// condition, leaving previewFitInFlight untouched for the same
	// reason.
	if msg.session.ID == m.previewFitSessionID {
		m.previewFitSessionID = ""
	}
	// GH #52 (SPEC §9.1): `R` -- directly or through the shell
	// restart/inject-instead choice, the only two senders of this
	// message -- arms the same auto-enter intent `r` does, under the
	// same [ui] attach_on_resume.
	m.armAutoEnter(msg.session.ID, m.settings.AttachOnResume)
	return m, m.loadSessions
}

func (m Model) onEnvInjected(msg envInjected) (tea.Model, tea.Cmd) {
	// Task 023's inject-instead: unlike Restart, nothing was killed or
	// relaunched, so a failure leaves the choice dialog open with a note
	// (mirroring profileSwitched/resumeModeChanged) rather than the
	// attachError banner sessionRestarted uses -- the dialog is still the
	// right place to retry or switch to "restart" instead.
	if msg.err != nil {
		m.restartChoiceNote = "Cannot inject: " + msg.err.Error()
		return m, nil
	}
	m.restartChoosing = false
	m.restartChoiceNote = ""
	// cure-01-07 (R145): same as sessionRestarted's success path --
	// InjectEnv already cleared env_dirty in the store, so the frame
	// that closes the dialog must not still show `env*`.
	m.replaceSessionByID(msg.session)
	return m, m.loadSessions
}

func (m Model) onProfileSwitched(msg profileSwitched) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.profileSwitchNote = "Cannot change permission profile: " + msg.err.Error()
		return m, nil
	}
	m.profileSwitching = false
	m.profileSwitchNote = ""
	return m, m.loadSessions
}

func (m Model) onResumeModeChanged(msg resumeModeChanged) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.pinNote = "Cannot change resume mode: " + msg.err.Error()
		return m, nil
	}
	m.pinning = false
	m.pinNote = ""
	return m, m.loadSessions
}

func (m Model) onSessionRenamed(msg sessionRenamed) (tea.Model, tea.Cmd) {
	m.pushNote, m.pushNoteID = "", ""
	if msg.err == nil && msg.note != "" {
		m.pushNote, m.pushNoteID = msg.note, msg.session.ID
		m.footerNoteSets[notePush]++
	}
	// Mirrors profileSwitched/resumeModeChanged exactly: a successful
	// rename closes the rename sub-dialog (m.detail, underneath it,
	// stays true -- rename is an action inside detail, so submitting
	// it returns to detailView showing the new name, never all the way
	// out to the main list).
	if msg.err != nil {
		m.renameNote = "Cannot rename: " + msg.err.Error()
		return m, nil
	}
	m.renaming = false
	m.renameNote = ""
	return m, m.loadSessions
}

func (m Model) onLaunchInputsSaved(msg launchInputsSaved) (tea.Model, tea.Cmd) {
	// Mirrors sessionRenamed exactly: a successful submit closes the
	// launch-inputs editor (m.detail, underneath it, stays true -- this
	// dialog is an action inside detail, so submitting it returns to
	// detailView, never all the way out to the main list).
	if msg.err != nil {
		m.launchInputsNote = "Cannot save launch inputs: " + msg.err.Error()
		return m, nil
	}
	m.launchInputsEditing = false
	m.launchInputsNote = ""
	return m, m.loadSessions
}

func (m Model) onSessionGroupMoved(msg sessionGroupMoved) (tea.Model, tea.Cmd) {
	// Mirrors sessionRenamed/launchInputsSaved exactly: a successful
	// move closes the group-move picker (m.detail, underneath it,
	// stays true -- moving is an action inside detail, so submitting
	// it returns to detailView showing the new group, never all the
	// way out to the main list).
	if msg.err != nil {
		m.moveGroupNote = "Cannot move group: " + msg.err.Error()
		return m, nil
	}
	m.movingGroup = false
	m.moveGroupNote = ""
	return m, m.loadSessions
}

func (m Model) onEnvEdited(msg envEdited) (tea.Model, tea.Cmd) {
	// Unlike profileSwitched/resumeModeChanged, a committed edit does
	// NOT close the dialog: SPEC §6.1/§6.3's env editor is a listing of
	// several keys, and a user editing one is very likely about to edit
	// another in the same visit. Only esc (already wired in
	// updateEnvDialog) closes it.
	if msg.err != nil {
		m.envNote = "Cannot edit environment: " + msg.err.Error()
		return m, nil
	}
	m.envNote = ""
	return m, m.loadSessions
}

// onReconcileTick re-arms the tick and, unless the previous pass is still
// running, starts one reconcile pass followed by a reload. A tick that finds
// one running starts none: passes would otherwise stack behind the store's one
// connection whenever a pass takes longer than the interval, and none of them
// would reach the screen in time (SPEC §7).
func (m Model) onReconcileTick(_ reconcileTick) (tea.Model, tea.Cmd) {
	tick := tea.Tick(m.settings.Reconcile, func(t time.Time) tea.Msg { return reconcileTick(t) })
	if m.reconcile == nil {
		return m, tea.Batch(m.loadSessions, tick)
	}
	if m.reconciling {
		return m, tick
	}
	m.reconciling = true
	return m, tea.Batch(m.reconcileThenLoad, tick)
}

// reconcileThenLoad is one tick's pass: its result, failed or not, is marked
// so that onSessionsLoaded lets the next tick start another.
func (m Model) reconcileThenLoad() tea.Msg {
	if err := m.reconcile(context.Background()); err != nil {
		return sessionsLoaded{err: err, reconciled: true}
	}
	loaded := m.loadSessions()
	if msg, ok := loaded.(sessionsLoaded); ok {
		msg.reconciled = true
		return msg
	}
	return loaded
}

func (m Model) onPreviewTick(_ previewTick) (tea.Model, tea.Cmd) {
	// The capture engine (task 017, SPEC requirements 21, 22) samples the
	// selected row's live pane once per tick; rendering it (crop, geometry
	// line, placeholders) is tasks 018-021, so DECK_PREVIEW_MS's cadence is
	// already honoured end-to-end even though the panel still shows its
	// pre-capture placeholder.
	cmds := []tea.Cmd{tea.Tick(m.settings.Preview, func(t time.Time) tea.Msg { return previewTick(t) })}
	// GH #52: the auto-enter intent spends its tick budget here, first,
	// so an entry it fires is already in force for the capture and
	// passive fit below (previewFit stands down while interactive).
	var enterCmd tea.Cmd
	m, enterCmd = m.tickAutoEnter()
	if enterCmd != nil {
		cmds = append(cmds, enterCmd)
	}
	if cmd := m.capturePreview(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	// steer 018 item 4: the passive-preview fit is coalesced against this
	// SAME tick, never issued once per row walked while holding an arrow
	// key (previewFit's own guards decide whether this tick's selection
	// still needs one at all).
	if cmd := m.previewFit(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	// SPEC §11.9 (task 008/R143, GH #38): "clears ... when a later tick
	// finds the reason gone (the holder left...)" for the two
	// contention refusal kinds -- read entryRefusalHolderCheck's own
	// doc comment for why the other kinds have nothing to probe here.
	if cmd := m.entryRefusalHolderCheck(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	// cure-01-06 (R143/SPEC §11.9): the row-floor/shrank half of the
	// same "a later tick finds the reason gone" clause -- a pure
	// re-measure of m.previewContentSize() against interactiveMinInnerRows,
	// so it runs inline here rather than through a tea.Cmd.
	m.clearEntryRefusalIfRoomGrew()
	// Task 118: displacement detection rides this same tick, never a
	// per-keystroke check (updateInteractive gains none at all). The
	// fast path is checked first and, unlike the backstop below, needs
	// no tea.Cmd at all -- it is a pure read of the transport's own
	// Status(), so a hit is handled inline, in this very Update call,
	// rather than round-tripping through another message.
	var engage []tea.Cmd
	m, engage = m.tickEngagement()
	cmds = append(cmds, engage...)
	return m, tea.Batch(cmds...)
}

// tickEngagement is onPreviewTick's tail: while interactive the
// displacement check and the screen-change trigger, then the dwell trigger
// (R322, passive and interactive alike) and the viewing trigger (R325) on
// the same tick. It returns the non-nil commands in that order.
func (m Model) tickEngagement() (Model, []tea.Cmd) {
	var cmds []tea.Cmd
	add := func(cmd tea.Cmd) {
		if cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if m.interactive {
		var cmd tea.Cmd
		m, cmd = m.tickInteractiveDisplacement()
		add(cmd)
		add(m.engageOnScreenChange())
	}
	add(m.engageOnDwell())
	add(m.engageOnView())
	return m, cmds
}

// tickInteractiveDisplacement is onPreviewTick's displacement check while
// interactive: the transport-status fast path is handled inline (raising
// the lost-attach notice), otherwise the backstop probe, if it needs a
// command, is returned.
func (m Model) tickInteractiveDisplacement() (Model, tea.Cmd) {
	if !m.interactiveDisplacementFastPath() {
		return m, m.checkInteractiveDisplacementBackstop()
	}
	name := ""
	if session, ok := m.selectedSession(); ok {
		name = session.Name
	}
	return m.raiseLostAttach(name)
}

func (m Model) onInteractiveDisplacementChecked(msg interactiveDisplacementChecked) (tea.Model, tea.Cmd) {
	// Ignored unless interactive mode is both still active AND still
	// against the exact window this poll was issued against: the fast
	// path above may already have raised the dialog this same tick, or
	// Ctrl+Q may have left interactive mode (and possibly re-entered a
	// different session) before this round trip landed.
	if msg.paneDead && m.interactive && m.interactiveWindowTarget == msg.windowTarget && m.interactiveGrid != nil {
		// R185: the dead-pane check rides the backstop's one read.
		m.interactiveGrid.NotePaneDead()
	}
	if msg.displaced && m.interactive && m.interactiveWindowTarget == msg.windowTarget {
		next, cmd := m.raiseLostAttach(msg.sessionName)
		return next, cmd
	}
	return m, nil
}

func (m Model) onPreviewFitDone(msg previewFitDone) (tea.Model, tea.Cmd) {
	// Task 035: a no-live-pane return must NOT latch previewFitSessionID
	// -- nothing was resized, so this session must stay eligible for a
	// real fit once its pane later becomes live again while the row
	// stays (or is re-)selected. Every OTHER return path (the real fit,
	// and the pre-existing tmux.SessionName failure path, both left
	// unchanged by this task) keeps latching exactly as before.
	if !msg.noLivePane && !msg.foreignLiveClaim && !msg.clientAttached && !msg.selectionMoved {
		m.previewFitSessionID = msg.sessionID
	}
	// Cleared unconditionally, not only when it matches the session
	// reported: at most one fit is ever outstanding (previewFit refuses
	// to schedule a second while previewFitInFlight is set), and an
	// unconditional clear cannot wedge the mechanism even if some future
	// path ever delivered a previewFitDone the marker did not name. The
	// reported session may well no longer be selected (the user kept
	// navigating while the fit ran) -- that is exactly the case the next
	// tick must be free to fit.
	m.previewFitInFlight = ""
	return m, nil
}

func (m Model) onEntryRefusalHolderRecheckDone(msg entryRefusalHolderRecheckDone) (tea.Model, tea.Cmd) {
	// SPEC §11.9 (task 008/R143, GH #38): only clears the SAME refusal
	// this probe was issued against -- a stale reply racing a selection
	// change (setSelection already clears the refusal outright, so
	// m.entryRefusal.active would already be false), a fresh refusal that
	// has since landed on the same session (kind mismatch), or -- review
	// B1, task 001, R143/R148 -- a fresh refusal of the exact SAME kind
	// for the exact same session (a holder that left and came back before
	// this old probe's reply landed) must not clear something this reply
	// says nothing about. The generation check is what catches that last
	// case; sessionID+kind alone cannot.
	if msg.reasonGone && m.entryRefusal.active && m.entryRefusal.sessionID == msg.sessionID && m.entryRefusal.kind == msg.kind && msg.generation == m.entryRefusal.generation {
		m.clearEntryRefusal()
	}
	return m, nil
}

func (m Model) onPreviewCaptured(msg previewCaptured) (tea.Model, tea.Cmd) {
	// A session with no live pane reports capture.Live == false and a nil
	// err (see tmux.CapturePreview); only a genuine tmux/transport failure
	// reaches err, and even that is not load-bearing — the previous frame
	// (or, before the first successful capture, the placeholder) keeps
	// rendering rather than the tick disrupting the view.
	if msg.err == nil {
		m.previewSessionID = msg.sessionID
		m.previewLive = msg.capture.Live
		m.previewBytes = msg.capture.Bytes
		m.previewPaneWidth = msg.capture.Width
		m.previewPaneHeight = msg.capture.Height
	}
	// cure-01-01-2 (R143/R148, SPEC §11.9): the no-live-pane refusal's own
	// "a later tick finds the reason gone" clause -- this tick's capture
	// (never a selection move or a keypress) is the only way liveness for
	// the refused session is ever re-observed.
	m.clearEntryRefusalIfPreviewLive(msg.sessionID, msg.err, msg.capture.Live, msg.refusalGeneration)
	// GH #52: a live capture of the selected target is what the
	// auto-enter intent waits for.
	return m.captureAutoEnter(msg)
}

func (m Model) onAnimationTick(_ animationTick) (tea.Model, tea.Cmd) {
	if !m.settings.Animation {
		return m, nil
	}
	return m, tea.Tick(m.settings.Preview, func(t time.Time) tea.Msg { return animationTick(t) })
}

// attachSelected is `a`'s job (SPEC §11.9, task 061): the full attach that
// hands the terminal away entirely. Since task 064/II-45 the sidebar
// double-click no longer duplicates this -- it enters interactive mode
// instead (see clickSidebarRow/enterInteractive) -- so attachSelected is
// reachable only by the `a` key.
func (m Model) attachSelected() (tea.Model, tea.Cmd) {
	if m.attach == nil {
		return m, nil
	}
	// task 013/D.2: attachSelected's only caller is case "a" in tui.go's
	// main switch, which already runs through guardSessionScopedKey before
	// ever reaching here -- so selectedSession is guaranteed ok below.
	session, _ := m.selectedSession()
	if !canReachPane(session) {
		m.setAttachError("Cannot attach: " + stoppedSessionRefusalTail)
		return m, nil
	}
	attachIssuedAt := time.Now() // R410: taken before deck's first tmux call for the hand-off
	command, err := m.attach(context.Background(), session.Slug)
	if err != nil {
		m.setAttachError("Cannot attach: " + err.Error())
		return m, nil
	}
	// R320: attaching is inert on status and seen state; nothing is written.
	m.setAttachError("")
	// SPEC §11.9 (task 008/R143, GH #38): `a` is one of the three entry
	// paths (↵, F, a) whose SUCCESS clears an active refusal banner --
	// enterInteractiveBody already does this on its own success path via
	// m.clearEntryRefusal(); this is the same clearing for the full attach.
	m.clearEntryRefusal()
	m.releaseForeignPreviewPin(session.ID, session.Slug)
	if m.outputDiscount != nil {
		// R305: the hand-off redraw and (at its detach) the detach repaint
		// are deck-caused, each for one bounded window; the attached
		// stretch between them is not discounted.
		m.outputDiscount.AttachStarted(session.ID, attachIssuedAt)
	}
	m.attachingSessionID = session.ID
	if m.attachSample != nil {
		// The cell is created now so the watcher's seen writes and the
		// Model that comes back from the attach share one record.
		m.engagementCell()
	}
	return m, tea.Exec(m.attachClient(session, command))
}

// attachClient is the command tea.Exec runs for a full attach and the
// callback that reports its end. Either way the callback carries the instant
// the client's process ended (R410), never the later instant it runs.
func (m Model) attachClient(session store.Session, command *exec.Cmd) (tea.ExecCommand, tea.ExecCallback) {
	if m.attachSample == nil {
		plain := &endStampedCommand{cmd: command}
		return plain, func(err error) tea.Msg { return attachFinished{err: err, at: plain.Ended} }
	}
	// R321: the watcher beside the client reports the attach's first
	// engagement trigger; onAttachFinished hands it to engageRow. The
	// trigger is bound to the status episode the watcher read across its
	// evidence (episodeBracket), from the store when deck has one.
	engage := m.engageRow
	watched := &watchedAttach{cmd: command, slug: session.Slug, sample: m.attachSample, interval: attachWatchInterval, settle: attachWatchSettle, session: session, read: m.attachRowReader(session.ID), engage: engage, observeOutput: m.attachOutputObserver(session), discount: m.attachOutputDiscount(session)}
	return watched, func(err error) tea.Msg {
		return attachFinished{err: err, engaged: watched.Trigger, observed: watched.Observed, writes: watched.Engaged, at: watched.Ended}
	}
}

// attachOutputObserver is the watcher's output-clock read for the attached
// session, nil when none is wired. A failed read is dropped: the next tick
// reads again, and the reconcile after the detach reports real faults.
func (m Model) attachOutputObserver(session store.Session) func(context.Context) {
	if m.attachOutput == nil {
		return nil
	}
	observe := m.attachOutput
	return func(ctx context.Context) { _ = observe(ctx, session) }
}

// attachOutputDiscount is the watcher's output-clock discount for the
// attached session (R305): the keys and resizes deck forwards during a full
// attach are deck-caused, each for one bounded window. nil when no clock is
// wired.
func (m Model) attachOutputDiscount(session store.Session) func(service.DiscountCause, time.Time) {
	if m.outputDiscount == nil || session.ID == "" {
		return nil
	}
	discounter, id := m.outputDiscount, session.ID
	return func(cause service.DiscountCause, at time.Time) { discounter.Discount(id, cause, at) }
}

// releaseForeignPreviewPin is `a`'s last act before it hands the terminal
// to a real tmux client: it removes a window-local `window-size` pin so the
// attaching client expresses its own size under §3.2's `window-size
// latest`, instead of being shown the window cropped to whatever preview
// panel last fitted it.
//
// previewFit unpins its own fits now (FitWindowToPaneUnpinned), so in a
// single deck this is usually a no-op that costs one `set-option`. It is
// here for the pins THIS process did not write and cannot otherwise
// account for: a pin left by another deck build sharing the same tmux
// server (the operator runs a stable `deck` and an experimental
// `deck-head` against one socket), or by a deck that was SIGKILLed while
// interactive and has not been reclaimed yet. The operator's rule for `a`
// is that deck's own preview must never crop it -- so a pin with no live
// process behind it is deck's to clear, not the attach's to suffer.
//
// The one pin it leaves alone is a live owner's: a foreign LIVE ownership
// claim (§11.9) means another process is holding that size for a grid it
// is drawing right now, and unpinning would resize the window under it the
// moment this client attaches. That case is the operator's stated
// exception -- another tmux session, deck-mediated or direct, may crop
// you -- and it is also exactly why an unreadable probe declines too:
// getting this wrong in the permissive direction breaks a live holder's
// display, while getting it wrong in the strict direction costs a cropped
// attach the next fit will unpin anyway.
//
// Everything here is best-effort and synchronous. It is one keypress that
// is about to suspend the whole TUI, so a round trip is affordable, and no
// failure of it may refuse an attach the user has already been promised:
// the crop is cosmetic, and the attach is not.
func (m Model) releaseForeignPreviewPin(sessionID, slug string) {
	if m.tmuxClient.Socket == "" {
		return
	}
	windowTarget, err := tmux.SessionName(slug)
	if err != nil {
		return
	}
	ctx := context.Background()
	state, err := m.tmuxClient.ProbeWindowOwnership(ctx, windowTarget)
	if err != nil || state == tmux.ClaimForeignLive {
		return
	}
	// R305/R411: the unpin resizes the window, so the pane repaints; the
	// instant is taken before the call is issued.
	m.discountOutput(sessionID, service.DiscountResize, time.Now())
	_ = m.tmuxClient.UnpinWindowSize(ctx, windowTarget)
}

// cycleLayoutMode is `|`'s own path (SPEC §11.2/§11.8 requirement 9): auto
// -> side-by-side -> stacked -> collapsed -> auto. The collapsed strip's
// click does *not* call this any more (see restoreFromCollapsedStrip) --
// requirement 33 names its own, different behaviour. The first press of a
// fresh excursion (layoutCycleActive false) anchors preCollapseLayoutMode
// to the mode it is leaving and marks the excursion active; every
// subsequent press in the same excursion leaves that anchor untouched, so
// a run of presses that passes through an intermediate mode on its way to
// collapsed still remembers the mode the run started from, not the stop it
// passed through. Wrapping back to auto ends the excursion so the next
// press anchors fresh.
func (m Model) cycleLayoutMode() (tea.Model, tea.Cmd) {
	next := nextLayoutMode(m.layoutMode)
	if !m.layoutCycleActive {
		m.preCollapseLayoutMode = m.layoutMode
		m.layoutCycleActive = true
	}
	if next == LayoutAuto {
		m.layoutCycleActive = false
	}
	m.layoutMode = next
	m.followSelectionAfterLayoutChange()
	return m, m.persistLayoutMode()
}

// followSelectionAfterLayoutChange re-applies SPEC §11's "the viewport
// follows the selection" the moment a layout change (`|`, the collapsed
// strip's restore click) resizes the sidebar's content box, instead of
// leaving the pre-change scroll offset in force until whatever reload
// happens to land next. cure-01-07 (R145): before this, a `|` shrink that
// pushed the selected row below the new, shorter box kept the old offset
// (selection off screen) until the next sessionsLoaded's
// followSelectionViewport scrolled it back -- so the same frame showed, or
// did not show, the selected row depending purely on whether a reload
// raced the keystroke (nightly -race runs 36234392586/36238432665,
// mouse.feature:184 and session_groups.feature:122). A live wheel drift
// is kept exactly as every other re-layout keeps it: only re-clamped to
// the new box.
func (m *Model) followSelectionAfterLayoutChange() {
	if m.sidebarScrollDrifted {
		m.clampDriftedSidebarScroll()
		return
	}
	m.followSelectionViewport()
}

// restoreFromCollapsedStrip is the collapsed strip's own click path (SPEC
// §11.8 requirement 33: "click the collapsed strip -> restores the
// previous non-collapsed mode"), deliberately not cycleLayoutMode's `|`
// cycle: from collapsed, `|` always advances to auto, but the strip must
// return to whatever was pinned before the current `|` excursion began.
// No such mode was ever recorded (e.g. collapsed was reached by directly
// setting the pin rather than via `|`) falls back to auto, the same
// default every other unset pin uses. The restore itself ends the
// excursion, same as wrapping to auto would, so the next `|` press anchors
// fresh from the restored mode.
func (m Model) restoreFromCollapsedStrip() (tea.Model, tea.Cmd) {
	mode := m.preCollapseLayoutMode
	if mode == "" {
		mode = LayoutAuto
	}
	m.layoutMode = mode
	m.preCollapseLayoutMode = ""
	m.layoutCycleActive = false
	m.followSelectionAfterLayoutChange()
	return m, m.persistLayoutMode()
}

// persistLayoutMode returns a command that writes the just-updated
// layoutMode pin to state.db's ui_state table (task 016, SPEC §11.2), never
// to config.toml. With no store attached (most unit tests) it is a no-op so
// callers can always chain it after mutating m.layoutMode.
func (m Model) persistLayoutMode() tea.Cmd {
	if m.store == nil {
		return nil
	}
	mode := m.layoutMode
	return func() tea.Msg {
		return uiStatePersisted{err: m.store.SetLayoutMode(context.Background(), mode)}
	}
}

// persistSidebarWidth is persistLayoutMode's sidebar_width counterpart.
func (m Model) persistSidebarWidth() tea.Cmd {
	if m.store == nil {
		return nil
	}
	width := m.sidebarWidth
	return func() tea.Msg {
		return uiStatePersisted{err: m.store.SetSidebarWidth(context.Background(), width)}
	}
}

// persistLastCreateAgent is persistLayoutMode's task-024 counterpart: it
// writes the just-succeeded create's agent kind to state.db's ui_state
// table, never to config.toml, so a later "n" (via pickCreateAgent) opens
// pre-selecting it. With no store attached (most unit tests) it is a
// no-op, exactly like persistLayoutMode/persistSidebarWidth.
func (m Model) persistLastCreateAgent(agentKind string) tea.Cmd {
	if m.store == nil {
		return nil
	}
	return func() tea.Msg {
		return uiStatePersisted{err: m.store.SetLastCreateAgent(context.Background(), agentKind)}
	}
}

// persistLastCreateGroup is persistLastCreateAgent's R130 counterpart: it
// writes the just-succeeded create's target group id to state.db's
// ui_state table, never to config.toml, so a later "n" (via
// pickCreateGroup) opens pre-selecting it. Called for every successful
// create, including one into the structural default group, which is
// recorded as id 0 (SetLastCreateGroup's own doc comment: 0 means default
// and clears the remembered row). With no store attached (most unit tests)
// it is a no-op, exactly like persistLastCreateAgent.
func (m Model) persistLastCreateGroup(groupID int64) tea.Cmd {
	if m.store == nil {
		return nil
	}
	return func() tea.Msg {
		return uiStatePersisted{err: m.store.SetLastCreateGroup(context.Background(), groupID)}
	}
}

// persistCollapsedGroups is persistLayoutMode's collapsed_groups
// counterpart (task 013/R129 part 3, SPEC §11: "collapse state persists in
// ui_state"): it writes the FULL, just-updated set of collapsed group ids
// to state.db's ui_state table, never to config.toml, so a restarted
// client (a fresh New(db, ...) call) renders the same groups collapsed.
// The set is copied into an independent map synchronously, before the
// returned tea.Cmd's closure ever runs -- exactly the same value-copy
// discipline persistSidebarWidth gets for free from `width` being an int --
// so a later keypress that mutates m.collapsedGroups (the SAME underlying
// map, shared by reference across every Model value derived from this one)
// while this command is still in flight on Bubble Tea's own goroutine can
// never race with the encode this command performs. With no store
// attached (most unit tests) it is a no-op, exactly like
// persistLayoutMode/persistSidebarWidth/persistLastCreateAgent.
func (m Model) persistCollapsedGroups() tea.Cmd {
	if m.store == nil {
		return nil
	}
	collapsed := make(map[int64]bool, len(m.collapsedGroups))
	for id, on := range m.collapsedGroups {
		collapsed[id] = on
	}
	return func() tea.Msg {
		return uiStatePersisted{err: m.store.SetCollapsedGroups(context.Background(), collapsed)}
	}
}

// detailDroppedHookLoaded carries loadDetailDroppedHook's LastAlarmingDroppedHook
// result back into Update (R90/task 033, R61): dispatched exactly once by
// the "i" key handler when the detail dialog opens. sessionID is the
// session the lookup was FOR, not necessarily the one still selected when
// the reply lands -- the Update case below compares it against
// m.detailDroppedHookSessionID's own pending marker before applying the
// result, so a stale reply from a session the dialog has since moved past
// is discarded rather than rendered against the wrong row.
type detailDroppedHookLoaded struct {
	sessionID string
	event     store.Event
	found     bool
	err       error
	// hookRun/hookFound are the session's last event-hook result (SPEC
	// §10.3), read in the same cmd so `i` still dispatches exactly one.
	hookRun   store.EventHookRun
	hookFound bool
}

// loadDetailDroppedHook is the `i` detail dialog's one store read for
// R90/task 033: whether supersededLaunch (internal/hookrecv) has recently
// declined a hook write for sessionID, and why. Mirrors loadEventLog's own
// no-store-attached degrade (an empty result, never a panic) and
// loadArchivedSessions'/persistLastCreateAgent's parameterized-tea.Cmd
// shape, since this lookup -- unlike the `E` log's global one -- is always
// for one particular session.
func (m Model) loadDetailDroppedHook(sessionID string) tea.Cmd {
	if m.store == nil {
		return func() tea.Msg { return detailDroppedHookLoaded{sessionID: sessionID} }
	}
	return func() tea.Msg {
		event, found, err := m.store.LastAlarmingDroppedHook(context.Background(), sessionID)
		msg := detailDroppedHookLoaded{sessionID: sessionID, event: event, found: found, err: err}
		// A failed hook-result read leaves the field out, as a failed
		// dropped-hook read does: both are supplementary detail.
		if run, ok, hookErr := m.store.LastEventHookResult(context.Background(), sessionID); hookErr == nil {
			msg.hookRun, msg.hookFound = run, ok
		}
		return msg
	}
}

// viewScreen is one full-screen view View can show: active says whether the
// model is in that mode, render draws it.
type viewScreen struct {
	active func(Model) bool
	render func(Model) string
}

// hasSessions reports whether any session row exists; every row-bound modal
// below only opens over a non-empty list.
func (m Model) hasSessions() bool { return len(m.sessions) > 0 }

// viewScreens lists View's screens in precedence order: the first active one
// wins, and mainView is the fallback when none is.
var viewScreens = []viewScreen{
	{func(m Model) bool { return m.lostAttach }, Model.lostAttachView},
	{func(m Model) bool { return m.help }, Model.helpView},
	{func(m Model) bool { return m.creating }, Model.createView},
	{func(m Model) bool { return m.profileSwitching && m.hasSessions() }, Model.profileSwitchView},
	{func(m Model) bool { return m.pinning && m.hasSessions() }, Model.pinView},
	{func(m Model) bool { return m.envEditing && m.hasSessions() }, Model.envView},
	{func(m Model) bool { return m.restartChoosing && m.hasSessions() }, Model.restartChoiceView},
	{func(m Model) bool { return m.deleteConfirming && m.hasSessions() }, Model.deleteConfirmView},
	{func(m Model) bool { return m.archiveConfirming && m.hasSessions() }, Model.archiveConfirmView},
	{func(m Model) bool { return m.updateConfirming }, Model.updateConfirmView},
	{func(m Model) bool { return m.settingsOpen }, Model.settingsView},
	{func(m Model) bool { return m.renaming && m.hasSessions() }, Model.renameView},
	{func(m Model) bool { return m.launchInputsEditing && m.hasSessions() }, Model.launchInputsView},
	{func(m Model) bool { return m.movingGroup && m.hasSessions() }, Model.moveGroupView},
	{func(m Model) bool { return m.detail && m.hasSessions() }, Model.detailView},
	{func(m Model) bool { return m.eventLogOpen }, Model.eventLogView},
}

// View implements tea.Model: it renders the current screen.
func (m Model) View() string {
	for _, screen := range viewScreens {
		if screen.active(m) {
			return screen.render(m)
		}
	}
	return m.mainView()
}

// frameSize is the terminal size mainView renders at. A zero width/height
// (every Model built without ever receiving a tea.WindowSizeMsg — which is
// most of this package's unit tests) defaults to deck's own 80×24 supported
// minimum rather than to a degenerate empty frame, so those tests keep
// exercising a real, legible layout.
func (m Model) frameSize() (width, height int) {
	width, height = m.width, m.height
	if width <= 0 {
		width = AutoSideBySideWidth
	}
	if height <= 0 {
		height = MinRows
	}
	return width, height
}

// startupBanner is the tmux-unavailable startup note (SPEC requirement: the
// install guidance stays reachable), rendered across the full terminal
// width above the panels rather than wrapped inside the sidebar's 33-column
// budget, which is too narrow to hold features/tmux_contract.feature's
// "tmux 3.1c is too old" on one line. It returns no lines at all once tmux
// is fine, so it costs nothing in the common case.
func (m Model) startupBanner(width int) []string {
	hook := m.eventHookHealthLines(width)
	if m.startupNote == "" {
		return hook
	}
	var lines []string
	lines = append(lines, m.canvasWrapText("tmux unavailable: "+m.startupNote, width)...)
	lines = append(lines, m.canvasWrapText("Install tmux 3.2 or newer, then restart deck.", width)...)
	lines = append(lines, hook...)
	lines = append(lines, "")
	return lines
}

// sessionsReloadBanner is the RUNTIME counterpart to startupBanner (R140/GH
// #36): a reload error gets its own short line, "Cannot read sessions:
// <err>", with no "tmux unavailable:" prefix and no install-tmux line --
// unlike the start-up note, it is cleared the moment the next reload
// succeeds (see sessionsReloadNote's field doc) rather than persisting for
// the life of the process.
func (m Model) sessionsReloadBanner(width int) []string {
	if m.sessionsReloadNote == "" {
		return nil
	}
	var lines []string
	lines = append(lines, m.canvasWrapText(m.sessionsReloadNote, width)...)
	lines = append(lines, "")
	return lines
}

// themeBanner is requirement 28's fallback notice for the [ui] theme key:
// theme.Resolve (invoked by config.LoadFrom) computed ThemeReason once, at
// load time, whenever the configured name could not be resolved -- unknown
// name, or a user theme file that failed to parse -- and fell back to
// theme.Default(). The very first painted frame must say so; it must never
// silently render the default as though the requested theme had applied
// (this is the theme system's own version of a fabricated status). Since
// ThemeReason cannot change for the lifetime of one config load, this
// banner is simply always present once set -- there is no later frame at
// which showing it would stop being honest -- which trivially satisfies
// "on first paint" without needing a one-shot flag threaded through Update.
// It returns no lines at all when ThemeReason is "" (nothing was
// configured, or the configured name resolved cleanly), so it costs
// nothing in the common case, matching startupBanner's own convention. The
// one-line config-reload notice (configReloadBanner, SPEC §6.5) rides on the
// same lines so every height computation that counts this banner counts it.
func (m Model) themeBanner(width int) []string {
	lines := m.configReloadBanner(width)
	if m.settings.ThemeReason == "" {
		return lines
	}
	lines = append(lines, m.canvasWrapText(m.settings.ThemeReason, width)...)
	lines = append(lines, "")
	return lines
}

// effectiveSortOrder resolves requirement R53's `[ui] sort_order` for THIS
// render: one of the four names sort_order.go declares (SortOrderAttention/
// Created/Activity/Name), or an empty string (meaning "nothing configured",
// which config.LoadFrom's own defaultFileConfig already fills in as
// "attention" for a real load -- this only shows up as "" for a
// config.Settings{} test builds directly, exactly the same zero-value
// convention m.settings.Mouse already relies on), both
// resolve to attention with no reason -- nothing was misconfigured. Any
// OTHER value -- reachable only when something bypasses config.toml's own
// parse-time enum rejection (internal/config/toml.go's KindEnum case),
// e.g. a Settings built directly with a typo -- resolves to attention WITH
// a stated reason, the same shape theme.Resolve's ThemeReason already has
// for an unknown [ui] theme. sortOrderBanner (below) is the one caller
// that reads the reason; sessionsLoaded (below) is the one caller that
// reads the resolved order.
func (m Model) effectiveSortOrder() (order string, reason string) {
	switch m.settings.SortOrder {
	case "", SortOrderAttention:
		return SortOrderAttention, ""
	case SortOrderCreated, SortOrderActivity, SortOrderName:
		return m.settings.SortOrder, ""
	default:
		return SortOrderAttention, fmt.Sprintf("Unknown [ui] sort_order %q -- showing attention order instead.", m.settings.SortOrder)
	}
}

// sortOrderBanner is requirement R53's fallback notice for an unknown/
// malformed [ui] sort_order, on themeBanner's own footing (see its doc
// comment just above): the first painted frame must say so rather than
// silently rendering attention order as though the configured value had
// applied. Returns no lines at all when effectiveSortOrder found nothing
// to explain, matching themeBanner/startupBanner's shared
// costs-nothing-in-the-common-case convention.
func (m Model) sortOrderBanner(width int) []string {
	_, reason := m.effectiveSortOrder()
	if reason == "" {
		return nil
	}
	var lines []string
	lines = append(lines, m.canvasWrapText(reason, width)...)
	lines = append(lines, "")
	return lines
}

// pendingDeleteLines is task 105's first-`d` visible indicator: gone the
// instant any key resolves it (the second `d`, opening the confirm dialog,
// or anything else, clearing it with no destructive action), so it is
// never shown at the same time as the confirm dialog itself (deleteConfirmView
// replaces the whole frame -- see View()) or the undo toast (a pending
// delete on a session that was just killed makes little sense, and neither
// key sets both flags together). Task 112: a non-empty mark set names the
// batch size instead of the selected row's own name -- the selected row is
// not necessarily even one of the marked sessions dd is about to act on.
func (m Model) pendingDeleteLines(width int) []string {
	if !m.pendingDelete || len(m.sessions) == 0 {
		return nil
	}
	if len(m.marked) > 0 {
		return m.canvasWrapText(fmt.Sprintf("Delete %d marked sessions? press d again to confirm, any other key cancels", len(m.marked)), width)
	}
	session, ok := m.selectedSession()
	if !ok {
		return nil
	}
	return m.canvasWrapText(fmt.Sprintf("Delete %q? press d again to confirm, any other key cancels", session.Name), width)
}

// computeLayout is the one place mainView and the page-size math below call
// ComputeLayout, reserving exactly one row for the footer (SPEC §11.3: "the
// footer is one line, outside both panels") plus the rows of the banners
// above the frame, the theme picker, pendingDeleteLines and filterStatusLine,
// before handing the rest to the §11.2 geometry function, which knows about
// none of them. Skipping one of these reservations would let that line push
// the whole frame past the terminal's actual row count, which does not shrink
// the frame to fit -- it scrolls, carrying the banner (and the sidebar's own
// top border) off the top of the visible screen. The transient notes
// (footer_note.go) reserve nothing: they render in the footer line's
// right-aligned slot, so one appearing or clearing never moves the frame.
func (m Model) computeLayout() LayoutResult {
	width, height := m.frameSize()
	reserved := 1 + len(m.startupBanner(width)) + len(m.sessionsReloadBanner(width)) + len(m.themeBanner(width)) + len(m.sortOrderBanner(width)) + len(m.themePickerLines(width)) + len(m.pendingDeleteLines(width)) + len(m.filterStatusLine(width))
	result := ComputeLayout(width, height-reserved, m.layoutMode, m.sidebarWidth)
	// ComputeLayout's own BelowMinimum reads its rows argument as the full
	// terminal height (its doc comment says so, and its direct unit tests
	// call it that way), but the reserved rows above already subtract the
	// footer/banner before rows ever reaches it here, so an exact 80x24
	// terminal would otherwise report BelowMinimum=true (23 content rows
	// < MinRows) even though 24 is deck's own supported minimum, not below
	// it. Recompute the flag against the real, unreserved terminal size so
	// SPEC requirement 14's footer notice (footerLine) only ever fires for
	// a genuinely below-minimum terminal.
	result.BelowMinimum = width < AutoSideBySideWidth || height < MinRows
	return result
}

// adjustSidebarWidth is `<`/`>`'s one-column step (SPEC requirement 15),
// clamped through the same ClampSidebarWidth bound ComputeLayout itself
// uses so the persisted value and the rendered geometry never disagree.
// m.sidebarWidth's zero-means-default convention (§11.2) is resolved to
// its concrete default before stepping, so `<` from an unset width steps
// down from 35 rather than from 0.
func (m Model) adjustSidebarWidth(delta int) int {
	width, _ := m.frameSize()
	current := m.sidebarWidth
	if current <= 0 {
		current = store.DefaultSidebarWidth
	}
	return ClampSidebarWidth(width, current+delta)
}

// sidebarRowsPerPage is PgUp/PgDn's page size (SPEC requirement 19): the
// number of two-line session rows that actually fit in the sidebar's
// current content height, never fewer than one.
func (m Model) sidebarRowsPerPage() int {
	layout := m.computeLayout()
	rows := layout.Sidebar.Height - 2
	const linesPerRow = 2
	perPage := rows / linesPerRow
	if perPage < 1 {
		perPage = 1
	}
	return perPage
}

// mainView renders the §11.3 chrome: a sidebar and a preview sharing one
// seam in side-by-side/collapsed layouts, or two independently-bordered
// panels stacked vertically in the below-minimum stacked layout, followed by
// the one-line footer outside both panels.
func (m Model) mainView() string {
	width, _ := m.frameSize()
	layout := m.computeLayout()
	lines := m.startupBanner(width)
	lines = append(lines, m.sessionsReloadBanner(width)...)
	lines = append(lines, m.themeBanner(width)...)
	lines = append(lines, m.sortOrderBanner(width)...)
	lines = append(lines, m.themePickerLines(width)...)
	var frame []string
	var scrollOffset int
	if layout.Effective == LayoutStacked {
		frame, scrollOffset = m.renderStackedFrame(layout)
	} else {
		frame, scrollOffset = m.renderSideBySideFrame(layout)
	}
	lines = append(lines, frame...)
	// The frame render above is the one call in this whole View() chain
	// that actually invokes interactiveBodyLines (via previewBodyLines),
	// which HEALS the scroll offset (R133 part 1) against the grid's real,
	// current scrollback length. Storing the healed value here writes it
	// into the SHARED cell (m.interactiveScroll, tui.go's own field doc),
	// so it outlives this render instead of dying with mainView's own
	// value-receiver copy of m: interactiveFooterLine's cue below reads
	// the clamped position for THIS frame, and -- because the cell is the
	// one every copy of Model points at -- the next input event starts
	// from that same clamped position too, even when nothing but a render
	// happened since a resize or a visible-only reseed shortened the real
	// scrollback (cure-01-01-2).
	m.setInteractiveScrollOffset(scrollOffset)
	lines = append(lines, m.pendingDeleteLines(width)...)
	lines = append(lines, m.filterStatusLine(width)...)
	lines = append(lines, m.footerLine())
	return strings.Join(lines, "\n")
}

// footerLine is SPEC requirement 20's single footer line: the key legend,
// preceded by the selected row's status reason (task 012) when it has one.
// It never lists a key that is not bound. When the terminal is below
// deck's supported 80x24 minimum (SPEC requirement 14), the footer states
// that instead — renderStackedFrame no longer draws that notice above the
// panels, where it could scroll the sidebar's own top border off screen;
// the footer is the one line SPEC §11.3 guarantees stays on screen. At a
// width narrower than the notice's own 87 columns, truncateToWidth elides
// its tail rather than letting it wrap and push the frame's line count
// past the terminal's actual height (task 010) — a below-minimum terminal
// is, by definition, exactly the case where that budget is tight.
//
// Task 013: reason and legend SHARE the line, within the terminal's own
// width. §7's reasons are prose (`pane failed after the stale frame`) and
// the curated legend is long, so at deck's 80-column minimum the two
// together can exceed the width — and a footer that overflows is a footer
// that wraps into a second physical line, costing the frame a row and
// breaking §11.3's guarantee that this line stays on screen (bubbletea
// clips it instead, mid-glyph, which advertises half a key). So each half
// gets a share: whatever it needs when both fit, otherwise the reason is
// held to half the line and elided (its full text is in the `i` detail,
// where §11.3 puts a long one) and the legend takes the rest, dropping
// whole trailing entries. Neither half can squeeze the other out
// entirely, which is what "shares the line" has to mean to be worth
// anything.
//
// The whole composed line is painted through canvasBackground (task 004,
// R118) so the footer -- SPEC.md:1576's own named example of a line
// "deck paints its own canvas" must cover -- carries the theme's
// `background` token across whatever text it holds, the same as every
// bordered panel line already does, rather than being left to the
// terminal's own background the way it was before this task. Like
// canvasWrapText, the content is padded out to the terminal's full width
// before it is painted (operator request, 2026-09-18):
// footerLegendWithin/elideToWidth size the content to FIT the budget but
// never fill it, so a short legend -- or any legend at all, since the
// legend rarely reaches the last column -- used to leave the tail of the
// bottom row at the terminal's own background. A half-painted footer is
// the most visible instance of that, because it is the row directly under
// deck's own frame, so the seam is a straight edge across the screen.
//
// footerLineContent is kept separate and UNPADDED so the tests that
// assert this line's content byte-for-byte (footer_legend_test.go) keep
// asserting composition rather than padding.
func (m Model) footerLine() string {
	width, _ := m.frameSize()
	return m.canvasFillLine(m.footerLineContent(), width)
}

// footerLineContent is footerLine's own composition, before the canvas
// paint wrapping above.
func (m Model) footerLineContent() string {
	if line := m.bookmarkNoteLine(); line != "" && !m.computeLayout().BelowMinimum && !m.interactive {
		return line
	}
	if m.computeLayout().BelowMinimum {
		width, _ := m.frameSize()
		return truncateToWidth(belowMinimumNotice, width)
	}
	if note := m.footerNote(); note != "" {
		return m.footerWithNote(note)
	}
	if m.interactive {
		return m.interactiveFooterLine()
	}
	return m.footerReasonLine()
}

// footerReasonLine is the list footer: the selected row's reason (or the
// header cursor's cue) before the key legend, each elided to fit, or the
// legend alone when there is nothing to say.
func (m Model) footerReasonLine() string {
	width, _ := m.frameSize()
	return m.footerReasonLineWithin(width)
}

// footerReasonLineWithin is footerReasonLine fitted to width columns, which
// is narrower than the terminal when the note slot takes the right side.
func (m Model) footerReasonLineWithin(width int) string {
	reason := m.selectedRowReason()
	if reason == "" {
		reason = m.headerCursorFooterCue()
	}
	if reason == "" {
		return m.footerLegendWithin(width)
	}
	const gap = "    "
	available := width - len(gap)
	if available <= 0 {
		return m.elideToWidth(reason, width)
	}
	reasonWidth, legendWidth := stringWidth(reason), m.footerLegendWidth()
	if reasonWidth+legendWidth <= available {
		return reason + gap + m.footerKeyLegend()
	}
	reasonBudget := available / 2
	if reasonWidth < reasonBudget {
		reasonBudget = reasonWidth
	}
	legend := m.footerLegendWithin(available - reasonBudget)
	if legend == "" {
		return m.elideToWidth(reason, width)
	}
	return m.elideToWidth(reason, reasonBudget) + gap + legend
}

// footerSegment is one styled piece of the interactive footer and its plain
// display width.
type footerSegment struct {
	styled string
	width  int
}

// footerSegmentsKept is how many leading segments fit in budget columns, each
// joined by a separator and with one more separator reserved before the
// always-present quit hint.
func footerSegmentsKept(segments []footerSegment, budget, sepWidth int) int {
	kept, used := 0, 0
	for _, s := range segments {
		add := s.width
		if kept > 0 {
			add += sepWidth
		}
		if used+add+sepWidth > budget {
			break
		}
		used += add
		kept++
	}
	return kept
}

// interactiveFooterLine is PRD Part II requirement 43's other half: list
// mode's own footer (footerKeyLegend, unchanged in shape) advertises `↵
// interactive`/`a attach`; interactive mode's footer is a DIFFERENT line
// entirely, since none of list mode's bindings are live here -- it states
// plainly that keystrokes are forwarded rather than interpreted, then
// names the one bound exit chord, never listing a key (like `a` or `Y`)
// that interactive mode does not itself bind.
//
// R133 part 2 prepends the scrolled-back position cue (interactiveScrollCue)
// ahead of that unchanged base line, separated by the same `sep` this line
// already uses between its own two segments, whenever m.interactiveScrollOffset
// (read here already healed -- see mainView's own doc for why it is safe to
// read directly at this point) is not the live bottom. At offset 0
// interactiveScrollCue returns "" and this renders byte-identical to the
// pre-R133-part-2 line.
//
// R134 (PRD phase4b, GH #30) adds a third, optional segment: Shift+PgUp/PgDn
// IS bound while interactive (updateInteractive's mouse-wheel and key
// handling), so this line's own "never name a key interactive mode does
// not itself bind" rule already permits naming it -- the prior omission
// was an oversight, not a policy. It is advertised only while scrolled
// back (cue != ""), the PRD's own sanctioned simplification: at the live
// bottom the line stays EXACTLY as it rendered before R134 (still
// asserted by interactive_footer_scroll_cue_test.go's byte-identical,
// no-"scroll"-wording check), never naming the scroll keys where there is
// nothing to scroll back FROM.
//
// Room at 80 columns is tight -- the cue alone plus the mandatory Ctrl+Q
// segment can already consume most of the frame -- so once scrolled back,
// the three optional segments degrade the way footerLegendWithin degrades
// the list-mode legend: whole segments drop, one at a time from the least
// essential end, the instant the next one would not fit, and Ctrl+Q --
// the one way out of interactive mode -- is never among the segments
// considered for dropping; it is appended only once every other segment
// has already been decided, and always renders in full. Priority, most
// important (survives longest) first: the cue itself (states the view is
// not live -- R133), then the R134 scroll-key advertisement, then the
// pre-existing forward-note reminder (dropped first: it is the least
// essential of the three, and unlike the other two it is not information
// specific to being scrolled back at all).
//
// R157 adds one more optional segment, shown only when the mouse is on:
// the sidebar wheel, which scrolls the list while interactive (SPEC
// §11.8/§11.9). It ranks below the forward note and drops first, at the
// live bottom as well as scrolled back. With the mouse off the line is
// unchanged from R134, the no-"scroll" live-bottom line included.
func (m Model) interactiveFooterLine() string {
	width, _ := m.frameSize()
	return m.interactiveFooterLineWithin(width)
}

// interactiveFooterLineWithin is interactiveFooterLine fitted to width
// columns, which is narrower than the terminal when the note slot takes the
// right side. The Ctrl+Q hint is dropped last, and only whole: when width is
// less than the hint needs the line is empty, never a partial key.
func (m Model) interactiveFooterLineWithin(width int) string {
	forwardNote := m.colorToken(theme.Hint, "keystrokes forward to the live pane")
	sep := m.glyph(" · ", " - ")
	key := m.colorToken(theme.Key, m.glyph("Ctrl+Q", "Ctrl+Q"))
	hint := m.colorToken(theme.Hint, "leave interactive mode")
	quit := key + " " + hint

	// R157 (SPEC §11.8/§11.9): while interactive, the panel under the
	// pointer decides what the wheel scrolls, and over the sidebar it
	// scrolls the list -- the viewport only, without leaving interactive
	// mode. The footer names that gesture beside the forward note, and
	// only when the mouse is on (m.settings.Mouse gates updateInteractive's
	// wheel handling itself), so it never advertises a gesture that does
	// nothing. It is the least essential segment and drops first.
	sepWidth := stringWidth(sep)
	quitWidth := stringWidth("Ctrl+Q leave interactive mode")
	wheelPlain := interactiveSidebarWheelKey + " " + interactiveSidebarWheelHint
	wheelNote := m.colorToken(theme.Key, interactiveSidebarWheelKey) + " " + m.colorToken(theme.Hint, interactiveSidebarWheelHint)

	unseenPlain := interactiveUnseenKey + " " + interactiveUnseenHint
	unseenNote := m.colorToken(theme.Key, interactiveUnseenKey) + " " + m.colorToken(theme.Hint, interactiveUnseenHint)

	cue := m.interactiveScrollCue()
	if cue == "" {
		if stringWidth("keystrokes forward to the live pane")+sepWidth+quitWidth > width {
			if quitWidth > width {
				// The hint is one whole entry: with less room than it
				// needs (a note took the right side) it is omitted, never
				// shown as a bare key or clipped mid-word.
				return ""
			}
			return quit
		}
		// R327: the unseen jumps trail the optional segments and drop
		// first, so a narrow footer keeps every older entry whole.
		optional := []footerSegment{}
		if m.settings.Mouse {
			optional = append(optional, footerSegment{wheelNote, stringWidth(wheelPlain)})
		}
		optional = append(optional, footerSegment{unseenNote, stringWidth(unseenPlain)})
		return liveFooterLine(width, footerSegment{forwardNote, stringWidth("keystrokes forward to the live pane")}, optional, sep, quit, quitWidth)
	}

	scrollKey := m.colorToken(theme.Key, "Shift+PgUp/PgDn")
	scrollHint := m.colorToken(theme.Hint, "scroll")
	scrollAd := scrollKey + " " + scrollHint

	segments := []footerSegment{
		{m.colorToken(theme.Hint, cue), stringWidth(cue)},
		{scrollAd, stringWidth("Shift+PgUp/PgDn scroll")},
		{forwardNote, stringWidth("keystrokes forward to the live pane")},
	}
	if m.settings.Mouse {
		segments = append(segments, footerSegment{wheelNote, stringWidth(wheelPlain)})
	}
	segments = append(segments, footerSegment{unseenNote, stringWidth(unseenPlain)})

	budget := width - quitWidth
	if budget < 0 {
		// Less room than the hint needs: a note took the right side. The
		// hint is omitted whole rather than shown as a partial key.
		return ""
	}
	kept := footerSegmentsKept(segments, budget, sepWidth)
	if kept == 0 {
		return quit
	}
	parts := make([]string, kept)
	for i := 0; i < kept; i++ {
		parts[i] = segments[i].styled
	}
	return strings.Join(parts, sep) + sep + quit
}

// liveFooterLine joins the forward note, as many of the optional segments as
// fit in order (stopping at the first that does not), and the Ctrl+Q hint.
func liveFooterLine(width int, forward footerSegment, optional []footerSegment, sep, quit string, quitWidth int) string {
	line, used := forward.styled, forward.width
	for _, seg := range optional {
		if used+stringWidth(sep)+seg.width+stringWidth(sep)+quitWidth > width {
			break
		}
		line += sep + seg.styled
		used += stringWidth(sep) + seg.width
	}
	return line + sep + quit
}

// interactiveSidebarWheelKey/Hint are the interactive footer's R157
// segment naming the wheel over the sidebar (SPEC §11.8/§11.9): it scrolls
// the list, as it does in list mode, while interactive mode stays active.
const (
	// R327: the unseen jumps are intercepted while interactive too.
	interactiveUnseenKey  = "Alt+U/Alt+Shift+U"
	interactiveUnseenHint = "unseen"

	interactiveSidebarWheelKey  = "sidebar wheel"
	interactiveSidebarWheelHint = "scrolls the list"
)

// interactiveScrollCue is R133 part 2's own claim (PRD phase4b, GH #30):
// while scrolled back into history, interactive mode's footer states how
// far back the view is and that it is NOT live, so a scrolled-back pane
// looking identical to a live one is never mistaken for one. It returns ""
// at the live bottom (m.interactiveScrollOffset() == 0), which is what lets
// interactiveFooterLine fall back to its pre-existing, unchanged line
// exactly there.
//
// m.interactiveScrollOffset() is read directly rather than re-derived: by
// the time this runs (from interactiveFooterLine, called out of
// mainView's own footerLine), mainView has already stored the healed,
// clamped offset previewBodyLines' own interactive branch returned into
// the shared cell this reads (see mainView's doc) -- reading a stale,
// unhealed position was exactly the bug this cue must not repeat, back
// when nothing threaded that healed value anywhere near the footer at
// all.
//
// The top-of-scrollback wording (interactiveAtTopOfScrollback) is
// deliberately different from the ordinary scrolled-back wording, but
// still names the same clamped line count: "top of scrollback" tells the
// operator scrolling further back will do nothing (there IS no more
// history), which "scrolled back N lines" alone does not.
func (m Model) interactiveScrollCue() string {
	offset := m.interactiveScrollOffset()
	if !m.interactive || offset <= 0 {
		return ""
	}
	dash := m.glyph(" \u2014 ", " - ")
	if m.interactiveAtTopOfScrollback() {
		return fmt.Sprintf("Top of scrollback (%d lines back)", offset) + dash + "not live"
	}
	return fmt.Sprintf("Scrolled back %d lines", offset) + dash + "not live"
}

// interactiveAtTopOfScrollback reports whether the stored scroll offset
// (already healed/clamped by the time this is called -- see
// interactiveScrollCue's own doc) has reached the grid's REAL current
// scrollback length, i.e. scrolling further back could not move the view
// any further no matter how far past it a request asked to go.
// m.interactiveGrid.Grid().ScrollbackLen() is the same accessor
// interactive_scroll_heal_test.go already reads directly to get the real
// bound RenderRows' own clamp targets.
func (m Model) interactiveAtTopOfScrollback() bool {
	if m.interactiveGrid == nil {
		return false
	}
	return m.interactiveScrollOffset() >= m.interactiveGrid.Grid().ScrollbackLen()
}

// belowMinimumNotice is SPEC requirement 14's exact below-minimum copy,
// shared between the footer (footerLine) and the mouse hit-tester so the
// two never disagree about whether it is on screen.
const belowMinimumNotice = "Terminal is below deck's supported minimum of 80x24; showing stacked as far as it fits."

// footerKeyHint pairs one footer key legend entry's key glyph (in both its
// Unicode and DECK_ASCII forms, mirroring m.glyph's own two-string calls
// elsewhere) with the hint word after it. The very first entry (↑/↓) has
// no hint -- it names the up/down keys without a verb, exactly as the
// legend always has -- so hint is left "" there rather than inventing one.
type footerKeyHint struct {
	unicodeKey, asciiKey, hint string

	// eligible reports whether this entry belongs in the footer for the
	// current Model state (SPEC §11.3: "nor does it list a key that would
	// refuse the current selection"). nil means the entry carries no
	// per-row eligibility question at all -- it is a global command that
	// never acts on a row (`n`, `?`, `q`, `↑`/`↓`) -- and it is always
	// shown. A non-nil eligible is always one of the per-action predicates
	// the key handlers themselves call (task 012's
	// canAcknowledge/canKill/canResume/canRestart, plus task 013's
	// canReachPane/canShowDetail/canSwitchProfile/canPinResume), wired
	// through footerRowEligible so the footer can never drift from the key
	// handler's own verdict.
	eligible func(m Model) bool
}

// footerRowEligible answers whether a predicated footer entry belongs in
// the legend: false outright when the list is empty (task 105/§11.3: every
// per-row key vanishes when there is nothing for it to act on), otherwise
// the predicate evaluated over the marked set when batch is true and a
// mark is in force -- ANY marked row the action would actually touch is
// enough to keep the key, mirroring x's own batch handler, which silently
// skips the rows predicate rejects rather than refusing outright -- or
// over the selected row otherwise. Y/r/R never switch to the marked set
// here because their own key handlers (case "Y"/"r"/"R" above) don't
// either: a mark set changes nothing about what pressing those keys does.
func footerRowEligible(m Model, batch bool, predicate func(store.Session) bool) bool {
	if len(m.sessions) == 0 {
		return false
	}
	if batch && len(m.marked) > 0 {
		for _, s := range m.markedSessions() {
			if predicate(s) {
				return true
			}
		}
		return false
	}
	if !m.hasSelectedSession() {
		return false
	}
	session, _ := m.selectedSession()
	return predicate(session)
}

// footerLegend is SPEC requirement 20's key legend, SPEC requirement 35's
// `key`/`hint` tokens applied structurally (task 021) rather than as one
// undifferentiated string: every entry's key glyph and hint word are
// tracked separately so footerKeyLegend can colour them apart, while the
// concatenated visible text (key legend and Unicode fallback) is byte-for-
// byte what it always was, and pending tests that grep for a plain
// substring like "up/down" or "Enter interactive" never see the joins move.
//
// Task 015/D.4: the header cursor's own keys (`c`, `←`, `→`) are NOT here
// and must not be added. This slice is a closed set against SPEC §11.3's
// own fixed-set sentence -- footer_bindings_parity_test.go re-parses
// SPEC.md itself in both directions (TestFooterLegendGlyphSetIsClosedAgainstSpec:
// "tui.go's footerLegend has glyph %q that SPEC.md §11.3's footer
// fixed-set sentence does not name") -- and SPEC.md is read-only to this
// phase, so a glyph SPEC does not name cannot be added without either
// amending the protected spec or weakening its guard. The header cursor is
// documented where it can be: the `?` overlay's own "c / ←/→" keymap line
// (helpText) and detailBody's header-cursor footer line.
var footerLegend = []footerKeyHint{
	{"↑/↓", "up/down", "", nil},
	{"↵", "Enter", "interactive", func(m Model) bool { return footerRowEligible(m, false, canReachPane) }},
	{"a", "a", "attach", func(m Model) bool { return footerRowEligible(m, false, canReachPane) }},
	{"Y", "Y", "acknowledge", func(m Model) bool { return footerRowEligible(m, false, canAcknowledge) }},
	{"n", "n", "new", nil},
	{"x", "x", "kill", func(m Model) bool { return footerRowEligible(m, true, canKill) }},
	{"r", "r", "resume", func(m Model) bool { return footerRowEligible(m, false, m.canResume) }},
	// The footer's own hint word was originally "relaunch" rather than
	// "restart" purely so this entry's length kept the legend's 100-column
	// wrap boundary (a real 100-column PTY, features/pty_driver_test.go's
	// default) landing on a space that NormalizeFrame's trailing-space trim
	// removes. Task 061 (§11.9, PRD Part II) shifted every entry from here
	// on by inserting the new `a` entry above, moving that boundary; no
	// test pins the exact landing column (only the legend's leading
	// "up/down - Enter ..." text, which this insertion left alone), so the
	// wording is kept as "relaunch" for its own sake now, not for the tuning.
	{"R", "R", "relaunch", func(m Model) bool { return footerRowEligible(m, false, canRestart) }},
	// dd and the eligible one of A/U (task 014, SPEC §11.3's curated fixed
	// set) land here, between R and , -- exactly the order that paragraph
	// lists them in. dd shares x's batch treatment (the mark set, when
	// non-empty, acts on the whole batch for both), while A and U stay on
	// the selected row alone, like Y/r/R above -- their own key handlers
	// (case "A"/case "U") never consult m.marked either. P (profile) and p
	// (pin) are deliberately NOT here: SPEC §11.3 keeps them bound, in the
	// `?` overlay and in §11's keymap, but out of the footer -- one line is
	// a budget, and a rarely-pressed per-row action loses it to dd, the
	// A/U reversal and , (settings has no other visible entry point).
	{"dd", "dd", "delete", func(m Model) bool { return footerRowEligible(m, true, canDelete) }},
	{"A", "A", "archive", func(m Model) bool { return footerRowEligible(m, false, canArchive) }},
	{"U", "U", "unarchive", func(m Model) bool { return footerRowEligible(m, false, canUnarchive) }},
	{",", ",", "settings", nil},
	{"i", "i", "detail", func(m Model) bool { return footerRowEligible(m, false, canShowDetail) }},
	{"?", "?", "help", nil},
	{"q", "q", "quit", nil},
}

// footerKeyLegend renders footerLegend into the footer's key legend line,
// each entry's key glyph in the `key` token and its hint word in the
// `hint` token (SPEC requirement 35), joined by the same " · "/" - "
// separator the legend has always used -- never coloured itself, so it
// reads as neutral punctuation between differently-coloured runs rather
// than borrowing either token. Task 013: an entry whose eligible predicate
// (footerRowEligible over one of task 012's own canX functions) rejects
// the current selection -- or the marked set, for the one action (x) that
// switches to it -- is skipped entirely, never rendered as a disabled or
// greyed key; SPEC §11.3 is that the footer either lists a key or it
// doesn't, with nothing in between.
func (m Model) footerKeyLegend() string {
	segments, _ := m.footerLegendSegments()
	return strings.Join(segments, m.glyph(" · ", " - "))
}

// footerLegendSegments renders the eligible entries of footerLegend, one
// styled segment each, paired with the visible width of that segment's
// plain text. Splitting the render from the join is what lets the
// width-aware footer (footerLine) drop whole entries without ever
// measuring an SGR escape as if it occupied cells, and without cutting a
// key glyph or its hint word in half -- a footer showing `Y ackno` claims
// a key that does not exist, which SPEC §11.3 rates worse than no footer.
func (m Model) footerLegendSegments() (segments []string, widths []int) {
	segments = make([]string, 0, len(footerLegend))
	widths = make([]int, 0, len(footerLegend))
	for _, e := range footerLegend {
		if e.eligible != nil && !e.eligible(m) {
			continue
		}
		key := m.glyph(e.unicodeKey, e.asciiKey)
		seg := m.colorToken(theme.Key, key)
		plain := key
		if e.hint != "" {
			seg += " " + m.colorToken(theme.Hint, e.hint)
			plain += " " + e.hint
		}
		segments = append(segments, seg)
		widths = append(widths, stringWidth(plain))
	}
	extra := append(m.bookmarkFooterHints(), m.updateFooterHints()...)
	for _, e := range extra {
		segments = append(segments, m.colorToken(theme.Key, e.unicodeKey)+" "+m.colorToken(theme.Hint, e.hint))
		widths = append(widths, stringWidth(e.unicodeKey+" "+e.hint))
	}
	return segments, widths
}

// footerLegendWidth is the visible width footerKeyLegend needs to render
// in full for the current state.
func (m Model) footerLegendWidth() int {
	_, widths := m.footerLegendSegments()
	sep := stringWidth(m.glyph(" · ", " - "))
	total := 0
	for i, w := range widths {
		if i > 0 {
			total += sep
		}
		total += w
	}
	return total
}

// footerLegendWithin renders the legend into at most budget cells. When
// the eligible keys fit, this is exactly footerKeyLegend. When they do
// not, whole trailing entries are dropped -- never a partial one -- and
// the elision is marked with `…` (`...` under DECK_ASCII) in the `hint`
// token, so the line stays the one line SPEC §11.3 guarantees stays on
// screen and the user can see that the legend is not the whole story (the
// `?` overlay and §11's keymap remain the complete list). A budget too
// narrow for even the first entry plus that marker yields "": the legend
// never clips a key or its text.
func (m Model) footerLegendWithin(budget int) string {
	segments, widths := m.footerLegendSegments()
	sep := m.glyph(" · ", " - ")
	sepWidth := stringWidth(sep)
	if m.footerLegendWidth() <= budget {
		return strings.Join(segments, sep)
	}
	marker := m.colorToken(theme.Hint, m.glyph("…", "..."))
	markerWidth := stringWidth(marker)
	kept, width := 0, 0
	for i, w := range widths {
		next := width + w
		if i > 0 {
			next += sepWidth
		}
		if next+sepWidth+markerWidth > budget {
			break
		}
		width, kept = next, i+1
	}
	if kept == 0 {
		return ""
	}
	return strings.Join(segments[:kept], sep) + sep + marker
}

// elideToWidth clips s to budget cells, marking the clip with `…`
// (`...` under DECK_ASCII) whenever anything was actually dropped, so an
// elided status reason never reads as the whole reason -- the full text is
// in the `i` detail dialog, which is where SPEC §11.3 puts a long one.
func (m Model) elideToWidth(s string, budget int) string {
	if stringWidth(s) <= budget {
		return s
	}
	marker := m.glyph("…", "...")
	if budget <= stringWidth(marker) {
		return truncateToWidth(s, budget)
	}
	return truncateToWidth(s, budget-stringWidth(marker)) + marker
}

// sidebarSocketHeaderText is the sidebar's socket/profile header line
// (SPEC's "Display" bullet, R155, `internal/tui/tui.go:6100` in the PRD's
// own line reference): default's line stays exactly "socket: <socket>" --
// byte-identical to every render before this task -- while a named
// profile's line grows a "profile: <name> · " prefix in front of it. When
// the combined line does not fit contentWidth, the socket half elides
// FIRST (via elideToWidth, so a real clip still gets `…`/`...`) because the
// profile name is what matters at a glance; only if eliding the socket half
// down to nothing still does not make room does the profile half itself
// get elided too, so the line is never wider than contentWidth regardless
// of how narrow the sidebar gets.
func (m Model) sidebarSocketHeaderText(contentWidth int) string {
	socketPart := fmt.Sprintf("socket: %s", m.settings.Socket)
	if !m.isNamedProfile() {
		return socketPart
	}
	profilePart := fmt.Sprintf("profile: %s", m.settings.Profile)
	sep := m.glyph(" · ", " - ")
	full := profilePart + sep + socketPart
	if stringWidth(full) <= contentWidth {
		return full
	}
	budget := contentWidth - stringWidth(profilePart) - stringWidth(sep)
	if budget <= 0 {
		return m.elideToWidth(profilePart, contentWidth)
	}
	return profilePart + sep + m.elideToWidth(socketPart, budget)
}

// renderSideBySideFrame draws two panels sharing one seam (SPEC requirement
// 18): the sidebar draws its top/left/bottom borders only, and the
// preview's own left border is the seam, so there is exactly one vertical
// bar between them, never "││". This same shape also draws the collapsed
// strip (a narrower "sidebar" panel beside a wider preview); task 015 fills
// in the strip's own content.
//
// The second return is the interactive scroll offset previewBodyLines'
// own interactive branch healed while rendering the preview body (R133
// part 1) -- 0 when m.interactive is false, meaningless either way to a
// caller that is not about to feed it back into the footer's own cue
// (R133 part 2). mainView is that caller.
func (m Model) renderSideBySideFrame(layout LayoutResult) ([]string, int) {
	sw, pw := layout.Sidebar.Width, layout.Preview.Width
	height := layout.Sidebar.Height
	contentRows := height - 2
	if contentRows < 0 {
		contentRows = 0
	}
	collapsed := layout.Effective == LayoutCollapsed
	sidebarTop := m.sidebarTopLine(sw, m.sidebarTitleText())
	var sidebar []string
	var sidebarGutter []string
	var sidebarBg []theme.Token
	if collapsed {
		// The 3-column strip has no room for the "deck — sessions" title
		// and draws its own attention-count content instead of session
		// rows (task 015, SPEC requirement 15).
		sidebarTop = m.sidebarTopLine(sw, "")
		sidebar = fitLines(m.collapsedStripLines(), contentRows)
	} else {
		// sidebarVisibleEntries applies the wheel-scroll offset (task 028)
		// through the identical entries hitTest resolves clicks against.
		visible := m.sidebarVisibleEntries(sidebarEntryContentWidth(layout), contentRows)
		sidebar = make([]string, len(visible))
		sidebarGutter = make([]string, len(visible))
		sidebarBg = make([]theme.Token, len(visible))
		for i, e := range visible {
			sidebar[i] = e.text
			sidebarGutter[i] = e.gutter
			sidebarBg[i] = e.bg
		}
	}
	preview, previewOwners, scrollOffset := m.previewBodyLines(max(pw-4, 0), contentRows)
	lines := make([]string, 0, height)
	lines = append(lines, sidebarTop+m.previewTopLine(pw, m.previewTitle(), true))
	for i := 0; i < contentRows; i++ {
		var sidebarLine string
		if collapsed {
			sidebarLine = m.collapsedStripContentLine(sw, sidebar[i])
		} else {
			sidebarLine = m.sidebarContentLine(sw, sidebarGutter[i], sidebar[i], sidebarBg[i])
		}
		lines = append(lines, sidebarLine+m.previewContentLine(pw, preview[i], bool(previewOwners[i])))
	}
	lines = append(lines, m.sidebarBottomLine(sw)+m.previewBottomLine(pw, true))
	return lines, scrollOffset
}

// collapsedStripLines is the 3-column collapsed strip's own content (SPEC
// requirement 15): the `»` glyph, then the attention count's digits each
// on their own line so a multi-digit count still reads inside the strip's
// single content column. attentionCount goes through the shared
// NeedsAttention answer (internal/tui/attention.go, task 025), so this
// count always agrees with the sort and `space`.
func (m Model) collapsedStripLines() []string {
	lines := []string{m.glyph("»", ">")}
	for _, r := range strconv.Itoa(m.attentionCount()) {
		lines = append(lines, string(r))
	}
	return lines
}

// attentionCount counts sessions that need attention (SPEC requirements 31,
// 32), via the single shared NeedsAttention answer also used by the
// attention sort and `space` (Model.nextAttentionSelection) — the three can
// never disagree about what counts.
func (m Model) attentionCount() int {
	n := 0
	for _, s := range m.sessions {
		if NeedsAttention(s) {
			n++
		}
	}
	return n
}

// nextAttentionSelection is `space`'s own step (SPEC requirements 31, 32):
// the index of the next *visible* session needing attention, searching
// forward from just after from's VISUAL position and wrapping around the
// whole painted list back through from itself, so a lone session needing
// attention (including the one already selected) is still found rather
// than treated as "nothing needs attention". Wrapping is done over
// visualOrder (painted order), not m.sessions index order, for the same
// reason ↑/↓ and PgUp/PgDn do (002-steering.md): otherwise `space` could
// jump backwards or skip a visible row whenever a workspace's sessions
// are non-adjacent in m.sessions. ok is false only when no visible
// session needs attention at all, in which case the caller must leave
// selection (and everything else) untouched — this function never
// mutates m.sessions or any session's status, only answers where to move.
func (m Model) nextAttentionSelection(from sidebarCursor) (sidebarCursor, bool) {
	return m.stepSelection(from, 1, NeedsAttention)
}

// stepSelection walks the painted list from from's visual position, one
// visible session row at a time in direction dir (+1 forward, -1 backward),
// wrapping through the whole list back to from itself, and returns the first
// row match accepts. ok is false when no visible session matches. It only
// answers where to move: it never mutates anything.
func (m Model) stepSelection(from sidebarCursor, dir int, match func(store.Session) bool) (sidebarCursor, bool) {
	order := m.visualOrder()
	n := len(order)
	if n == 0 {
		return from, false
	}
	pos := -1
	if dir < 0 {
		pos = n
	}
	for i, c := range order {
		if c == from {
			pos = i
			break
		}
	}
	for step := 1; step <= n; step++ {
		c := order[((pos+dir*step)%n+n)%n]
		idx, ok := c.SessionIndex()
		if ok && m.isSessionVisible(idx) && match(m.sessions[idx]) {
			return c, true
		}
	}
	return from, false
}

// renderStackedFrame draws the below-80-column fallback (SPEC §11.2): the
// list and the preview stack vertically with no seam between them, so each
// keeps all four of its own borders.
//
// The second return mirrors renderSideBySideFrame's own: the interactive
// scroll offset previewBodyLines healed while rendering the preview body
// (R133 part 1), 0 when m.interactive is false.
func (m Model) renderStackedFrame(layout LayoutResult) ([]string, int) {
	lw, lh := layout.Sidebar.Width, layout.Sidebar.Height
	pw, ph := layout.Preview.Width, layout.Preview.Height
	var lines []string
	scrollOffset := 0
	if lh >= 2 {
		listRows := lh - 2
		visible := m.sidebarVisibleEntries(sidebarEntryContentWidth(layout), listRows)
		body := make([]string, len(visible))
		gutters := make([]string, len(visible))
		bgs := make([]theme.Token, len(visible))
		for i, e := range visible {
			body[i] = e.text
			gutters[i] = e.gutter
			bgs[i] = e.bg
		}
		sidebarFocused := !m.previewFocused()
		lines = append(lines, m.fullBoxTop(lw, m.sidebarTitleText(), sidebarFocused))
		for i := 0; i < listRows; i++ {
			lines = append(lines, m.fullBoxContentLine(lw, gutters[i], body[i], sidebarFocused, bgs[i]))
		}
		lines = append(lines, m.fullBoxBottom(lw, sidebarFocused))
	}
	if ph >= 2 {
		previewRows := ph - 2
		body, bodyOwners, previewScrollOffset := m.previewBodyLines(max(pw-4, 0), previewRows)
		scrollOffset = previewScrollOffset
		previewFocused := m.previewFocused()
		lines = append(lines, m.fullBoxTop(pw, m.previewTitle(), previewFocused))
		for i := 0; i < previewRows; i++ {
			// fullBoxPreviewContentLine, not fullBoxContentLine: body[i] MAY be
			// a captured tmux pane's own screen content, which must never be
			// repainted (task 006/R118) -- see that function's own doc comment.
			// bodyOwners[i] (task 002/B1) is how it tells deck's own placeholder
			// copy apart from that foreign content, since this loop's body[i]
			// alone can no longer distinguish them.
			lines = append(lines, m.fullBoxPreviewContentLine(pw, body[i], previewFocused, bool(bodyOwners[i])))
		}
		lines = append(lines, m.fullBoxBottom(pw, previewFocused))
	}
	return lines, scrollOffset
}

// sidebarTitleText is the plain (uncoloured) form of the sidebar's title,
// used by the stacked layout's fullBoxTop, which has no special-cased
// "deck" colour run the way sidebarTitleLine does.
func (m Model) sidebarTitleText() string {
	title := "deck" + m.glyph(" — ", " - ") + "sessions"
	if n := m.unseenCount(); n > 0 {
		title += m.glyph(" · ", " - ") + strconv.Itoa(n) + " unseen"
	}
	return title
}

// unseenMarker is the one unseen marker (R324): `◆`, one column, distinct
// from the `●` waiting status glyph; `!` under DECK_ASCII / [ui] ascii.
func (m Model) unseenMarker() string {
	return m.glyph("◆", "!")
}

// unseenCount is the header's "N unseen" figure: the rows that carry the
// unseen marker (store.Session.Unseen), counted over every session in the
// list. It reads the row; it never writes one and never orders anything.
func (m Model) unseenCount() int {
	n := 0
	for _, s := range m.sessions {
		if s.Unseen() {
			n++
		}
	}
	return n
}

// sidebarEntryContentWidth is the ONE answer to "how many columns of text
// does a sidebar entry actually get this frame" (task 011's own rejection
// cure): every caller that lays entries out -- renderSideBySideFrame,
// renderStackedFrame, hitTest/hitTestStacked, scrollSessionIntoView and
// sidebarContentDims -- reads it from here rather than re-deriving the
// subtraction, because a caller that overstates the budget by even one
// column hands sidebarEntries a width its own line builders trust, and
// then sidebarContentLine's padTrunc silently crops the overflow off the
// RIGHT edge -- which is exactly where groupHeaderText puts the member
// count SPEC §11 says never elides.
//
// The figures come from the two line builders themselves, not from the
// panel's total width:
//   - side-by-side (sidebarContentLine): width-3 -- left border, one
//     leading pad column (requirement 17), and the trailing pad column
//     before the seam (requirement 18).
//   - stacked (fullBoxContentLine): width-4 -- both borders plus both pad
//     columns, since a stacked list box owns its right border too.
//
// A row entry's own gutter (the selection arrow / mark cue) shrinks the
// budget further at render time, and is deliberately NOT subtracted here:
// sidebarRowLines hands back raw untruncated row text by design and lets
// padTrunc crop it, so a row is unaffected by this figure, while headers
// (gutter "") get exactly their real budget.
func sidebarEntryContentWidth(layout LayoutResult) int {
	if layout.Effective == LayoutStacked {
		return max(layout.Sidebar.Width-4, 0)
	}
	return max(layout.Sidebar.Width-3, 0)
}

// sidebarBodyLines is the sidebar's content, before it is fit to the
// panel's actual content height: an optional socket line, the empty state,
// or every session's two-line row (SPEC §11.3: "the empty state and Press n
// copy now live inside the sidebar"). The tmux-unavailable startup note is
// not part of this body — see mainView's full-width banner.
func (m Model) sidebarBodyLines() []string {
	entries := m.sidebarEntries(60)
	lines := make([]string, len(entries))
	for i, e := range entries {
		lines[i] = e.text
	}
	return lines
}

// sidebarLineKind distinguishes what a sidebarEntry line actually is, so
// hit-testing (SPEC §11.8, task 028) can resolve a clicked line back to a
// group header or a session row through the exact same content this
// function feeds the renderer -- "exactly one geometry implementation", per
// the task's own success criterion.
type sidebarLineKind int

const (
	sidebarLineOther sidebarLineKind = iota
	sidebarLineHeader
	sidebarLineRow
)

// entryMatchesCursor reports whether sidebarEntry e is the visual line a
// given sidebarCursor names (task 012/D.1): a header cursor matches the
// sidebarLineHeader entry sharing its group id, a row cursor matches the
// sidebarLineRow entry(ies) sharing its session index -- a multi-line row
// can have more than one matching entry, which is exactly why callers
// (followSelectionViewport, scrollSessionIntoView's row case) track both
// the first and last matching index rather than assuming one.
func (m Model) entryMatchesCursor(e sidebarEntry, c sidebarCursor) bool {
	if idx, ok := c.SessionIndex(); ok {
		return e.kind == sidebarLineRow && e.sessionIndex == idx
	}
	if gid, ok := c.GroupID(); ok {
		return e.kind == sidebarLineHeader && e.groupID == gid
	}
	return false
}

// sidebarEntry is one rendered line of the sidebar body, tagged with enough
// to resolve a click: sidebarLineHeader carries workspace (its display
// name) and groupID (its durable identity, task 013/R129 part 3 -- what
// collapse state and the §11.8 hit-test actually key off of), sidebarLineRow
// carries SessionIndex (an index into m.sessions), and sidebarLineOther
// (the socket line, the empty state) carries neither.
type sidebarEntry struct {
	text         string
	kind         sidebarLineKind
	groupName    string
	groupID      int64
	sessionIndex int
	// bg (task 321/R58b) is the selection/selection_idle/surface-stripe
	// background token a sidebarLineRow entry wants painted across the
	// full panel width by sidebarContentLine; "" (the zero value) for
	// every non-row entry (headers, the socket line, the empty-state
	// message), which never carry a background.
	bg theme.Token
	// gutter (task 008/R119) is a sidebarLineRow entry's own reserved
	// leftmost columns -- the selection arrow/mark cue -- composed by
	// sidebarRowLines OUTSIDE text, so sidebarContentLine's padTrunc never
	// sees it and the row's own content budget shrinks by its width
	// (SPEC §11.3). "" (the zero value) for every non-row entry, which
	// reserves no gutter and gets the panel's full content width, exactly
	// as before this task.
	gutter string
}

// sidebarEntries is sidebarBodyLines' one real implementation: every line
// the sidebar can render, each tagged with what it is. sidebarBodyLines
// (the renderer's own text-only view) and hitTest (task 028's click
// resolution) both build on this rather than keeping two descriptions of
// the same content in sync by hand.
func (m Model) sidebarEntries(contentWidth int) []sidebarEntry {
	var entries []sidebarEntry
	m.bookmarkSlots = m.loadBookmarkSlots()
	if m.settings.Socket != "" {
		entries = append(entries, wrappedSidebarEntries(m.sidebarSocketHeaderText(contentWidth), contentWidth)...)
	}
	if len(m.sessions) == 0 && m.filterQuery != "" {
		// Task 123/I-10: a filter query in force with zero matches is a
		// different state from a genuinely empty store -- there is
		// nothing to create here, and "press n" would be misleading copy
		// while a query is narrowing an otherwise non-empty list. This is
		// also the one state that renders NO group header at all: a
		// defined-but-empty group can never match a query (SPEC §11's
		// "under an active filter only groups with a match render"), so
		// groupSessions() deliberately seeds nothing while filtering.
		return append(entries, wrappedSidebarEntries(fmt.Sprintf("No sessions match %q.", m.filterQuery), contentWidth)...)
	}
	if len(m.sessions) == 0 {
		// cure-01-02: an unfiltered sidebar with no sessions still renders
		// its group structure below -- every DEFINED group plus the
		// structural default, each with (0), per SPEC §11's "a group the
		// user defined but has not filled yet still renders" and R129's
		// "default always exists". The empty-state copy is kept alongside
		// it (SPEC §11.3: "the empty state and Press n copy now live
		// inside the sidebar") rather than replacing it, and is emitted
		// FIRST so it stays legible at the supported 80x24 floor however
		// many empty groups are defined below it.
		entries = append(entries, wrappedSidebarEntries("No sessions yet. Press n to create a session.", contentWidth)...)
	}
	// Task 084: sessionPos counts only rendered SESSION rows, continuing
	// across group boundaries -- a workspace header never advances or
	// resets it, so the stripe phase a session gets does not depend on
	// which group happens to precede it.
	//
	// task 003/R141, GH #39: a header reserves NO gutter at all (its
	// sidebarEntry.gutter is always "", unlike cure-01-02's original
	// 2-column "> " cue) -- its chevron lands in the exact same column
	// session rows' own text does, level with the socket line. The cursor
	// cue lives entirely in the header's TEXT/BACKGROUND now:
	// headerSelectionCue answers the selection background token plus
	// whether this header is selected, and groupHeaderText wraps its own
	// composed text in reverse video when selected -- an SGR attribute,
	// so it survives NO_COLOR/ascii the same way the old glyph did, without
	// shifting the header's rendered width or left column between
	// selected and unselected (there is no gutter width to add or drop).
	sessionPos := 0
	for _, group := range m.groupSessions() {
		entries = m.appendGroupEntries(entries, group, contentWidth, &sessionPos)
	}
	return entries
}

// wrappedSidebarEntries is text word-wrapped to the sidebar's content width,
// one plain (no gutter, no background) entry per physical line.
func wrappedSidebarEntries(text string, contentWidth int) []sidebarEntry {
	var entries []sidebarEntry
	for _, line := range wrapText(text, contentWidth) {
		entries = append(entries, sidebarEntry{text: line})
	}
	return entries
}

// appendGroupEntries appends one group's header entry and, unless the group
// is collapsed, its session rows. sessionPos is the running count of rendered
// session rows, advanced here so the stripe phase continues across groups.
func (m Model) appendGroupEntries(entries []sidebarEntry, group sidebarGroup, contentWidth int, sessionPos *int) []sidebarEntry {
	headerBg, headerSelected := m.headerSelectionCue(group.GroupID)
	headerText := m.groupHeaderText(group, contentWidth, headerSelected)
	entries = append(entries, sidebarEntry{text: headerText, kind: sidebarLineHeader, groupName: group.Name, groupID: group.GroupID, gutter: "", bg: headerBg})
	if m.isGroupCollapsed(group.GroupID) {
		return entries
	}
	for _, is := range group.Sessions {
		lines, gutter, bg := m.sidebarRowLines(is.Index, is.Session, *sessionPos%2 == 1)
		for i, line := range lines {
			entries = append(entries, sidebarEntry{text: line, gutter: gutter[i], kind: sidebarLineRow, sessionIndex: is.Index, bg: bg})
		}
		*sessionPos++
	}
	return entries
}

// selectedRowAnchor is the id of the session under a row cursor (empty when
// the cursor index is out of range) and whether the cursor is on a row at
// all rather than on a group header.
func (m Model) selectedRowAnchor() (id string, onRow bool) {
	idx, ok := m.selected.SessionIndex()
	if !ok {
		return "", false
	}
	if idx >= 0 && idx < len(m.sessions) {
		id = m.sessions[idx].ID
	}
	return id, true
}

// resortSessionsLive re-sorts the exact session set already held in
// m.baseSessions/m.sessions for the just-changed [ui] sort_order
// (requirement R53/task 306's settingsApplyLiveFields consumer) -- unlike
// sessionsLoaded's own resort above, which reacts to a fresh ListSessions
// result, this reorders the SAME sessions already on screen, so previous
// and incoming are deliberately the same slice for every
// sortSessionsByOrder/sortSessionsByAttentionStable call below (a
// same-set re-sort, not a reconcile). The selected SESSION is preserved by
// id -- never by index, since that is exactly what a re-sort can change --
// and scrollSessionIntoView keeps its row inside the sidebar's visible
// window, mirroring requirement 52's own one-shot new-session path.
func (m *Model) resortSessionsLive() {
	selectedID, selectedWasRow := m.selectedRowAnchor()
	order, _ := m.effectiveSortOrder()
	// R129/task 011: group order (when grouping is on) is now alphabetical
	// with default last (internal/tui/group.go's groupSortsBefore), never
	// attention-ranked, so this no longer needs reorderPreservingGrouping
	// (deleted this task) to compose group order with a non-attention row
	// order -- see sessionsLoaded's own identical simplification above.
	switch order {
	case SortOrderAttention:
		m.baseSessions = sortSessionsByAttentionStableHeld(m.baseSessions, m.baseSessions, m.engagementHold())
	default:
		m.baseSessions = sortSessionsByOrder(m.baseSessions, m.baseSessions, order, m.settings.OutputBucket)
	}
	m.sessions = m.filteredSessions()
	// A header cursor (task 012/D.1) is untouched here -- its own identity
	// is a durable group id, never an m.sessions index, so a same-set
	// re-sort that only shuffles ROW order never invalidates it.
	if !selectedWasRow {
		return
	}
	if idx := indexOfSessionID(m.sessions, selectedID); idx >= 0 {
		m.selected = rowCursor(idx)
		// R142/GH #40: a drifted wheel keeps its own viewport offset
		// across a live re-sort too, exactly as it does across a
		// background reload -- only re-clamped to the (possibly
		// shorter) re-sorted entry count, never snapped back onto the
		// selection's new position, which the id-based lookup above
		// already keeps tracking off screen.
		if m.sidebarScrollDrifted {
			m.clampDriftedSidebarScroll()
		} else {
			m.scrollSessionIntoView(idx)
		}
	} else if idx, _ := m.selected.SessionIndex(); idx >= len(m.sessions) {
		m.selected = rowCursor(max(0, len(m.sessions)-1))
		if m.sidebarScrollDrifted {
			m.clampDriftedSidebarScroll()
		}
	}
}

// setSelection is the one seam every selection-changing gesture (task
// 007/R136: up/down, PgUp/PgDn, space, `c`, `g`/`G`, and both `/` filter
// paths) assigns the selection through, instead of writing m.selected
// directly. It assigns c (task 012/D.1: a sidebarCursor -- a header or a
// row -- rather than a bare session index) and then follows it with
// followSelectionViewport, so the viewport-follow behaviour lives in
// exactly one place rather than being re-derived at each of those call
// sites. scrollSidebar (mouse.go's wheel binding, SPEC §11.8 "wheel
// scrolls the list, without changing selection") deliberately never calls
// this -- it moves sidebarScroll
// without touching m.selected at all, the opposite half of the contract.
func (m *Model) setSelection(c sidebarCursor) {
	if m.entryRefusal.active && c != m.selected {
		// SPEC §11.9 (task 008/R143, GH #38): the banner "clears ... when
		// the selection moves" -- literally any change of cursor, not only
		// a move off the refused session specifically. There is exactly
		// one row per session, so a cursor change that is not a no-op
		// (clicking the row that is already selected) always names a
		// different stop -- the refusal is cleared OUTRIGHT here, not
		// merely hidden for the new selection the way
		// activeEntryRefusalForSelection's own session-match guard already
		// did, so navigating back to the originally-refused session later
		// does not resurrect a stale banner.
		m.clearEntryRefusal()
	}
	m.selected = c
	m.selectedByUser = true
	m.followSelectionViewport()
}

// hasSelectedSession reports whether the cursor currently names a valid
// row: false when it rests on a header (task 012/D.1 -- sidebarCursor's
// SessionIndex is deliberately unreadable there) or when its session
// index has drifted out of m.sessions' current bounds (the same guard
// every direct m.sessions[m.selected] read used to need before the cursor
// could ever be anything but a bare row index).
func (m Model) hasSelectedSession() bool {
	idx, ok := m.selected.SessionIndex()
	return ok && idx >= 0 && idx < len(m.sessions)
}

// selectedSession resolves the session the cursor currently names, or
// ok=false exactly when hasSelectedSession would be false -- the one
// seam every session-scoped dialog body/handler below reads the
// selection through instead of indexing m.sessions[m.selected] directly
// (which no longer compiles: sidebarCursor has no bare int field to index
// with).
func (m Model) selectedSession() (store.Session, bool) {
	idx, ok := m.selected.SessionIndex()
	if !ok || idx < 0 || idx >= len(m.sessions) {
		return store.Session{}, false
	}
	return m.sessions[idx], true
}

// interactiveTargetSession resolves the session interactive mode is
// actually attached to (SPEC §11.6, R138) -- the one previewTitle names --
// independent of m.selected. A header press that folds the interactive
// session's own group deliberately re-targets the cursor onto that
// group's header (setGroupCollapsed's own doc: "a row cursor whose
// session belongs to the group being folded... lands on that same
// group's own header"), so selectedSession's cursor-based lookup stops
// resolving to it the moment that happens, even though interactive mode
// itself, its target, transport and window geometry are all untouched by
// a fold (folding never calls enterInteractive/exitInteractive).
// m.interactiveWindowTarget -- the deck_<slug> window name claimed at
// entry (enterInteractiveBody) -- is the identity that DOES survive a
// fold, so this re-derives the session by regenerating each candidate's
// own window target (tmux.SessionName, a pure string computation, no
// tmux call) and matching it, rather than trusting the cursor. ok is
// false when interactive mode is off, no target was claimed, or the
// claimed session has since left m.sessions (e.g. deleted mid-session).
func (m Model) interactiveTargetSession() (store.Session, bool) {
	if !m.interactive || m.interactiveWindowTarget == "" {
		return store.Session{}, false
	}
	for _, session := range m.sessions {
		target, err := tmux.SessionName(session.Slug)
		if err == nil && target == m.interactiveWindowTarget {
			return session, true
		}
	}
	return store.Session{}, false
}

// interactiveTargetIndex is interactiveTargetSession's own m.sessions
// index (R157/SPEC §11, cure-01-06): the identical resolution, by the
// identical identity (m.interactiveWindowTarget, never m.selected/a
// cursor), for the one caller (revealInteractiveDriftTarget,
// interactive.go) that also needs the target's current GROUP
// (sessionGroupID(m.sessions[idx])) to tell whether a header fold has
// hidden its row -- a question interactiveTargetSession's own
// store.Session return cannot answer without the index into m.sessions
// that produced it.
func (m Model) interactiveTargetIndex() (int, bool) {
	if !m.interactive || m.interactiveWindowTarget == "" {
		return 0, false
	}
	for i, session := range m.sessions {
		target, err := tmux.SessionName(session.Slug)
		if err == nil && target == m.interactiveWindowTarget {
			return i, true
		}
	}
	return 0, false
}

// followSelectionViewport scrolls the sidebar viewport (SPEC requirement
// 52-style) so the CURRENT selection's own entry-line span (its two
// sidebarLineRow entries, sidebarEntries) ends up fully inside the
// sidebar's content window, the same as scrollSessionIntoView below, but
// additionally keeping one whole session row (selectionViewportMargin's
// two sidebarLineRow entries) of context on the side being approached --
// where the list actually has a row there to show. The margin is measured
// in sidebarLineRow entries, not in raw entry lines, so an intervening
// group header (a sidebarLineGroupHeader entry at a group boundary) is
// carried in addition to that whole row rather than eating half of it.
// Where the list has no row to offer there (the selection is within one
// row of the list's own top or bottom), the window instead sits flush
// against that end: clampSidebarScroll is the single place that bounds the
// result into [0, max(0, total-contentHeight)], so this never returns a
// negative offset or leaves a blank tail below the last entry. The
// selection's own span always wins over the context margin, so a window
// too short to hold both still shows the selected row itself.
func (m *Model) followSelectionViewport() {
	layout := m.computeLayout()
	contentWidth := sidebarEntryContentWidth(layout)
	contentHeight := layout.Sidebar.Height - 2
	if contentHeight <= 0 {
		return
	}
	entries := m.sidebarEntries(contentWidth)
	start, end := m.selectedEntrySpan(entries)
	if start == -1 {
		return
	}
	topTarget, bottomTarget := selectionMarginTargets(entries, start, end)
	offset := m.sidebarScroll
	if topTarget < offset {
		offset = topTarget
	}
	if bottomTarget >= offset+contentHeight {
		offset = bottomTarget - contentHeight + 1
	}
	// The selected row itself outranks the context margin: in a window too
	// short to hold both, keep the selection visible and drop the context.
	if end >= offset+contentHeight {
		offset = end - contentHeight + 1
	}
	if start < offset {
		offset = start
	}
	m.sidebarScroll = clampSidebarScroll(offset, len(entries), contentHeight)
}

// selectedEntrySpan returns the first and last index in entries that belong
// to the selected cursor, or -1, -1 when none of them do.
func (m *Model) selectedEntrySpan(entries []sidebarEntry) (start, end int) {
	start, end = -1, -1
	for i, e := range entries {
		if !m.entryMatchesCursor(e, m.selected) {
			continue
		}
		if start == -1 {
			start = i
		}
		end = i
	}
	return start, end
}

// selectionMarginTargets returns topTarget/bottomTarget, the outermost entry
// indices the context margin asks for: walk outward from the selection's
// span until selectionViewportMargin *row* entries have been consumed, so
// headers passed on the way are included on top of that whole row instead of
// counting against it.
func selectionMarginTargets(entries []sidebarEntry, start, end int) (topTarget, bottomTarget int) {
	const selectionViewportMargin = 2 // one whole session row: two sidebarLineRow entries
	topTarget = start
	for i, want := start-1, selectionViewportMargin; i >= 0 && want > 0; i-- {
		if entries[i].kind == sidebarLineRow {
			want--
		}
		topTarget = i
	}
	bottomTarget = end
	for i, want := end+1, selectionViewportMargin; i < len(entries) && want > 0; i++ {
		if entries[i].kind == sidebarLineRow {
			want--
		}
		bottomTarget = i
	}
	return topTarget, bottomTarget
}

// scrollSessionIntoView adjusts m.sidebarScroll (SPEC requirement 52) so
// that the session at m.sessions[sessionIndex]'s row is fully within the
// sidebar's current content window, moving the offset the minimum amount
// necessary -- up if the row starts above the window, down if any of its
// lines fall below it -- and leaving it untouched if the row is already
// fully visible. Ordinary selection moves (↑/↓, PgUp/PgDn) never auto-
// scroll today; this one-shot path exists so landing on a freshly created
// session is visible without an extra keystroke, without changing that
// general behaviour. A sessionIndex not currently present as a row entry
// (e.g. its group is collapsed) leaves the scroll offset untouched.
func (m *Model) scrollSessionIntoView(sessionIndex int) {
	layout := m.computeLayout()
	contentWidth := sidebarEntryContentWidth(layout)
	contentHeight := layout.Sidebar.Height - 2
	if contentHeight <= 0 {
		return
	}
	entries := m.sidebarEntries(contentWidth)
	start, end := -1, -1
	for i, e := range entries {
		if e.kind == sidebarLineRow && e.sessionIndex == sessionIndex {
			if start == -1 {
				start = i
			}
			end = i
		}
	}
	if start == -1 {
		return
	}
	offset := m.sidebarScroll
	if start < offset {
		offset = start
	}
	if end >= offset+contentHeight {
		offset = end - contentHeight + 1
	}
	m.sidebarScroll = clampSidebarScroll(offset, len(entries), contentHeight)
}

// clampDriftedSidebarScroll re-clamps m.sidebarScroll to the sidebar's
// CURRENT entry count (SPEC §11, R142/GH #40: a wheel drift "keeps
// m.sidebarScroll (clamped to the new list length)" across a background
// reload, re-sort or re-group) without moving it toward the selection at
// all -- the drifted counterpart to followSelectionViewport and
// scrollSessionIntoView, called instead of either whenever
// m.sidebarScrollDrifted is true so a list that got shorter never leaves
// the wheel's own offset past the new bottom, while a list that merely
// changed order or membership above the fold leaves the offset exactly
// where the wheel put it.
func (m *Model) clampDriftedSidebarScroll() {
	layout := m.computeLayout()
	contentWidth := sidebarEntryContentWidth(layout)
	contentHeight := layout.Sidebar.Height - 2
	if contentHeight <= 0 {
		return
	}
	entries := m.sidebarEntries(contentWidth)
	m.sidebarScroll = clampSidebarScroll(m.sidebarScroll, len(entries), contentHeight)
}

// clampSidebarScroll bounds a raw scroll offset into [0, max(0,
// total-contentHeight)] (SPEC §11.8's wheel scroll, task 028): never
// negative, and never past the point where the last line would leave the
// panel's bottom empty while there is still content to show.
func clampSidebarScroll(raw, total, contentHeight int) int {
	maxScroll := total - contentHeight
	if maxScroll < 0 {
		maxScroll = 0
	}
	if raw < 0 {
		return 0
	}
	if raw > maxScroll {
		return maxScroll
	}
	return raw
}

// sidebarVisibleEntries returns exactly contentHeight sidebarEntry values
// currently shown in the sidebar's content area, applying the wheel-scroll
// offset (task 028). Both renderSideBySideFrame/renderStackedFrame's actual
// drawing and hitTest's click resolution call this same function, so a
// scrolled frame and a click against it can never disagree about which
// entry is on which line.
func (m Model) sidebarVisibleEntries(contentWidth, contentHeight int) []sidebarEntry {
	entries := m.sidebarEntries(contentWidth)
	offset := clampSidebarScroll(m.sidebarScroll, len(entries), contentHeight)
	var visible []sidebarEntry
	if offset < len(entries) {
		visible = entries[offset:]
	}
	if len(visible) > contentHeight {
		visible = visible[:contentHeight]
	}
	out := make([]sidebarEntry, contentHeight)
	copy(out, visible)
	return out
}

// sidebarGutterBar renders the two-line gutter bar SPEC §11.3 requires for
// a session row's leftmost columns: line 1 carries `>` when selected, line
// 2 carries the mark glyph (`✓`, `*` under DECK_ASCII) when marked, and
// BOTH lines of the bar share one background -- `accent` when selected
// (selection wins over marked when a row is both, so the same bar never
// carries two different colours across its own two lines), `badge` when
// marked but not selected, or no painted background at all when the row
// is neither (plain "  "/"  ", inheriting whatever background
// sidebarContentLine's outer canvasBackground span already has open --
// the row's stripe/selection background, never a bar colour of its own).
// `background` is the glyph's own FOREGROUND in either painted case (SPEC:
// "carrying `>` on the row's first line with `background` as its
// foreground"), read through colorToken so NO_COLOR/DECK_COLOR_DEPTH gate
// it exactly like every other coloured run in this file; canvasBackground
// re-opens the bar's own background after colorToken's inner reset, so the
// trailing space in each 2-column glyph run keeps the bar's colour rather
// than falling back to whatever this call's caller has open.
//
// background/accent and background/badge are the only pairs anywhere in
// this file that put `background` itself on the FOREGROUND side rather
// than the background side; internal/theme's TestGutterBarContrastFloor
// (task 011) holds both to the same 3:1 floor as every other chrome pair,
// over both a theme's authored hex and its 16-colour quantisation, for
// every built-in registry.go embeds -- no allowlist, no theme recoloured
// to clear it. One built-in is honestly thin there: parchment's authored
// `accent` and `badge` colours quantise to the very same §11.6 reference
// palette entry (nearest-by-Euclidean-distance puts both closest to the
// same grey slot), so under depth-16 rendering parchment's gutter bar
// paints an identical background whether the row is selected or only
// marked -- a real loss of the two states' colour distinction at that
// depth, recorded as a finding rather than fixed by recolouring the
// theme.
func (m Model) sidebarGutterBar(selected, marked bool) (string, string) {
	glyph1 := "  "
	if selected {
		glyph1 = "> "
	}
	glyph2 := "  "
	if marked {
		glyph2 = m.glyph("\u2713", "*") + " "
	}
	var barTok theme.Token
	switch {
	case selected:
		barTok = theme.Accent
	case marked:
		barTok = theme.Badge
	default:
		return glyph1, glyph2
	}
	return m.canvasBackground(barTok, m.colorToken(theme.Background, glyph1)),
		m.canvasBackground(barTok, m.colorToken(theme.Background, glyph2))
}

// statusTokenOrText is status's own colour token, or theme.Text for a status
// that has none.
func statusTokenOrText(status string) theme.Token {
	if t, ok := statusToken(status); ok {
		return t
	}
	return theme.Text
}

// sidebarBadgeParts is line 1's badge run after the name: the unseen marker,
// the status-source quality, the status word and the archived flag.
func (m Model) sidebarBadgeParts(session store.Session, statusTok theme.Token) []settingsRowSegment {
	var parts []settingsRowSegment
	if session.Unseen() {
		parts = append(parts, settingsRowSegment{Text: m.unseenMarker(), Tok: statusTok})
	}
	if quality := statusSourceQuality(session.StatusSource); quality != "" {
		parts = append(parts, settingsRowSegment{Text: quality, Tok: theme.Dimmed})
	}
	parts = append(parts, settingsRowSegment{Text: session.Status, Tok: statusTok})
	// SPEC requirement 27: archived_at is a FLAG, never a status -- the
	// ▣ glyph is rendered from that flag directly, never from any
	// notion of session.Status == "archived" (there is no such status;
	// the six SPEC-enumerated ones are untouched by this task, see
	// attention.go). An archived row keeps whatever status word it
	// already had above, so this is an ADDITIONAL badge, not a
	// replacement.
	if session.ArchivedAt != 0 {
		parts = append(parts, settingsRowSegment{Text: m.glyph("\u25a3", "[archived]"), Tok: theme.Archived})
	}
	return parts
}

// sidebarRowLines is one session's two-line row: its status glyph, the
// pin marker on a pinned row (R160), name, its unseen glyph and
// status/quality badges on the first line (SPEC §11.3, task 012 — no reason text), and its bare creation age plus its
// permission-profile badge, in that order, on the second (R120: the age
// carries no `created ` label and the profile badge trails it as the
// line's last segment, with env↻/launch↻ still ahead of the age). It
// intentionally omits the row's cwd and
// agent kind that the pre-chrome list used to print: at the sidebar's
// default 35-column width (33 content columns) there is no room for both a
// name and a full path on one line, and a wrapped second cwd line would
// halve how many sessions fit on screen. Both remain one keystroke away in
// the `i` detail dialog; a fuller compact row (matching SPEC §11's
// illustrated `● api-refactor claude live waiting 2m`) is Phase 2b-1's
// attention-sort/grouping work (tasks 023/024), which already has to touch
// this row's shape for the status glyph and workspace headers.
//
// The unseen glyph and quality badge are only added to the first line's
// badge run when each actually has something to say, rather than reserving
// a fixed-width placeholder column for each, and the profile badge moves to
// the second line entirely: features/status_probe.feature and
// features/concurrency.feature both require a session's real name plus its
// quality word ("live"/"sampled") or status word on the very same rendered
// line (clientRowContainsWithinReconcile, features/status_probe_test.go),
// and a realistic name (10-22 columns seen across features/*.feature) plus
// a profile badge plus a quality badge plus a status word does not fit
// inside 33 columns; nothing tested requires the profile badge on that same
// line, so it is the one dropped rather than risk ellipsis-truncating a
// word an assertion depends on.
func (m Model) sidebarRowLines(index int, session store.Session, stripe bool) ([]string, []string, theme.Token) {
	selected := m.selected == rowCursor(index)
	marked := m.marked[session.ID]
	// R119: the gutter is the row's own reserved leftmost columns, composed
	// OUTSIDE the text handed to padTrunc -- sidebarContentLine's job, never
	// this function's -- so a long name's truncation can never synthesise a
	// reset inside it and the gutter's own width never eats into the text's
	// content budget (SPEC §11.3: "The marker text lives in its own
	// columns, outside the row's text run"). Line 1 carries the selection
	// arrow, line 2 the mark glyph; sidebarGutterBar below paints both
	// lines of the same bar in one colour -- `accent` when selected,
	// `badge` when marked but not selected, unpainted otherwise -- per
	// SPEC §11.3: "a row that is both selected and marked shows both cues
	// at once without either competing for a cell", selection winning the
	// bar's own colour.
	gutter1, gutter2 := m.sidebarGutterBar(selected, marked)
	// Task 084 (steer 006 item 2): the alternating background stripe uses
	// theme.Surface for every row in this session's block (both lines
	// share the one phase the caller computed). Task 321 (R58b) moved the
	// actual painting of this background out of this function entirely --
	// it used to be opened here per line via settingsRenderRow's own bg/
	// idleBg and closed the moment that line's text ended, which is
	// exactly why the highlight used to stop short of the panel's full
	// width. sidebarRowBackground below now just answers WHICH token (if
	// any) this row wants; sidebarContentLine is the one that opens it,
	// spanning the leading pad column, the text, ITS pad-fill, and the
	// trailing pad column, and closes it once at the very end.
	bg := m.sidebarRowBackground(selected, stripe)
	// SPEC requirement 35's `dimmed` covers a starting row (task 021): it
	// carries no signal yet beyond its own liveness, so everything but the
	// status word itself -- coloured in its own starting token below, which
	// must keep reading as "starting" rather than fade to grey -- is dimmed
	// so the eye is not drawn to it the way a row with real news is.
	nameTok := theme.Title
	if session.Status == "starting" {
		nameTok = theme.Dimmed
	}
	// Every run of text on this row is composed as a settingsRowSegment
	// (the same generic label/value/selection-background helper task 019
	// built for the settings takeover, reused here rather than duplicated)
	// so a selected row's `selection` BACKGROUND (SPEC requirement 42) can
	// be opened once and stay live under every foreground-coloured segment
	// -- composing self-resetting m.colorToken calls into one string here,
	// the way this row used to, would have the FIRST inner segment's own
	// trailing \x1b[0m clear that background again immediately (the
	// gotcha theme_color.go's foregroundSGR/backgroundSGR doc already
	// warns about).
	// R160/task 006: a pinned row's `✦` marker (ASCII `*` under
	// DECK_ASCII/[ui] ascii) sits immediately before the name, drawn in
	// `accent`, its own settingsRowSegment ahead of the name's -- so it
	// rides the same padTrunc budget as everything else on this line
	// (SPEC: "The name truncation budget accounts for the marker") without
	// any separate width bookkeeping here, and an unpinned row appends
	// nothing at all, reserving no column (SPEC: "An unpinned row
	// reserves no column").
	//
	// SPEC §11's fixed line-1 order is gutter, status glyph, pin marker,
	// name: the status glyph (sidebarStatusGlyph, one column, in the
	// status's own token) always leads the row text, so the shape of the
	// list is readable before any text is, and the marker slots between
	// it and the name.
	statusTok := statusTokenOrText(session.Status)
	segs := make([]settingsRowSegment, 0, 4)
	segs = append(segs, settingsRowSegment{Text: m.sidebarRowGlyph(session) + " ", Tok: statusTok})
	if session.PinnedAt != 0 {
		segs = append(segs, settingsRowSegment{Text: m.glyph("\u2726", "*") + " ", Tok: theme.Accent})
	}
	if seg, ok := m.bookmarkRowSegment(session.ID); ok {
		segs = append(segs, seg)
	}
	segs = append(segs, settingsRowSegment{Text: session.Name + " ", Tok: nameTok})
	parts := m.sidebarBadgeParts(session, statusTok)
	// R119: the `\u2713 marked` text badge used to be appended to line 1's
	// badge run here (task 112) -- the last segment there, and therefore
	// the first thing padTrunc dropped on a narrow sidebar, which lost the
	// mark cue exactly when it mattered most. SPEC §11.3 moves the mark
	// cue into the gutter's own second line instead (task 009 gives it the
	// glyph and colour); this line 1 badge run carries it no longer.
	for i, p := range parts {
		if i > 0 {
			segs = append(segs, settingsRowSegment{Text: " ", Tok: theme.Text})
		}
		segs = append(segs, p)
	}
	line1 := m.settingsRenderRowOpen(segs)

	line2 := m.settingsRenderRowOpen(m.sidebarRowLine2Segments(session))
	return []string{line1, line2}, []string{gutter1, gutter2}, bg
}

// sidebarRowLine2Segments composes a session row's second line (dirty
// badges, age, then the non-safe permission badge) as the segments
// sidebarRowLines renders.
func (m Model) sidebarRowLine2Segments(session store.Session) []settingsRowSegment {
	// Both the default (steer 006) and the starting-row override (SPEC
	// requirement 35 / task 021) resolve to theme.Dimmed now, so there is
	// nothing left for a starting row to override on line 2 -- unlike
	// nameTok above, where Title vs. Dimmed still differ.
	line2Tok := theme.Dimmed
	var line2Segs []settingsRowSegment
	// SPEC §6.1/§6.3, task 021: env_dirty means a session-env edit has been
	// persisted and mirrored into tmux's own environment table for future
	// panes, but has NOT yet reached the pane's already-running process --
	// only an explicit restart (task 022's `R`) applies it and clears the
	// badge. Kept ahead of the age (R120: the age itself is now bare, no
	// `created ` label, and the permission badge moves past it to the
	// line's very end instead).
	if session.EnvDirty {
		line2Segs = append(line2Segs, settingsRowSegment{Text: m.glyph("env\u21bb", "env*"), Tok: theme.BadgeWarn}, settingsRowSegment{Text: " ", Tok: theme.Text})
	}
	// SPEC §6.2/R108, task 025: launch_dirty means a pending edit to one of
	// the four launch inputs (pre_launch, post_destroy, launch_args,
	// login_shell) has been persisted but not yet applied -- only `R`
	// applies it and clears the badge. Shown beside env↻ (both may be set
	// at once, per §6.2 step 2) so neither is lost to width.
	if session.LaunchDirty {
		line2Segs = append(line2Segs, settingsRowSegment{Text: m.glyph("launch\u21bb", "launch*"), Tok: theme.BadgeWarn}, settingsRowSegment{Text: " ", Tok: theme.Text})
	}
	// R120 (PRD GH #26): the age renders bare -- no `created ` label -- and
	// the permission-profile badge moves here, to the line's LAST segment,
	// after the age, instead of leading the line the way it used to.
	line2Segs = append(line2Segs, settingsRowSegment{Text: m.relativeTime(session.CreatedAt), Tok: line2Tok})
	// R220: a kind that declares Caps.RowBadge (copilot) names itself between
	// the age and the permission badge; every other kind declares none and
	// its row is untouched.
	if adapter, found := m.registry().Lookup(session.Agent); found {
		if word := adapter.Capabilities().RowBadge; word != "" {
			line2Segs = append(line2Segs, settingsRowSegment{Text: " ", Tok: theme.Text}, settingsRowSegment{Text: word, Tok: theme.Badge})
		}
	}
	// SPEC.md:1339: line 2 carries "the permission badge for non-`safe`
	// last" -- a `safe` profile renders no badge here at all. This is the
	// sidebar row only; profileBadgeSegment/profileBadge's other callers
	// (the `i` detail dialog and its kin) keep rendering `safe` as they
	// always have, so the skip lives here rather than inside
	// profileBadgeSegment itself.
	if text, tok, ok := m.profileBadgeSegment(session); ok && session.PermissionProfile != "safe" {
		line2Segs = append(line2Segs, settingsRowSegment{Text: " ", Tok: theme.Text}, settingsRowSegment{Text: text, Tok: tok})
	}
	return line2Segs
}

// sidebarRowGlyph is a row's line-1 status glyph: sidebarStatusGlyph, except
// that a `running` row the store marks unverified (R315: no event for
// 3 x stale_after and three consecutive probe misses) carries the decorated
// `◔` (ASCII `-`) in the running glyph's one column. The decoration is the
// only change: the status word, its token, the sort position and the stored
// status are those of an ordinary running row.
func (m Model) sidebarRowGlyph(session store.Session) string {
	now := time.Now()
	if m.settings.Clock != nil {
		now = m.settings.Clock.Now()
	}
	if session.Unverified(now, m.settings.StaleAfter) {
		return m.glyph("\u25d4", "-")
	}
	return m.sidebarStatusGlyph(session.Status)
}

// sidebarStatusGlyph is SPEC §11's one-column status glyph for a row's
// line 1: `●` waiting, `◐` running, `○` idle, `◌` starting, `■` stopped,
// `✗` error (none East-Asian-Wide). Under DECK_ASCII/[ui] ascii the
// fallback is one pure-ASCII column each -- `?` waiting, `~` running,
// `o` idle, `.` starting, `#` stopped, `x` error -- chosen to collide with
// no other sidebar cue (`>` the selection gutter, `*` the pin and mark
// markers, `!` the unseen marker). archived_at is a flag, not a status
// (SPEC requirement 27), so an archived row keeps its status glyph here
// and carries `▣` as its own badge. An unknown status renders the idle
// shape rather than widening the column.
func (m Model) sidebarStatusGlyph(status string) string {
	switch status {
	case "waiting":
		return m.glyph("\u25cf", "?")
	case "running":
		return m.glyph("\u25d0", "~")
	case "starting":
		return m.glyph("\u25cc", ".")
	case "stopped":
		return m.glyph("\u25a0", "#")
	case "error":
		return m.glyph("\u2717", "x")
	default:
		return m.glyph("\u25cb", "o")
	}
}

// sidebarRowBackground (task 321/R58b) answers which background token, if
// any, a session row's two lines should be highlighted with: the focus-
// aware selection/selection_idle token (SPEC requirement 42) when this row
// is selected -- that always wins -- otherwise the alternating surface
// stripe (task 084/steer 006 item 2) when this row's block is the odd
// phase, otherwise none at all (theme.Token("")). sidebarContentLine is the
// only caller that actually paints it.
func (m Model) sidebarRowBackground(selected, stripe bool) theme.Token {
	if selected {
		return m.sidebarSelectionToken()
	}
	if stripe {
		return theme.Surface
	}
	return theme.Token("")
}

// previewTitle is the preview panel's border title. Outside interactive
// mode it intentionally never embeds the selected session's name: every
// helper across this package and features/ that locates "a session's row"
// does so by finding the first screen line containing that name, and the
// preview's top border shares a screen line with the sidebar's own top
// border (row 0) -- embedding the name there would make it the *first*
// match for the selected session, ahead of its real row, and silently
// break every such lookup.
//
// While m.interactive is true this changes (SPEC requirement 44/task 063):
// the name IS embedded, naming which session's window now owns the
// preview panel, because focus has moved off the sidebar and NO_COLOR
// drops deck to monochrome -- a colour-only focus cue (border_focus vs.
// border) would pass a golden-frame diff whether or not focus actually
// moved, so the label must be legible as plain screen text too. The
// row-lookup collision above is accepted deliberately, scoped to this one
// mode: outside it (the only time list-mode row lookups/clicks run) the
// name is still never in the title, so nothing that locates a row by name
// in list mode is affected.
//
// R138/SPEC §11.6: the name comes from interactiveTargetSession first --
// resolved off m.interactiveWindowTarget, the claim made at entry, which
// survives a fold of the target's own group even though that fold
// deliberately re-targets the CURSOR onto the group's header
// (setGroupCollapsed's own doc) -- falling back to the cursor-based
// selectedSession only when no window target was claimed at all (a
// fixture that sets m.interactive directly without going through
// enterInteractiveBody; every real entry sets interactiveWindowTarget).
//
// PRD Part II requirement 46 also lands here: interactive mode fits the
// window to the panel's own content box (enterInteractive), so
// contentWidth/Height and the real pane size are always equal -- stating
// that in cropPreviewBottomLeft's own "WxH of realWxrealH" form would
// degenerate to the misleading "45x22 of 45x22" (a crop statement about a
// pane that was never cropped). The title states it instead, in a form
// that cannot be mistaken for a crop: "WxH fitted", no "of", no second
// pair of dimensions, since fitted the two are the same number by
// construction. This is a border-title addition, not a body line, so it
// never steals a row from the live grid the way a crop's geometry line
// steals one from previewBodyLines' content budget.
func (m Model) previewTitle() string {
	if m.interactive {
		name := ""
		if session, ok := m.interactiveTargetSession(); ok {
			name = session.Name + " "
		} else if session, ok := m.selectedSession(); ok {
			name = session.Name + " "
		}
		width, height := m.previewContentSize()
		geom := fmt.Sprintf("%dx%d fitted", width, height)
		return " " + name + "interactive " + geom + " " + m.glyph("—", "-") + " Ctrl+Q to leave "
	}
	return ""
}

// previewBodyLines is the preview panel's content: the real cropped pane
// capture (task 018, SPEC requirement 23) when the selected session has a
// live capture on file, otherwise a placeholder naming exactly which
// no-live-pane state applies (task 020, SPEC requirement 26) -- an `error`
// row's stored crash tail, or a one-line placeholder for `stopped`,
// `archived` and a `starting` row with no pane yet. Stale bytes are never
// presented as live: the placeholder branch is only reached when the most
// recent capture for this exact session id found no live pane (or none has
// been attempted yet). It always returns exactly contentHeight lines, each
// exactly contentWidth runes, so callers no longer need their own fitLines
// pass for the preview panel.
//
// The second return is that same slice's own per-row provenance. The
// no-session sentence and previewPlaceholderLines' copy (blank fitLines pad
// included) are entirely deck's own composed text (deckOwnedPreviewLines).
// The live-capture branch (cropPreviewBottomLeft, task 001/B1) and the live
// interactive grid branch (interactiveBodyLines, task 002/B1) are each the
// one kind of branch that is NOT entirely one owner: both return their own
// per-row mix -- cropPreviewBottomLeft's own geometry line and vertical
// blank-fill rows, or interactiveBodyLines' own not-repainted notice and
// any pad row it adds, are deck-owned, while every row built from the
// pane's own captured bytes or the live grid's own rendered content stays
// foreign -- and this function passes each mix through unchanged.
// previewContentLine/fullBoxPreviewContentLine are the only callers that
// act on the provenance, and only to decide how to paint, never to alter
// what these lines actually say.
//
// The third return is the interactive scroll offset actually used to
// render this body (R133 part 1's healed, clamped value) when m.interactive
// is true, 0 otherwise -- callers that go on to render the interactive
// footer's own scrolled-back cue (R133 part 2, interactiveFooterLine) need
// this exact value threaded back to them, since the heal this function's
// interactiveBodyLines call performs lands on a value-receiver copy of m
// that is discarded the moment this call returns.
func (m Model) previewBodyLines(contentWidth, contentHeight int) ([]string, []previewLineOwner, int) {
	if m.interactive && m.interactiveGrid != nil {
		lines, owners := m.interactiveBodyLines(contentWidth, contentHeight)
		return lines, owners, m.interactiveScrollOffset()
	}
	lines, owners := m.previewBodyLinesBeforeRefusal(contentWidth, contentHeight)
	// R143/GH #38 (task 007): an active entry refusal for the CURRENTLY
	// selected session draws its banner over whatever the background
	// branch above already built -- the passive capture, a placeholder or
	// the no-session sentence -- rather than replacing it outright, so the
	// passive capture stays visible around the banner (SPEC §11.9).
	if r, ok := m.activeEntryRefusalForSelection(); ok {
		lines, owners = m.overlayEntryRefusalBanner(lines, owners, contentWidth, r)
	}
	return lines, owners, 0
}

// previewBodyLinesBeforeRefusal is previewBodyLines' own background
// branch (task 007 factored this out of previewBodyLines verbatim, this
// task's ONLY change to it): the real cropped pane capture when the
// selected session has a live capture on file, otherwise a placeholder
// naming exactly which no-live-pane state applies. See previewBodyLines'
// own doc comment for the full rationale; unchanged by this split.
func (m Model) previewBodyLinesBeforeRefusal(contentWidth, contentHeight int) ([]string, []previewLineOwner) {
	if !m.hasSelectedSession() {
		lines := fitLines(wrapText("Select or create a session to preview it here.", contentWidth), contentHeight)
		return lines, deckOwnedPreviewLines(len(lines))
	}
	session, _ := m.selectedSession()
	if m.previewLive && m.previewSessionID == session.ID {
		lines, owners := m.cropPreviewBottomLeft(m.previewBytes, contentWidth, contentHeight, m.previewPaneWidth, m.previewPaneHeight)
		return lines, owners
	}
	lines := fitLines(m.previewPlaceholderLines(session, contentWidth, contentHeight), contentHeight)
	return lines, deckOwnedPreviewLines(len(lines))
}

// previewPlaceholderLines names, rather than papers over, why the preview
// has nothing live to show for the selected session (task 020, SPEC
// requirement 26). `error` gets the durable crash tail headed by copy
// stating it is the last output before the exit and is not live; the other
// three named states get a single line naming the state and nothing else
// that could be mistaken for live pane content. Any other status reaching
// here (e.g. a row not yet captured on the very first tick after
// selection) keeps the original CWD-plus-notice copy.
func (m Model) previewPlaceholderLines(session store.Session, contentWidth, contentHeight int) []string {
	switch session.Status {
	case "error":
		return m.crashTailPreviewLines(session.CrashTail, contentWidth, contentHeight)
	case "stopped":
		return wrapText("Session is stopped. No live preview to show.", contentWidth)
	case "archived":
		return wrapText("Session is archived. No live preview to show.", contentWidth)
	case "starting":
		return wrapText("Session is starting; no pane yet.", contentWidth)
	default:
		var lines []string
		lines = append(lines, wrapText(session.CWD, contentWidth)...)
		lines = append(lines, "")
		lines = append(lines, wrapText("No live preview captured for this row yet.", contentWidth)...)
		return lines
	}
}

// crashTailPreviewLines renders an `error` row's durable §7 crash tail into
// the preview panel (task 020, SPEC requirement 26), headed by copy that
// states plainly it is the last output before the process exited and is
// not live -- never letting a stale capture be mistaken for a live pane.
// The tail is anchored bottom, mirroring requirement 23's own bottom-left
// crop anchoring: when the stored tail has more lines than the panel has
// room for, the newest (last) lines win.
func (m Model) crashTailPreviewLines(tail string, contentWidth, contentHeight int) []string {
	header := wrapText(m.glyph("Last output before exit \u2014 not live:", "Last output before exit - not live:"), contentWidth)
	if tail == "" {
		return append(header, wrapText("No crash output was captured.", contentWidth)...)
	}
	var body []string
	for _, raw := range strings.Split(strings.Trim(tail, "\n"), "\n") {
		body = append(body, wrapText(raw, contentWidth)...)
	}
	budget := contentHeight - len(header)
	if budget < 0 {
		budget = 0
	}
	if len(body) > budget {
		body = body[len(body)-budget:]
	}
	return append(header, body...)
}

// selectedRowReason returns the reason text belonging to whichever row is
// currently selected (SPEC §11.3, task 012): the row itself only ever shows
// the bare status word now, so the one piece of "why" a user is actually
// looking at gets a stable home on the footer's left, clearly separated from
// the key legend, rather than jittering every row's width as sessions move
// between statuses. It returns "" when the selected session has no reason to
// show (e.g. running, or a starting shell whose only signal is its own
// liveness).
//
// The two derived reasons come first, because they say more than the
// stored one does: a stopped row's `resumable` names the way out, and an
// unsignalled agent's `awaiting signal` explains a status that otherwise
// looks stuck. Otherwise the row's own stored StatusReason is the reason
// (task 013) — that is where §7's prose verdicts live, including the long
// ones like `pane failed after the stale frame`, and the footer was always
// meant to be where the selected row's "why" is legible without opening
// the `i` detail.
func (m Model) selectedRowReason() string {
	if !m.hasSelectedSession() {
		return ""
	}
	session, _ := m.selectedSession()
	return m.withStaleHookBinding(session, m.baseRowReason(session))
}

// baseRowReason is selectedRowReason's status-derived reason, before the
// stale-hook-binding hint (R204c) is added.
func (m Model) baseRowReason(session store.Session) string {
	switch {
	case session.Status == "stopped":
		return session.Status + m.glyph(" · resumable", " - resumable")
	case session.Status == "starting" && session.Agent != "shell":
		return "starting" + m.glyph(" · awaiting signal", " - awaiting signal")
	case session.StatusReason != "":
		return session.Status + m.glyph(" · ", " - ") + session.StatusReason
	default:
		return ""
	}
}

// headerCursorFooterCue is task 015/D.4's LIST-mode half of the PRD's
// "Footer and `?` help must say what the cursor can do in each position"
// (PRD phase4c, R137). While the cursor rests on a group header there is
// no selected session at all, so selectedRowReason() above is empty by
// construction and §11.3's status-reason slot on the footer's left is
// free -- and that is exactly the position whose keys are otherwise
// invisible: every session-scoped key (task 013's shared guard), `i`
// among them, is inert on a header, so the detail dialog's own footer
// line cannot even be reached from here. This names the three keys that
// DO act here, and attributes them to the header the cursor rests on
// rather than to a selected row (`c`'s old, now-false description).
//
// It is a contextual cue in the reason slot, in the same shape as
// interactiveScrollCue is for interactive mode -- deliberately NOT a new
// footerLegend entry: SPEC §11.3's fixed set is closed against SPEC.md's
// own prose in both directions (footer_bindings_parity_test.go's
// TestFooterLegendGlyphSetIsClosedAgainstSpec) and SPEC.md is read-only
// to this phase, so adding `c`/`←`/`→` glyphs there would fail that guard
// against a spec this job may not amend. See footerLegend's own doc and
// TestFooterLegendStaysClosedAgainstSpecForHeaderCursorKeys.
//
// Both fold directions are named unconditionally, whichever way the group
// is currently folded: `c` toggles, `←` folds and `→` unfolds (task 014),
// and a cue that hid the inapplicable one would advertise a different set
// of keys on every press of the very keys it describes. footerLineContent
// shares the line the same way it shares it with a long §7 reason -- the
// legend keeps its half and whole trailing entries drop -- so this cue
// can never push the footer into a second physical line.
func (m Model) headerCursorFooterCue() string {
	if _, ok := m.selected.GroupID(); !ok {
		return ""
	}
	sep := m.glyph(" · ", " - ")
	return "group header" + sep + m.glyph(
		"c folds/unfolds it · ← folds · → unfolds",
		"c folds/unfolds it - left folds - right unfolds",
	)
}

// profileBadge renders the bracketed permission-profile badge shown next to
// an agent row in the session list. Shell sessions have no notion of a
// permission profile at all (SPEC §5/§8): agentCapabilities reports
// them as not applicable, so they render no badge rather than a meaningless
// cosmetic "safe".
//
// This function itself always returns a `safe` segment when applicable --
// SPEC.md:1339 only withholds the *sidebar row's* badge for `safe`, and
// that skip lives in the row's own caller (sidebarRowLines) so every other
// caller (the `i` detail dialog and its kin) is unaffected.
func (m Model) profileBadgeSegment(session store.Session) (text string, tok theme.Token, ok bool) {
	if _, applicable := m.agentCapabilities(session.Agent); !applicable {
		return "", "", false
	}
	// SPEC's builtin themes comment badge_warn as "non-safe permission
	// profiles, yolo" (task 021): `safe` is merely informational (`badge`),
	// every other profile -- plan, edits, yolo -- is the thing worth a
	// warning colour.
	tok = theme.Badge
	if session.PermissionProfile != "safe" {
		tok = theme.BadgeWarn
	}
	return "[" + session.PermissionProfile + "]", tok, true
}

// profileBadge self-colours profileBadgeSegment's text for a caller that
// just wants a ready-to-print badge; sidebarRowLines instead composes the
// segment directly so a selected row's `selection` background stays live
// underneath it (see settingsRenderRow's own doc on why a self-resetting
// colorToken call must never be nested inside one).
func (m Model) profileBadge(session store.Session) string {
	text, tok, ok := m.profileBadgeSegment(session)
	if !ok {
		return ""
	}
	return m.colorToken(tok, text)
}

// statusSourceQuality describes only the quality of an agent verdict. Hook
// events are live and pane probes are sampled; user and tmux transitions make
// no claim about what an agent is doing and therefore receive no badge.
func statusSourceQuality(source string) string {
	switch source {
	case "hook":
		return "live"
	case "probe", "movement":
		return "sampled"
	default:
		return ""
	}
}

// updateProfileSwitch handles keys while the `P` permission-profile switch
// dialog is open (task 020). It only ever cycles a locally-held candidate
// value and, on confirmation, persists it through m.profileSwitch; it never
// issues any argv to the selected session's pane, live or otherwise.
func (m Model) updateProfileSwitch(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	session, _ := m.selectedSession()
	options := m.createProfileOptionsFor(session.Agent, m.settings.AllowYolo)
	cycle := func(delta int) {
		m.profileSwitchValue = cycleOption(options, m.profileSwitchValue, delta)
	}
	if cmd, handled := applyDialogContract(msg, dialogContract{
		Fields: dialogFields{Cycle: cycle},
		Cancel: func() {
			m.profileSwitching = false
			m.profileSwitchNote = ""
		},
		Submit: func() tea.Cmd {
			if m.profileSwitch == nil {
				m.profileSwitchNote = "changing the permission profile is unavailable"
				return nil
			}
			sessionID, profile := session.ID, m.profileSwitchValue
			return func() tea.Msg {
				updated, err := m.profileSwitch(context.Background(), sessionID, profile)
				return profileSwitched{session: updated, err: err}
			}
		},
	}); handled {
		return m, cmd
	}
	return m, nil
}

// cycleConfirmFooterKeyTokens is the footer-legend vocabulary shared by
// every single-field left/right-cycle dialog this task themes --
// profileSwitchView, pinView and restartChoiceView all render the exact
// same submit line ("Left/Right cycles · Enter confirms · Esc cancels"),
// so one map, mirroring archiveConfirmFooterKeyTokens/
// deleteConfirmFooterKeyTokens' shape, covers all three rather than three
// byte-identical copies.
var cycleConfirmFooterKeyTokens = map[string]bool{
	"Left/Right": true,
	"Enter":      true,
	"Esc":        true,
}

// profileSwitchBody builds profileSwitchView's text before framedDialog's
// box-width padTrunc gets anywhere near it, the same split
// deleteConfirmBody/deleteConfirmView draws: a plain function a test (or
// styledProfileSwitchBody's own equivalence check) can call directly,
// separate from the coloured styledProfileSwitchBody below and from
// framedDialog's own terminal-width clamp.
func (m Model) profileSwitchBody() string {
	session, _ := m.selectedSession()
	options := m.createProfileOptionsFor(session.Agent, m.settings.AllowYolo)
	var b strings.Builder
	fmt.Fprintf(&b, "Change permission profile for %s\n\n", session.Name)
	fmt.Fprintf(&b, "%s\n", m.detailField("Current:   ", session.PermissionProfile))
	fmt.Fprintf(&b, "%s\n", m.detailField("New:       ", fmt.Sprintf("%s (left/right cycles: %s)", m.profileSwitchValue, strings.Join(options, ", "))))
	b.WriteString("\nThis applies on the session's next launch/restart; it does not change a\nrunning pane's mode.\n")
	b.WriteString("\nLeft/Right cycles · Enter confirms · Esc cancels\n")
	if m.profileSwitchNote != "" {
		fmt.Fprintf(&b, "\n%s\n", m.profileSwitchNote)
	}
	return b.String()
}

// styledProfileSwitchBody re-derives profileSwitchBody's exact structure --
// same title/fields/prose/footer/note order -- but colours each finished
// PHYSICAL line rather than the logical one, exactly like
// styledArchiveConfirmBody/styledDeleteConfirmBody: every string is
// wrapped via m.wrapDialogLines FIRST, so a colour token can never
// straddle a word-wrap boundary wrapDialogLines has not drawn yet. Token
// mapping is SPEC.md:1355: the title in `title`, the explanatory
// restart-to-apply sentence in `dimmed`, the footer legend's keys in
// `key` and the rest in `hint`, a failed-submit note in `error`, and --
// this task's own addition -- the "New:" row (the only field this dialog
// ever lets left/right cycle) carrying the same `selection` treatment a
// selected list row does (renderCreateRowSegments, reused verbatim: task
// 020, like task 017's env editor, has one row that is always "focused"
// since there is no Tab between fields here). The "Current:" row is not a
// cycle target, so it renders through the ordinary unfocused branch of
// the same helper -- label in `hint`, value in `text`, matching
// detailField's own pre-existing split so the two rows read consistently.
func (m Model) styledProfileSwitchBody() string {
	session, _ := m.selectedSession()
	options := m.createProfileOptionsFor(session.Agent, m.settings.AllowYolo)
	d := m.newCycleDialogBody()
	d.whole(theme.Title, fmt.Sprintf("Change permission profile for %s", session.Name))
	d.blank()
	d.field("Current:   ", session.PermissionProfile, false)
	d.field("New:       ", fmt.Sprintf("%s (left/right cycles: %s)", m.profileSwitchValue, strings.Join(options, ", ")), true)
	d.blank()
	d.whole(theme.Dimmed, "This applies on the session's next launch/restart; it does not change a\nrunning pane's mode.")
	d.blank()
	d.footer("Left/Right cycles · Enter confirms · Esc cancels")
	if m.profileSwitchNote != "" {
		d.blank()
		d.whole(theme.Error, m.profileSwitchNote)
	}
	return d.String()
}

// profileSwitchView renders the `P` permission-profile switch dialog. It
// states plainly that the change only applies on the session's next
// launch/restart; it never claims the live pane's mode changed (SPEC §5).
// Task 020: the body is now styledProfileSwitchBody, never
// profileSwitchBody itself, the same split styledArchiveConfirmBody/
// styledDeleteConfirmBody already draw for their own dialogs.
func (m Model) profileSwitchView() string {
	return m.framedDialog(m.styledProfileSwitchBody())
}

// resumeModeOptions lists the SPEC §8/§9.3 resume_state choices the `p`
// dialog cycles through: auto (resume the session's own last-known
// conversation), pinned (always resume the session's own current
// conversation id, sticky across a deck restart), and fresh-once (start a
// brand-new conversation exactly once, then revert to auto).
var resumeModeOptions = []string{"auto", "pinned", "fresh-once"}

// resumeModeLabel is the UI's name for a stored resume_state value. The
// stored value keeps its historical name "pinned", but SPEC §9.1 says the
// UI calls that mode a *lock* and never a pin ("pin" in the UI means only
// §11's sidebar pin), so every place the chooser shows a mode -- Current:,
// New:, the cycle list, the explanatory sentence -- goes through this one
// mapping. The value cycled, submitted and persisted stays "pinned".
func resumeModeLabel(state string) string {
	if state == "pinned" {
		return "locked"
	}
	return state
}

// resumeModeOptionLabels is resumeModeOptions as the chooser displays them.
func resumeModeOptionLabels() []string {
	out := make([]string, len(resumeModeOptions))
	for i, o := range resumeModeOptions {
		out[i] = resumeModeLabel(o)
	}
	return out
}

// resumeModeExplanation is the chooser's explanatory sentence, shared by the
// plain and styled bodies so the two can never disagree.
const resumeModeExplanation = "locked always resumes this session's own current conversation id, sticky\nacross a deck restart. fresh-once starts a brand-new conversation exactly\nonce, then reverts to auto. Neither changes a running pane."

// updatePinDialog handles keys while the `p` pin/start-fresh dialog is open
// (task 021). It only ever cycles a locally-held candidate resume_state
// and, on confirmation, persists it through m.resumeMode; it never issues
// any argv to the selected session's pane, live or otherwise, and takes
// effect only on the session's next resume.
func (m Model) updatePinDialog(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	session, _ := m.selectedSession()
	cmd, handled := applyDialogContract(msg, dialogContract{
		Fields: dialogFields{Cycle: func(delta int) {
			m.pinValue = cycleOption(resumeModeOptions, m.pinValue, delta)
		}},
		Cancel: func() {
			m.pinning = false
			m.pinNote = ""
		},
		Submit: func() tea.Cmd {
			if m.resumeMode == nil {
				m.pinNote = "changing the resume mode is unavailable"
				return nil
			}
			sessionID, mode := session.ID, m.pinValue
			return func() tea.Msg {
				updated, err := m.resumeMode(context.Background(), sessionID, mode)
				return resumeModeChanged{session: updated, err: err}
			}
		},
	})
	if handled {
		return m, cmd
	}
	return m, nil
}

// pinBody builds pinView's text before framedDialog's box-width padTrunc
// gets anywhere near it, the same plain/styled split profileSwitchBody
// draws one section up.
func (m Model) pinBody() string {
	session, _ := m.selectedSession()
	state := session.ResumeState
	if state == "" {
		state = "auto"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Change resume mode for %s\n\n", session.Name)
	fmt.Fprintf(&b, "%s\n", m.detailField("Current:   ", resumeModeLabel(state)))
	fmt.Fprintf(&b, "%s\n", m.detailField("New:       ", fmt.Sprintf("%s (left/right cycles: %s)", resumeModeLabel(m.pinValue), strings.Join(resumeModeOptionLabels(), ", "))))
	b.WriteString("\n" + resumeModeExplanation + "\n")
	b.WriteString("\nLeft/Right cycles · Enter confirms · Esc cancels\n")
	if m.pinNote != "" {
		fmt.Fprintf(&b, "\n%s\n", m.pinNote)
	}
	return b.String()
}

// cycleDialogBody accumulates the coloured, wrapped lines of the three
// left/right-cycles confirm dialogs (resume mode, permission profile,
// restart/inject): a title, labelled fields, dimmed explanation and the
// shared footer legend.
type cycleDialogBody struct {
	m    Model
	wrap func(string) []string
	out  []string
}

func (m Model) newCycleDialogBody() *cycleDialogBody {
	return &cycleDialogBody{m: m, wrap: m.wrapDialogLines}
}

func (d *cycleDialogBody) blank() { d.out = append(d.out, "") }

func (d *cycleDialogBody) String() string { return strings.Join(d.out, "\n") }

// whole colours every wrapped line of line in one token.
func (d *cycleDialogBody) whole(tok theme.Token, line string) {
	for _, l := range d.wrap(line) {
		d.out = append(d.out, d.m.colorToken(tok, l))
	}
}

// field renders a "label value" row, the label in hint colour.
func (d *cycleDialogBody) field(label, value string, focused bool) {
	for _, l := range d.wrap(label + value) {
		var segs []settingsRowSegment
		rest := l
		if strings.HasPrefix(l, label) {
			segs = append(segs, settingsRowSegment{Text: label, Tok: theme.Hint})
			rest = strings.TrimPrefix(l, label)
		}
		if rest != "" {
			segs = append(segs, settingsRowSegment{Text: rest, Tok: theme.Text})
		}
		if len(segs) == 0 {
			segs = []settingsRowSegment{{Text: l, Tok: theme.Text}}
		}
		d.out = append(d.out, d.m.renderCreateRowSegments(focused, segs))
	}
}

// footer renders the key legend, key words in the key token and the rest in
// hint colour.
func (d *cycleDialogBody) footer(line string) {
	for _, l := range d.wrap(line) {
		fields := strings.Fields(l)
		for i, f := range fields {
			if cycleConfirmFooterKeyTokens[f] {
				fields[i] = d.m.colorToken(theme.Key, f)
			} else {
				fields[i] = d.m.colorToken(theme.Hint, f)
			}
		}
		d.out = append(d.out, strings.Join(fields, " "))
	}
}

// styledPinBody re-derives pinBody's exact structure -- see
// styledProfileSwitchBody's own doc comment one section up for the shape
// this mirrors line for line, including the same "New:" row selection
// treatment for the dialog's one cycle target and the "Current:" row's
// unfocused rendering. Token mapping is SPEC.md:1355: title in `title`,
// the pinned/fresh-once explanatory sentence in `dimmed`, footer keys in
// `key` over `hint` prose, a failed-submit note in `error`.
func (m Model) styledPinBody() string {
	session, _ := m.selectedSession()
	state := session.ResumeState
	if state == "" {
		state = "auto"
	}
	d := m.newCycleDialogBody()
	d.whole(theme.Title, fmt.Sprintf("Change resume mode for %s", session.Name))
	d.blank()
	d.field("Current:   ", resumeModeLabel(state), false)
	d.field("New:       ", fmt.Sprintf("%s (left/right cycles: %s)", resumeModeLabel(m.pinValue), strings.Join(resumeModeOptionLabels(), ", ")), true)
	d.blank()
	d.whole(theme.Dimmed, resumeModeExplanation)
	d.blank()
	d.footer("Left/Right cycles · Enter confirms · Esc cancels")
	if m.pinNote != "" {
		d.blank()
		d.whole(theme.Error, m.pinNote)
	}
	return d.String()
}

// pinView renders the `p` pin/start-fresh dialog. "pinned" always resumes
// the session's own current conversation id, sticky across a deck restart;
// "fresh-once" starts a brand-new conversation exactly once and then
// reverts to auto; neither ever touches a live pane. Task 020: the body is
// now styledPinBody, never pinBody itself.
func (m Model) pinView() string {
	return m.framedDialog(m.styledPinBody())
}

// restartChoiceOptions lists task 023's `R` choice for a shell session:
// restart (Restart's existing kill-and-relaunch-with-resume-argv, the
// pre-task-023 behaviour, kept as the default candidate so a bare R+Enter
// still restarts exactly as before) or inject (export the keys changed
// since env_dirty was last cleared directly into the live, already-
// running shell, never killing or relaunching its pane).
var restartChoiceOptions = []string{"restart", "inject"}

// updateRestartChoice handles keys while the `R` restart/inject-instead
// choice (task 023, shell sessions only) is open. It only ever cycles a
// locally-held candidate and, on confirmation, dispatches to whichever of
// m.restart/m.inject the candidate names; it never issues anything to the
// selected session's pane itself -- that happens inside the dispatched
// service call, exactly as a direct (non-shell) `R` already does.
func (m Model) updateRestartChoice(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	session, _ := m.selectedSession()
	cmd, handled := applyDialogContract(msg, dialogContract{
		Fields: dialogFields{Cycle: func(delta int) {
			m.restartChoiceValue = cycleOption(restartChoiceOptions, m.restartChoiceValue, delta)
		}},
		Cancel: func() {
			m.restartChoosing = false
			m.restartChoiceNote = ""
		},
		Submit: func() tea.Cmd {
			sessionID := session.ID
			if m.restartChoiceValue == "inject" {
				if m.inject == nil {
					m.restartChoiceNote = "injecting the environment is unavailable"
					return nil
				}
				return func() tea.Msg {
					updated, keys, err := m.inject(context.Background(), sessionID)
					return envInjected{session: updated, keys: keys, err: err}
				}
			}
			if m.restart == nil {
				m.restartChoiceNote = "restarting is unavailable"
				return nil
			}
			return func() tea.Msg {
				restarted, outcome, err := m.restart(context.Background(), sessionID)
				return sessionRestarted{session: restarted, outcome: outcome, err: err}
			}
		},
	})
	if handled {
		return m, cmd
	}
	return m, nil
}

// restartChoiceView renders task 023's `R` restart/inject-instead choice
// for a shell session. It states plainly what each option does and does
// NOT do, so the choice is never mistaken for identical outcomes: restart
// kills and relaunches the pane (losing the shell's own running state);
// inject exports the pending change into the SAME already-running shell
// process without ever killing it.
func (m Model) restartChoiceView() string {
	return m.framedDialog(m.styledRestartChoiceBody())
}

// restartChoiceBody builds restartChoiceView's text before framedDialog's
// box-width padTrunc gets anywhere near it, the same plain/styled split
// profileSwitchBody/pinBody draw above.
func (m Model) restartChoiceBody() string {
	session, _ := m.selectedSession()
	var b strings.Builder
	fmt.Fprintf(&b, "Restart or inject for %s\n\n", session.Name)
	fmt.Fprintf(&b, "%s\n", m.detailField("Choice:     ", fmt.Sprintf("%s (left/right cycles: %s)", m.restartChoiceValue, strings.Join(restartChoiceOptions, ", "))))
	b.WriteString("\nrestart kills this session's pane and relaunches it with the resume argv\n(same conversation id), losing whatever state the running shell had.\n")
	b.WriteString("inject exports the pending environment change into the SAME live shell\nprocess via export -- the pane is never killed or relaunched.\n")
	b.WriteString("\nLeft/Right cycles · Enter confirms · Esc cancels\n")
	if m.restartChoiceNote != "" {
		fmt.Fprintf(&b, "\n%s\n", m.restartChoiceNote)
	}
	return b.String()
}

// styledRestartChoiceBody re-derives restartChoiceBody's exact structure --
// see styledProfileSwitchBody's own doc comment for the shape this
// mirrors: title/field/prose/footer/note order, coloured per finished
// PHYSICAL line after m.wrapDialogLines. Unlike profileSwitchBody/pinBody
// this dialog has only one field row ("Choice:"), so it is always the
// focused/cycle target and always carries the `selection` treatment --
// there is no unfocused "Current:" counterpart here. Token mapping is
// SPEC.md:1355: title in `title`, both consequence-stating sentences
// (what restart does, what inject does) in `dimmed` -- neither is a
// warning about an irreversible loss the way archive's live-agent
// sentence is, just plain statements of two different, equally valid
// outcomes -- footer keys in `key` over `hint` prose, a failed-submit note
// in `error`.
func (m Model) styledRestartChoiceBody() string {
	session, _ := m.selectedSession()
	d := m.newCycleDialogBody()
	d.whole(theme.Title, fmt.Sprintf("Restart or inject for %s", session.Name))
	d.blank()
	d.field("Choice:     ", fmt.Sprintf("%s (left/right cycles: %s)", m.restartChoiceValue, strings.Join(restartChoiceOptions, ", ")), true)
	d.blank()
	d.whole(theme.Dimmed, "restart kills this session's pane and relaunches it with the resume argv\n(same conversation id), losing whatever state the running shell had.")
	d.whole(theme.Dimmed, "inject exports the pending environment change into the SAME live shell\nprocess via export -- the pane is never killed or relaunched.")
	d.blank()
	d.footer("Left/Right cycles · Enter confirms · Esc cancels")
	if m.restartChoiceNote != "" {
		d.blank()
		d.whole(theme.Error, m.restartChoiceNote)
	}
	return d.String()
}

// deletePurgeOptions lists task 110's non-default "purge conversation"
// choice inside the dd confirm dialog: "keep" (the default candidate,
// so a bare dd+Enter still deletes exactly as task 105 always has) or
// "purge" (additionally remove the agent's own declared transcript file,
// SPEC.md:684-691 -- never implicit, never offered anywhere else).
var deletePurgeOptions = []string{"keep", "purge"}

// updateDeleteConfirm handles keys while task 105's second-`d` confirm
// dialog is open. It has no navigable fields (nothing to cycle, nothing
// to tab between) -- only Esc (cancel, tombstones nothing) and Enter
// (submit: kill the live pane if any, then tombstone the row) -- so it
// defers to the shared §11.4 contract exactly like detailView/helpView's
// esc-only case does, just with a Submit as well. Task 112: a non-empty
// mark set at the moment this dialog opened routes to
// updateBulkDeleteConfirm instead -- the two never run at the same time
// (m.marked and the single-session deletePurge* trio are set by mutually
// exclusive branches of the second-`d` intercept above).
func (m Model) updateDeleteConfirm(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if len(m.marked) > 0 {
		return m.updateBulkDeleteConfirm(msg)
	}
	session, _ := m.selectedSession()
	cmd, handled := applyDialogContract(msg, dialogContract{
		Fields: dialogFields{Cycle: func(delta int) {
			m.deletePurgeValue = cycleOption(deletePurgeOptions, m.deletePurgeValue, delta)
		}},
		Cancel: func() {
			m.deleteConfirming = false
			m.deleteNote = ""
			m.deletePurgeValue = ""
			m.deletePurgePath = ""
			m.deletePurgeOK = false
		},
		Submit: func() tea.Cmd {
			if m.deleteSvc == nil {
				m.deleteNote = "deleting is unavailable"
				return nil
			}
			purgePath := ""
			if m.deletePurgeValue == "purge" && m.deletePurgeOK {
				purgePath = m.deletePurgePath
			}
			runner := m.sessionDeleter()
			return func() tea.Msg {
				hookMessage, err, purgeErr := runner.run(session, purgePath)
				return sessionDeleted{session: session, err: err, purgeErr: purgeErr, hookMessage: hookMessage}
			}
		},
	})
	if handled {
		return m, cmd
	}
	return m, nil
}

// sessionDeleter bundles the three service seams one delete needs, captured
// when the confirm is submitted (the returned tea.Cmd must not read the
// Model afterwards): deleteSvc, the message-carrying deleteHookReporter that
// is preferred over it, and the optional purgeSvc.
type sessionDeleter struct {
	deleteSvc          func(context.Context, store.Session) error
	deleteHookReporter func(context.Context, store.Session) (string, error)
	purgeSvc           func(context.Context, string) error
}

func (m Model) sessionDeleter() sessionDeleter {
	return sessionDeleter{deleteSvc: m.deleteSvc, deleteHookReporter: m.deleteHookReporter, purgeSvc: m.purgeSvc}
}

// run deletes one session, then -- only when the delete itself succeeded and
// purgePath is non-empty -- purges its transcript.
func (d sessionDeleter) run(session store.Session, purgePath string) (hookMessage string, err, purgeErr error) {
	if d.deleteHookReporter != nil {
		hookMessage, err = d.deleteHookReporter(context.Background(), session)
	} else {
		err = d.deleteSvc(context.Background(), session)
	}
	if err != nil || purgePath == "" {
		return hookMessage, err, nil
	}
	if d.purgeSvc == nil {
		return hookMessage, nil, errors.New("purging the transcript is unavailable")
	}
	return hookMessage, nil, d.purgeSvc(context.Background(), purgePath)
}

// updateBulkDeleteConfirm is task 112's marked-set second-`d` confirm.
// cure-01-05 (R131/SPEC §11): the shared batch seam now offers the same
// non-default purge choice the single-session confirm does, cycled via
// Fields.Cycle exactly as deletePurgeValue is above -- left/right/space
// change m.bulkDeletePurgeValue between deletePurgeOptions, never a second
// dialog contract. Submit clears the mark set THE MOMENT it fires ("the
// marks clear on the action"), before the async delete loop even runs,
// using the session list resolved right now rather than re-reading
// m.marked after it is gone. Task 018: PgUp/PgDn scroll m.deleteScroll
// over the MARK LIST alone (bulkDeleteScrollByPage, measured off the
// plain regions -- never the coloured ones, so a theme change can never
// move where a page boundary falls): the title and the submit legend are
// pinned by bulkDeleteConfirmView, so paging moves which marked names are
// on screen and never which controls are.
func (m Model) updateBulkDeleteConfirm(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	sessions := m.bulkDeleteBatch()
	cmd, handled := applyDialogContract(msg, dialogContract{
		Fields: dialogFields{Cycle: func(delta int) {
			m.bulkDeletePurgeValue = cycleOption(deletePurgeOptions, m.bulkDeletePurgeValue, delta)
		}},
		Cancel: func() {
			m.deleteConfirming = false
			m.deleteNote = ""
			m.marked = nil
			m.bulkDeleteSessions = nil
			m.bulkDeletePurgeValue = ""
			// A cancelled batch commits nothing, so a group routed here by
			// R131's `d` branch keeps both its members and its row.
			m.bulkDeleteGroupID = 0
			m.bulkDeleteGroupName = ""
		},
		Submit: func() tea.Cmd {
			if m.deleteSvc == nil {
				m.deleteNote = "deleting is unavailable"
				return nil
			}
			// Prefer the message-carrying reporter exactly as the
			// single-row delete submit does, so a bulk dd's teardown
			// hook failures reach the toast instead of being dropped
			// on the floor (task 048). deleteSvc stays the fallback
			// for every constructor that wires only the plain shape.
			runner := m.sessionDeleter()
			// cure-01-05: purge is resolved per session, at submit time,
			// through the SAME transcriptPathFor seam the single-session
			// confirm eagerly resolves once for its one row -- never
			// implicit, never guessed, and skipped (not errored) for a
			// session whose adapter declares no transcript at all.
			purge := m.bulkDeletePurgeValue == "purge"
			purgePaths := make([]string, len(sessions))
			if purge {
				for i, s := range sessions {
					if path, ok := m.transcriptPathFor(s); ok {
						purgePaths[i] = path
					}
				}
			}
			m.marked = nil
			m.bulkDeleteSessions = nil
			m.bulkDeletePurgeValue = ""
			return func() tea.Msg {
				result := sessionsBulkDeleted{}
				for i, s := range sessions {
					hookMessage, err, purgeErr := runner.run(s, purgePaths[i])
					result.sessions = append(result.sessions, s)
					result.errs = append(result.errs, err)
					result.hookMessages = append(result.hookMessages, hookMessage)
					result.purgeErrs = append(result.purgeErrs, purgeErr)
				}
				return result
			}
		},
	})
	if handled {
		return m, cmd
	}
	switch msg.String() {
	case "pgup":
		m.deleteScroll = m.bulkDeleteScrollByPage(m.deleteScroll, -1)
	case "pgdown":
		m.deleteScroll = m.bulkDeleteScrollByPage(m.deleteScroll, 1)
	}
	return m, nil
}

// updateArchiveConfirm handles keys while R72's `A` confirm dialog is open
// (issue #10, SPEC.md:752). It is deliberately deleteConfirming's shape with
// one field fewer: no navigable fields at all (archiving offers no purge
// choice and no options -- SPEC.md:751 keeps purge to the delete confirm
// alone), so only Esc (cancel, writes nothing) and Enter (submit: kill the
// live pane if any, then set archived_at) are contract keys, exactly as
// updateBulkDeleteConfirm's own nil Cycle already handles. Every other key
// -- including a second `A`, `x`, `dd` or `r` -- is swallowed here rather
// than reaching the bare-letter keymap, which is what "the dialog suppresses
// the keymap" means in this codebase and why nothing surprising happens
// inside it.
func (m Model) updateArchiveConfirm(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if len(m.sessions) == 0 {
		m.archiveConfirming = false
		m.archiveNote = ""
		return m, nil
	}
	session, _ := m.selectedSession()
	cmd, handled := applyDialogContract(msg, dialogContract{
		Cancel: func() {
			m.archiveConfirming = false
			m.archiveNote = ""
		},
		Submit: func() tea.Cmd {
			if m.archiveSvc == nil {
				m.archiveNote = "archiving is unavailable"
				return nil
			}
			archiveSvc := m.archiveSvc
			archiveHookReporter := m.archiveHookReporter
			return func() tea.Msg {
				if archiveHookReporter != nil {
					hookMessage, err := archiveHookReporter(context.Background(), session)
					return sessionArchived{session: session, err: err, hookMessage: hookMessage}
				}
				return sessionArchived{session: session, err: archiveSvc(context.Background(), session)}
			}
		},
	})
	if handled {
		return m, cmd
	}
	return m, nil
}

// archiveConfirmView renders R72's `A` confirm (issue #10). Per SPEC.md:752
// and §11.4's pre-existing dialog rule at :1248 ("the confirmation names the
// target and what will survive it") it names the session, says what survives
// -- the whole record, reachable again through `/` and reversible with `U` --
// and, when the row is not stopped, states in as many words that confirming
// kills the live agent first. Nothing is written until Enter. Task 019:
// rendered through styledArchiveConfirmBody, never archiveConfirmBody
// itself, so §11.6's tokens land at render time without ever being baked
// into the plain string a test or the box's own word-wrap measures.
func (m Model) archiveConfirmView() string {
	return m.framedDialog(m.styledArchiveConfirmBody())
}

// archiveConfirmBody builds archiveConfirmView's text before framedDialog's
// box-width padTrunc touches it, split out for the same reason
// deleteConfirmBody is: a test can assert the exact wording (above all the
// live-agent sentence, which is the whole point of this dialog) without a
// terminal-rendering concern in between. The live-agent sentence is keyed on
// the row's own Status, never on a cached flag: `A` on a stopped row writes
// only archived_at, so promising a kill there would be a lie in the other
// direction.
func (m Model) archiveConfirmBody() string {
	session, _ := m.selectedSession()
	var b strings.Builder
	fmt.Fprintf(&b, "Archive %s\n\n", session.Name)
	if session.Status != "stopped" {
		fmt.Fprintf(&b, "This session is %s, not stopped: confirming kills the live agent\nfirst and archives it in the same action.\n\n", session.Status)
	}
	b.WriteString("Archiving keeps the record and hides the row from the default list.\nIt survives, untouched:\n")
	fmt.Fprintf(&b, "%s\n", m.detailField("Conversation:       ", session.ConversationID))
	fmt.Fprintf(&b, "%s\n", m.detailField("Working directory:  ", session.CWD))
	b.WriteString("\nThe / filter is where an archived row is found again, and U there\nunarchives it. Nothing is written until you confirm.\n")
	b.WriteString("\nEnter archives · Esc cancels\n")
	if m.archiveNote != "" {
		fmt.Fprintf(&b, "\n%s\n", m.archiveNote)
	}
	return b.String()
}

// archiveConfirmFooterKeyTokens is styledArchiveConfirmBody's own footer
// vocabulary (task 019), the same shape as createFooterKeyTokens/
// bulkDeleteFooterKeyTokens one section down: the leading token of each
// word in archiveConfirmBody's own submit line ("Enter archives · Esc
// cancels"), used to decide which already-wrapped word gets theme.Key
// instead of theme.Hint.
var archiveConfirmFooterKeyTokens = map[string]bool{
	"Enter": true,
	"Esc":   true,
}

// styledArchiveConfirmBody re-derives archiveConfirmBody's exact structure
// -- same title/warning/survives-text/fields/reversal-note/footer/note
// order -- but colours each finished PHYSICAL line rather than the
// logical one, exactly like styledCreateBody/styledBulkDeleteConfirmBody:
// every string below is wrapped via m.wrapDialogLines FIRST, and only the
// strings that call already returned are ever coloured, so a colour token
// can never straddle a word-wrap boundary wrapDialogLines has not drawn
// yet. Token mapping is SPEC.md:1355 plus this task's own addition: the
// title in `title`, the live-agent sentence -- the one line in this
// dialog that is a warning about a consequence rather than plain
// explanatory prose or a value -- in `badge_warn` (the token SPEC's
// builtin themes already reserve for a non-default, weigh-carefully
// state, see profileBadgeSegment), the rest of the explanatory prose in
// `dimmed`, each field's label/value pair via detailField (already
// hint/text, task 022 -- untouched here), the footer legend's keys in
// `key` and the rest of it in `hint`, and a failed-submit note in `error`.
func (m Model) styledArchiveConfirmBody() string {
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
				if archiveConfirmFooterKeyTokens[f] {
					fields[i] = m.colorToken(theme.Key, f)
				} else {
					fields[i] = m.colorToken(theme.Hint, f)
				}
			}
			out = append(out, strings.Join(fields, " "))
		}
	}

	colorWhole(theme.Title, fmt.Sprintf("Archive %s", session.Name))
	out = append(out, "")
	if session.Status != "stopped" {
		colorWhole(theme.BadgeWarn, fmt.Sprintf("This session is %s, not stopped: confirming kills the live agent\nfirst and archives it in the same action.", session.Status))
		out = append(out, "")
	}
	colorWhole(theme.Dimmed, "Archiving keeps the record and hides the row from the default list.\nIt survives, untouched:")
	out = append(out, m.detailField("Conversation:       ", session.ConversationID))
	out = append(out, m.detailField("Working directory:  ", session.CWD))
	out = append(out, "")
	colorWhole(theme.Dimmed, "The / filter is where an archived row is found again, and U there\nunarchives it. Nothing is written until you confirm.")
	out = append(out, "")
	colorFooterLine("Enter archives · Esc cancels")
	if m.archiveNote != "" {
		out = append(out, "")
		colorWhole(theme.Error, m.archiveNote)
	}
	return strings.Join(out, "\n")
}

// deleteConfirmView renders task 105's second-`d` confirm dialog. It states
// plainly what dd does NOT destroy -- the conversation id and the working
// directory both survive -- and, since task 110, offers "purge" as an
// explicit, non-default choice that names the exact absolute path it will
// delete before doing it (SPEC.md:684-691, requirement 26): purge is
// offered here and nowhere else. An adapter with no declared transcript
// (or one that could not locate it for this session right now) is stated
// plainly to decline, and submitting with purge chosen in that state
// deletes nothing beyond the tombstone itself. Task 009: when the target row
// is archived (ArchivedAt != 0), the body says so in as many words alongside
// §11.4's existing target/survives text -- reaching it through / (the only
// route to an archived row, task 008) must not read like an ordinary
// live-row delete. Task 018: a non-empty mark set renders through
// framedDialogScrollable (styledBulkDeleteConfirmBody, m.deleteScroll)
// instead -- framedDialogScrollable's own doc comment names "a bulk dd
// confirm over ~13+ marks" as one of the dialogs that already overflows an
// 80x24 frame through the unbounded framedDialog path this keeps for the
// single-session case below. Task 019: that single-session case is now
// themed via styledDeleteConfirmBody, never deleteConfirmBody itself, the
// same split styledBulkDeleteConfirmBody already draws for the marked
// branch above it.
func (m Model) deleteConfirmView() string {
	if len(m.marked) > 0 {
		return m.bulkDeleteConfirmView()
	}
	return m.framedDialog(m.styledDeleteConfirmBody())
}

// deleteConfirmBody builds deleteConfirmView's text before framedDialog's
// box-width padTrunc gets anywhere near it (§11.4's dialog box is clamped
// to at most 80 columns, exactly like every other dialog field with a long
// value, e.g. Working directory above). Task 110's own "displays the exact
// absolute path" is about what this function puts in the string -- the
// literal, untruncated m.deletePurgePath, never an inferred or abbreviated
// one -- not about the box renderer's separate, pre-existing display
// truncation, which applies uniformly to every field in every dialog here
// and is exactly why this is its own function: a test can assert against
// this body directly, the same way it would grep the source, without a
// terminal-rendering concern in between. Task 112: a non-empty mark set
// renders the batch body instead (no purge choice -- see
// updateBulkDeleteConfirm's own doc for why).
func (m Model) deleteConfirmBody() string {
	if len(m.marked) > 0 {
		return m.bulkDeleteConfirmBody()
	}
	session, _ := m.selectedSession()
	var b strings.Builder
	fmt.Fprintf(&b, "Delete %s\n\n", session.Name)
	if session.ArchivedAt != 0 {
		b.WriteString("This session is archived: the target is the archived record itself,\nnot a live one.\n\n")
	}
	b.WriteString("This kills the live pane (if any) and removes the session from the\nlist. It survives, untouched:\n")
	fmt.Fprintf(&b, "%s\n", m.detailField("Conversation:       ", session.ConversationID))
	fmt.Fprintf(&b, "%s\n", m.detailField("Working directory:  ", session.CWD))
	fmt.Fprintf(&b, "\n%s\n", m.detailField("Purge:      ", fmt.Sprintf("%s (left/right cycles: %s)", m.deletePurgeValue, strings.Join(deletePurgeOptions, ", "))))
	switch {
	case m.deletePurgeValue == "purge" && m.deletePurgeOK:
		fmt.Fprintf(&b, "%s\n", m.detailField("Will delete: ", m.deletePurgePath))
	case m.deletePurgeValue == "purge":
		b.WriteString("No transcript could be located for this agent; purge deletes nothing.\n")
	}
	b.WriteString("\nEnter deletes · Esc cancels\n")
	if m.deleteNote != "" {
		fmt.Fprintf(&b, "\n%s\n", m.deleteNote)
	}
	return b.String()
}

// deleteConfirmFooterKeyTokens is styledDeleteConfirmBody's own footer
// vocabulary (task 019), mirroring archiveConfirmFooterKeyTokens/
// bulkDeleteFooterKeyTokens: the leading token of each word in
// deleteConfirmBody's own submit line ("Enter deletes · Esc cancels").
var deleteConfirmFooterKeyTokens = map[string]bool{
	"Enter": true,
	"Esc":   true,
}

// deleteConfirmFooterLines wraps one footer legend line, keys in `key` and the rest in `hint`.
func (m Model) deleteConfirmFooterLines(line string) []string {
	var out []string
	for _, l := range m.wrapDialogLines(line) {
		fields := strings.Fields(l)
		for i, f := range fields {
			if deleteConfirmFooterKeyTokens[f] {
				fields[i] = m.colorToken(theme.Key, f)
			} else {
				fields[i] = m.colorToken(theme.Hint, f)
			}
		}
		out = append(out, strings.Join(fields, " "))
	}
	return out
}

// styledDeleteConfirmBody is deleteConfirmBody's task 019 counterpart for
// the single-session case (a non-empty mark set is styledBulkDeleteConfirmBody's
// job, several lines up): same title/archived-note/survives-text/
// fields/purge-choice/footer/note order, coloured per finished PHYSICAL
// line after m.wrapDialogLines, exactly like styledArchiveConfirmBody
// right above it. Token mapping is SPEC.md:1355: the title in `title`,
// every explanatory sentence (the archived-row note, the survives-text,
// and purge's own decline sentence -- none of these is a warning about a
// consequence the way archive's live-agent sentence is) in `dimmed`, each
// field's label/value pair via detailField (hint/text, task 022,
// untouched), the footer legend's keys in `key` and the rest in `hint`,
// and a failed-submit note in `error`.
func (m Model) styledDeleteConfirmBody() string {
	session, _ := m.selectedSession()
	var out []string
	colorWhole := func(tok theme.Token, line string) {
		for _, l := range m.wrapDialogLines(line) {
			out = append(out, m.colorToken(tok, l))
		}
	}
	colorFooterLine := func(line string) {
		out = append(out, m.deleteConfirmFooterLines(line)...)
	}

	colorWhole(theme.Title, fmt.Sprintf("Delete %s", session.Name))
	out = append(out, "")
	if session.ArchivedAt != 0 {
		colorWhole(theme.Dimmed, "This session is archived: the target is the archived record itself,\nnot a live one.")
		out = append(out, "")
	}
	colorWhole(theme.Dimmed, "This kills the live pane (if any) and removes the session from the\nlist. It survives, untouched:")
	out = append(out, m.detailField("Conversation:       ", session.ConversationID))
	out = append(out, m.detailField("Working directory:  ", session.CWD))
	out = append(out, "")
	out = append(out, m.detailField("Purge:      ", fmt.Sprintf("%s (left/right cycles: %s)", m.deletePurgeValue, strings.Join(deletePurgeOptions, ", "))))
	switch {
	case m.deletePurgeValue == "purge" && m.deletePurgeOK:
		out = append(out, m.detailField("Will delete: ", m.deletePurgePath))
	case m.deletePurgeValue == "purge":
		colorWhole(theme.Dimmed, "No transcript could be located for this agent; purge deletes nothing.")
	}
	out = append(out, "")
	colorFooterLine("Enter deletes · Esc cancels")
	if m.deleteNote != "" {
		out = append(out, "")
		colorWhole(theme.Error, m.deleteNote)
	}
	return strings.Join(out, "\n")
}

// bulkDeleteExplanationLines is the bulk confirm's own survives-text, one
// physical line per entry so head/list/tail line counts (the scroll math in
// bulkDeleteListBudget) never depend on where a wrap happens to fall.
// cure-01-05 (R131/SPEC §11): the third line now names the batch's own
// non-default purge choice instead of flatly declining it -- the choice
// itself, and what it does or does not touch, is rendered separately by
// bulkDeleteConfirmRegions right below the Purge: field this slice
// precedes.
var bulkDeleteExplanationLines = []string{
	"This kills each live pane (if any) and removes each session from the",
	"list. Every marked session's own conversation and working directory",
	"survive, untouched, unless purge is chosen below.",
}

const (
	// bulkDeleteSubmitText is the confirm's submit line when the whole
	// dialog already fits the frame; bulkDeleteSubmitTextScrollable adds the
	// scroll keys once the mark list has to scroll, so nothing is ever
	// hidden without the dialog saying how to reach it (SPEC requirement 39:
	// pagination, never silently dropped content).
	bulkDeleteSubmitText           = "Enter deletes all · Esc cancels"
	bulkDeleteSubmitTextScrollable = bulkDeleteSubmitText + " · PgUp/PgDn scrolls"
)

// bulkDeleteConfirmRegions splits the bulk confirm into the three regions
// bulkDeleteConfirmView renders (task 018): a fixed head (title, blank,
// survives-text, blank, the Purge field and its own decline/eligibility
// line -- cure-01-05, R131/SPEC §11), the scrollable list of marked names,
// and a fixed tail (blank, submit legend, and a failed-submit note when
// there is one). The split is what keeps the submit line ON SCREEN at
// 80x24 for any mark count: only the middle region ever scrolls, so head
// and tail are drawn every frame rather than paged off the bottom. Every
// entry is one logical line (no embedded \n) so wrapDialogRegion can count
// the regions without losing a blank separator. scrollHint picks the
// submit-line variant; the caller decides it once, via
// bulkDeleteConfirmScrolls, so this function stays free of the recursion
// "does it overflow?" would otherwise create.
func (m Model) bulkDeleteConfirmRegions(scrollHint bool) (head, list, tail []string) {
	sessions := m.bulkDeleteBatch()
	head = append(head, fmt.Sprintf("Delete %d marked sessions", len(sessions)), "")
	head = append(head, bulkDeleteExplanationLines...)
	head = append(head, "")
	head = append(head, fmt.Sprintf("Purge:      %s (left/right cycles: %s)", m.bulkDeletePurgeValue, strings.Join(deletePurgeOptions, ", ")))
	if m.bulkDeletePurgeValue == "purge" {
		if n := m.bulkDeleteEligibleTranscriptCount(sessions); n > 0 {
			head = append(head, fmt.Sprintf("Will purge %d of %d marked sessions' transcripts; the rest have none.", n, len(sessions)))
		} else {
			head = append(head, "No transcript could be located for any marked session; purge deletes nothing.")
		}
	}
	head = append(head, "")
	for _, s := range sessions {
		list = append(list, "  "+s.Name)
	}
	submit := bulkDeleteSubmitText
	if scrollHint {
		submit = bulkDeleteSubmitTextScrollable
	}
	tail = append(tail, "", submit)
	if m.deleteNote != "" {
		tail = append(tail, "", m.deleteNote)
	}
	return head, list, tail
}

// bulkDeleteEligibleTranscriptCount is bulkDeleteConfirmRegions' own
// eligibility read (cure-01-05): how many of sessions have a transcript
// path this batch's purge choice could actually delete, via the exact same
// transcriptPathFor seam the single-session confirm resolves eagerly for
// its one row. Never mutates m and never resolves a path for a session
// whose adapter declares no transcript convention at all (a shell
// session), which is what keeps this count honest rather than optimistic.
func (m Model) bulkDeleteEligibleTranscriptCount(sessions []store.Session) int {
	n := 0
	for _, s := range sessions {
		if _, ok := m.transcriptPathFor(s); ok {
			n++
		}
	}
	return n
}

// bulkDeleteConfirmScrolls answers whether the mark list has to scroll at
// the current frame size: it measures the regions with the SHORT submit line
// (the variant that carries no scroll keys), so the answer never depends on
// the answer. A hint line that then wraps to two lines only shrinks the list
// budget bulkDeleteListBudget derives from the real regions afterwards.
func (m Model) bulkDeleteConfirmScrolls() bool {
	head, list, tail := m.bulkDeleteConfirmRegions(false)
	total := len(m.wrapDialogRegion(head)) + len(m.wrapDialogRegion(list)) + len(m.wrapDialogRegion(tail))
	return total > m.dialogContentBudget()
}

// bulkDeleteListBudget is how many wrapped lines of marked names fit between
// the pinned head and the pinned tail inside framedDialogScrollable's own
// content budget -- at least one, so an absurdly small frame still shows a
// name rather than none.
func (m Model) bulkDeleteListBudget() int {
	head, _, tail := m.bulkDeleteConfirmRegions(m.bulkDeleteConfirmScrolls())
	budget := m.dialogContentBudget() - len(m.wrapDialogRegion(head)) - len(m.wrapDialogRegion(tail))
	if budget < 1 {
		budget = 1
	}
	return budget
}

// bulkDeleteMaxScroll is dialogMaxScroll's counterpart for the one region
// that scrolls here: the number of wrapped name lines hanging below one full
// list page, measured off the PLAIN regions so a theme change can never move
// where a page boundary falls.
func (m Model) bulkDeleteMaxScroll() int {
	_, list, _ := m.bulkDeleteConfirmRegions(m.bulkDeleteConfirmScrolls())
	over := len(m.wrapDialogRegion(list)) - m.bulkDeleteListBudget()
	if over < 0 {
		return 0
	}
	return over
}

// bulkDeleteScrollByPage is PgUp/PgDn's step inside the bulk confirm: one
// full list page (bulkDeleteListBudget), clamped to [0, bulkDeleteMaxScroll]
// exactly as dialogScrollBy clamps the whole-body scrollers.
func (m Model) bulkDeleteScrollByPage(current, dir int) int {
	next := current + dir*m.bulkDeleteListBudget()
	if next < 0 {
		next = 0
	}
	if maxScroll := m.bulkDeleteMaxScroll(); next > maxScroll {
		next = maxScroll
	}
	return next
}

// bulkDeleteConfirmBody is deleteConfirmBody's task 112 counterpart for a
// non-empty mark set: it names the batch size and every marked session's
// own name rather than one session's conversation id/working directory (a
// batch of N each has its own), and states plainly that purge is not
// offered here. This is the WHOLE body -- every marked name, unwindowed --
// which is what a text assertion (and the plain-vs-styled parity test)
// wants; bulkDeleteConfirmView is what decides which slice of the list a
// given frame shows.
func (m Model) bulkDeleteConfirmBody() string {
	head, list, tail := m.bulkDeleteConfirmRegions(m.bulkDeleteConfirmScrolls())
	lines := make([]string, 0, len(head)+len(list)+len(tail))
	lines = append(lines, head...)
	lines = append(lines, list...)
	lines = append(lines, tail...)
	return strings.Join(lines, "\n") + "\n"
}

// bulkDeleteFooterKeyTokens is styledBulkDeleteConfirmBody's own footer
// vocabulary (task 018), the same shape as createFooterKeyTokens one
// section up in this file: the leading token of each word in
// bulkDeleteConfirmBody's own submit line ("Enter deletes all · Esc
// cancels", plus the scroll keys when the mark list scrolls), used to decide
// which already-wrapped word gets theme.Key instead of theme.Hint.
var bulkDeleteFooterKeyTokens = map[string]bool{
	"Enter":     true,
	"Esc":       true,
	"PgUp/PgDn": true,
}

// styledBulkDeleteConfirmBody re-derives bulkDeleteConfirmBody's exact
// structure -- same title/explanation/session-list/footer/note order --
// but colours each finished PHYSICAL line rather than the logical one,
// exactly like styledCreateBody/styledEnvBody: every string below is
// wrapped via m.wrapDialogLines FIRST, and only the strings that call
// already returned are ever coloured, so a colour token can never straddle
// a word-wrap boundary wrapDialogLines has not drawn yet. Token mapping is
// SPEC.md:1355 verbatim for this dialog: the title in `title`, the
// explanatory survives-text in `dimmed`, each marked session's own name in
// `text` (the dialog's one list of values, mirroring a field's value
// colour), the footer legend's keys in `key` and the rest of it in `hint`,
// and a failed-submit note in `error`. This dialog has no field to focus
// (updateBulkDeleteConfirm's own doc: no Fields.Cycle at all), so
// `selection` never applies here.
func (m Model) styledBulkDeleteConfirmBody() string {
	head, list, tail := m.styledBulkDeleteConfirmRegions()
	lines := make([]string, 0, len(head)+len(list)+len(tail))
	lines = append(lines, head...)
	lines = append(lines, list...)
	lines = append(lines, tail...)
	return strings.Join(lines, "\n")
}

// styledBulkDeleteConfirmRegions is styledBulkDeleteConfirmBody's own
// head/list/tail split (task 018): the same three regions
// bulkDeleteConfirmRegions returns, already wrapped AND coloured, so
// bulkDeleteConfirmView can window the list region alone while drawing the
// pinned head and tail every frame. Each region is derived from the plain
// region line by line, which is what keeps the styled body line-for-line
// identical to wrapDialogLines(bulkDeleteConfirmBody()) once escapes are
// stripped.
func (m Model) styledBulkDeleteConfirmRegions() (head, list, tail []string) {
	colorWhole := func(dst []string, tok theme.Token, line string) []string {
		if line == "" {
			return append(dst, "")
		}
		for _, l := range m.wrapDialogLines(line) {
			dst = append(dst, m.colorToken(tok, l))
		}
		return dst
	}
	colorFooterLine := func(dst []string, line string) []string {
		for _, l := range m.wrapDialogLines(line) {
			fields := strings.Fields(l)
			for i, f := range fields {
				if bulkDeleteFooterKeyTokens[f] {
					fields[i] = m.colorToken(theme.Key, f)
				} else {
					fields[i] = m.colorToken(theme.Hint, f)
				}
			}
			dst = append(dst, strings.Join(fields, " "))
		}
		return dst
	}

	plainHead, plainList, plainTail := m.bulkDeleteConfirmRegions(m.bulkDeleteConfirmScrolls())
	// plainHead is title, blank, survives-text..., blank.
	head = colorWhole(head, theme.Title, plainHead[0])
	for _, line := range plainHead[1:] {
		head = colorWhole(head, theme.Dimmed, line)
	}
	for _, line := range plainList {
		list = colorWhole(list, theme.Text, line)
	}
	// plainTail is blank, submit legend, and optionally blank + note.
	tail = append(tail, "")
	tail = colorFooterLine(tail, plainTail[1])
	for _, line := range plainTail[2:] {
		tail = colorWhole(tail, theme.Error, line)
	}
	return head, list, tail
}

// bulkDeleteConfirmView renders the bulk confirm through
// framedDialogScrollable with the submit line pinned: the head and tail
// regions are drawn on every frame and only the marked-name list scrolls
// (m.deleteScroll, PgUp/PgDn), so at 80x24 a 20-mark confirm shows its
// "Enter deletes all" legend immediately instead of hanging it off the
// bottom of the first page. The assembled body already fits
// dialogContentBudget, so the scroll offset handed to
// framedDialogScrollable is 0 -- the frame bound is still enforced there,
// as a floor under this function's own arithmetic rather than instead of it.
func (m Model) bulkDeleteConfirmView() string {
	head, list, tail := m.styledBulkDeleteConfirmRegions()
	visible := list
	if budget := m.bulkDeleteListBudget(); len(list) > budget {
		scroll := m.deleteScroll
		if scroll < 0 {
			scroll = 0
		}
		if maxScroll := len(list) - budget; scroll > maxScroll {
			scroll = maxScroll
		}
		visible = list[scroll : scroll+budget]
	}
	lines := make([]string, 0, len(head)+len(visible)+len(tail))
	lines = append(lines, head...)
	lines = append(lines, visible...)
	lines = append(lines, tail...)
	return m.framedDialogScrollable(strings.Join(lines, "\n"), 0)
}

// detailBody builds the selected session's full detail text (detailView's
// own content, before framedDialogScrollable's box/scroll wrapping),
// including an explicit degradation sentence when the adapter could not
// honour the originally requested permission profile (SPEC §5: "say so in
// the row detail rather than silently lying"). Split out from detailView
// (task 078) so updateDetailView's PgUp/PgDn handling can measure the
// same content dialogMaxScroll would, without re-deriving it.
func (m Model) detailBody() string {
	session, _ := m.selectedSession()
	var b strings.Builder
	fmt.Fprintf(&b, "%s detail\n\n", session.Name)
	m.writeDetailIdentity(&b, session)
	m.writeDetailStatus(&b, session)
	m.writeDetailPermission(&b, session)
	m.writeDetailEventHook(&b, session)
	m.writeDetailTexts(&b, session)
	m.writeDetailFooter(&b)
	return b.String()
}

// writeDetailIdentity writes detailBody's agent, directory, group, pin and PATH-advisory fields.
func (m Model) writeDetailIdentity(b *strings.Builder, session store.Session) {
	fmt.Fprintf(b, "%s\n", m.detailField("Agent:              ", session.Agent))
	fmt.Fprintf(b, "%s\n", m.detailField("Working directory:  ", session.CWD))
	fmt.Fprintf(b, "%s\n", m.detailField("Group:              ", sessionGroupLabel(session)))
	// Task 011 (SPEC §11's pin rule, R159's own detail-dialog leg):
	// pinned mirrors sessionsPinned's own store field (session.PinnedAt !=
	// 0 means pinned, task 002/003's schemaV8 column), plain "yes"/"no"
	// text rather than a glyph -- the sidebar row already carries the ✦
	// marker (task 006) for an at-a-glance signal; this field is the
	// dialog's own explicit, unambiguous statement of the same fact.
	pinnedText := "no"
	if session.PinnedAt != 0 {
		pinnedText = "yes"
	}
	fmt.Fprintf(b, "%s\n", m.detailField("Pinned:             ", pinnedText))
	if session.CapturedPathAdvisory() {
		fmt.Fprintf(b, "%s\n", m.detailField("Captured PATH:      ", "advisory only (login_shell overrides PATH; SPEC \u00a76.3)"))
	}
}

// detailStatusText is the Status: field's text, with the resumable / awaiting-signal suffixes.
func (m Model) detailStatusText(session store.Session) string {
	status := session.Status
	if status == "stopped" {
		status += m.glyph(" · resumable", " - resumable")
	}
	if status == "starting" && session.Agent != "shell" {
		status = "starting" + m.glyph(" · awaiting signal", " - awaiting signal")
	}
	return status
}

// writeDetailStatus writes detailBody's status, verdict-source, verdict-age and probe fields.
func (m Model) writeDetailStatus(b *strings.Builder, session store.Session) {
	status := m.detailStatusText(session)
	fmt.Fprintf(b, "%s\n", m.detailField("Status:             ", status))
	if session.StatusReason != "" {
		fmt.Fprintf(b, "%s\n", m.detailField("Status reason:      ", session.StatusReason))
	}
	if hint := m.staleHookBinding(session); hint != "" {
		fmt.Fprintf(b, "%s\n", m.detailField("", hint))
	}
	source := session.StatusSource
	if source == "" {
		source = "unknown"
	}
	if quality := statusSourceQuality(session.StatusSource); quality != "" {
		fmt.Fprintf(b, "%s\n", m.detailField("Verdict source:     ", fmt.Sprintf("%s (%s)", source, quality)))
	} else {
		fmt.Fprintf(b, "%s\n", m.detailField("Verdict source:     ", source))
	}
	if session.StatusAt > 0 {
		fmt.Fprintf(b, "%s\n", m.detailField("Verdict age:        ", m.relativeAge(session.StatusAt)))
	}
	// A total probe miss (no probeRule matched the sampled pane at all) never
	// changes Status/StatusSource/StatusAt (SPEC §7 is untouched), so it is
	// only surfaced here, distinct from "never sampled": a miss strictly newer
	// than the row's current verdict is the freshest evidence deck has, and is
	// superseded (stops rendering) the instant any later verdict lands.
	if session.LastProbeAt > session.StatusAt && session.ProbeMissStreak > 0 {
		fmt.Fprintf(b, "%s\n", m.detailField("Probe:              ", fmt.Sprintf("sampled, no rule matched (%s)", m.relativeAge(session.LastProbeAt))))
	}
}

// writeDetailPermission writes detailBody's permission-profile, conversation-id and declined-hook fields.
func (m Model) writeDetailPermission(b *strings.Builder, session store.Session) {
	if _, applicable := m.agentCapabilities(session.Agent); applicable {
		fmt.Fprintf(b, "%s\n", m.detailField("Permission profile: ", session.PermissionProfile))
		if session.PermissionProfileReason != "" {
			fmt.Fprintf(b, "%s\n", m.detailField("  degraded: ", session.PermissionProfileReason))
		}
	} else {
		fmt.Fprintf(b, "%s\n", m.detailField("Permission profile: ", "n/a (shell has no permission profile)"))
	}
	if session.ConversationID != "" {
		fmt.Fprintf(b, "%s\n", m.detailField("Conversation id:    ", session.ConversationID))
	} else if m.resumableWithNoConversationIDYet(session) {
		// R125: honest about the gap rather than a blank field -- codex
		// mints its own conversation id on the agent's first prompt, never
		// at launch, so this is a normal, named state for a live row, not
		// an omission.
		fmt.Fprintf(b, "%s\n", m.detailField("Conversation id:    ", "none yet (assigned on first prompt)"))
	}
	if m.detailDroppedHookFound && m.detailDroppedHookSessionID == session.ID {
		// R90/task 033: supersededLaunch (internal/hookrecv) recorded this
		// hook's write as declined -- an event present but the row
		// untouched -- rather than silently doing nothing, so this is the
		// one place besides `E`'s own event log that answers "was a hook
		// declined here, and why" without a reader having to trawl the
		// database. event.Kind already carries supersededEventKind's
		// distinct "<baseKind>.superseded" suffix (task 032) and
		// event.Reason already carries supersededReason's own explanation
		// naming both launch generations -- shown verbatim, exactly as `E`
		// shows them, so the two views never disagree about the wording.
		// R200: detailDroppedHookEvent is only ever an ALARMING decline
		// (store.LastAlarmingDroppedHook): the replaced pane's expected
		// session_end never reaches this line, though `E` still lists it.
		event := m.detailDroppedHookEvent
		fmt.Fprintf(b, "%s\n", m.detailField("Hook declined:      ", fmt.Sprintf("%s -- %s (%s)", event.Kind, event.Reason, m.relativeAge(event.At))))
	}
}

// writeDetailTexts writes detailBody's last message and crash tail.
func (m Model) writeDetailTexts(b *strings.Builder, session store.Session) {
	if session.LastMessage != "" {
		fmt.Fprintf(b, "\nLast message:\n%s\n", session.LastMessage)
	}
	if session.CrashTail != "" {
		crashTail := m.renderCrashTail(session.CrashTail)
		if session.PaneExitStatus != nil {
			fmt.Fprintf(b, "\nCrash tail (exit status %d):\n%s\n", *session.PaneExitStatus, crashTail)
		} else {
			fmt.Fprintf(b, "\nCrash tail:\n%s\n", crashTail)
		}
	}
}

// writeDetailFooter writes detailBody's attach-error note and its two footer legend lines.
func (m Model) writeDetailFooter(b *strings.Builder) {
	// Task 015/D.4 (R137, PRD "Footer and `?` help must say what the cursor
	// can do in each position", which names this footer by file and line):
	// the detail dialog is session-scoped -- `i` is inert while the cursor
	// sits on a group header (task 013's shared guard), so every key on the
	// line BELOW acts on the selected session -- and that is exactly why the
	// header cursor needs saying here too: a reader who only ever opens this
	// dialog otherwise never learns that `c`, `←` and `→` do anything, nor
	// that `c` is no longer "the selected row's own group" (its old, now-false
	// description) but whichever group the cursor itself rests on.
	//
	// It is a separate line ABOVE the dialog's own keys, not an extension of
	// them, for two reasons: the existing line is already 74 columns (at
	// dialogWidth's 80-column ceiling, appending would wrap it mid-phrase),
	// and group_move_test.go's detailFooterLine helper reads detailBody's
	// LAST non-empty line as "the footer legend" -- keeping the dialog's own
	// keys last leaves that helper, and every test built on it, meaning what
	// it always did.
	//
	// The main list footer (footerLegend) deliberately does NOT gain these
	// three keys: SPEC §11.3's fixed set is closed there, and SPEC.md is
	// read-only to this job -- see footerLegend's own doc comment.
	// R161/R162: canSwitchProfile/canPinResume's own refusal (rename.go's
	// case "P"/"c") sets m.attachError and returns without opening the
	// picker/lock chooser or writing any session state, on the theory that
	// mainView's own attachErrorLines already shows it -- but detailView
	// never falls through to mainView while m.detail is true (View's own
	// dispatch above), so that refusal was invisible the whole time the
	// dialog it was raised from stayed open. Shown here, inside the still
	// open detail body, exactly once, using the same bare "\n%s\n" shape
	// profileSwitchNote/pinNote already use for their own dialogs -- and
	// ABOVE the two footer legend lines below, never after them, so
	// group_move_test.go's detailFooterLine helper (which reads detailBody's
	// LAST non-empty line as "the footer legend") keeps meaning what it
	// always did.
	if m.attachError != "" {
		// R162/SPEC §11.4 (cure-01-01-2): every other in-dialog validation
		// note (profileSwitchNote, pinNote, renameNote, moveGroupNote, ...)
		// renders in the error token via each dialog's own colorWhole --
		// this refusal is no different, it was just plain fmt.Fprintf text
		// before this task. Pre-wrap with wrapDialogLines (the exact split
		// framedDialogScrollable itself performs on the finished body) and
		// colour each already-wrapped physical line individually, so no
		// colorToken span is ever split mid-escape by a LATER word-wrap
		// pass over this same text (wrapDialogLines is idempotent on a
		// line that already fits: stringWidth ignores the SGR bytes, so a
		// line this loop already sized to fit is passed through unchanged).
		b.WriteString("\n")
		for _, l := range m.wrapDialogLines(m.attachError) {
			b.WriteString(m.colorToken(theme.Error, l))
			b.WriteString("\n")
		}
	}
	b.WriteString("\n" + m.glyph("header cursor: c folds/unfolds its group · ← folds it · → unfolds it", "header cursor: c folds/unfolds its group - left folds it - right unfolds it") + "\n")
	b.WriteString(m.glyph("P switches permission profile · c changes resume mode · p toggles pinned · r renames · l edits launch inputs · g moves group · i or Esc closes detail", "P switches permission profile - c changes resume mode - p toggles pinned - r renames - l edits launch inputs - g moves group - i or Esc closes detail") + "\n")
}

// detailView renders detailBody inside framedDialogScrollable (task 078,
// requirement 39 residual): the WHOLE dialog scrolls uniformly via
// m.detailScroll (PgUp/PgDn, updateDetailView) once a session's fields --
// most of all a long Last message -- push it past the frame budget; no
// field (Last message included) gets its own truncation, line-count
// indicator, or other special-cased bound.
func (m Model) detailView() string {
	return m.framedDialogScrollable(m.detailBody(), m.detailScroll)
}

// renderCrashTail keeps a single crash-tail field readable even when the
// durable 200-line capture contains a full terminal of blank or noisy
// output -- distinct from task 078's whole-dialog PgUp/PgDn scrolling,
// which bounds the OVERALL detail view, not any one field. The stored
// artifact is unchanged; detail shows both ends and says exactly how much
// was omitted.
func (m Model) renderCrashTail(tail string) string {
	lines := strings.Split(strings.Trim(tail, "\n"), "\n")
	const maxLines = 8
	if len(lines) <= maxLines {
		return strings.Join(lines, "\n")
	}
	omitted := len(lines) - maxLines
	visible := append([]string(nil), lines[:maxLines/2]...)
	visible = append(visible, m.colorToken(theme.Dimmed, fmt.Sprintf(m.glyph("… %d lines omitted …", "... %d lines omitted ..."), omitted)))
	visible = append(visible, lines[len(lines)-maxLines/2:]...)
	return strings.Join(visible, "\n")
}

// detailField renders one `label: value` line shared by detailView,
// pinView and profileSwitchView (task 022, SPEC requirement 34): the label
// (including its trailing alignment spaces, exactly as it always rendered)
// in the `hint` token, the value in `text` — mirroring settings.go's own
// settingsRowSegment label/value split rather than inventing a second
// convention. Each half self-resets via colorToken, so plain concatenation
// is safe here: neither dialog composes these lines under a shared
// selection background the way the sidebar/settings rows do.
func (m Model) detailField(label, value string) string {
	return m.colorToken(theme.Hint, label) + m.colorToken(theme.Text, value)
}

// glyph selects the documented ASCII fallback for terminals where optional
// Unicode symbols are unwanted or unsuitable.
func (m Model) glyph(unicode, ascii string) string {
	if m.settings.ASCII {
		return ascii
	}
	return unicode
}

// relativeTime is intentionally based on the configured wall clock. A frozen
// DECK_CLOCK therefore keeps this rendered value stable while Clock.Elapsed
// remains monotonic for measurements and audit durations.
func (m Model) relativeTime(createdAt int64) string {
	age := m.relativeAge(createdAt)
	if age == "just now" {
		return age
	}
	return age + " ago"
}

// relativeAge is wall-clock-derived so verdict freshness remains honest and
// deterministic under DECK_CLOCK. A timestamp in the future is treated as new
// rather than rendering a misleading negative age.
func (m Model) relativeAge(at int64) string {
	now := time.Now()
	if m.settings.Clock != nil {
		now = m.settings.Clock.Now()
	}
	age := now.Sub(time.UnixMilli(at))
	if age < time.Minute {
		return "just now"
	}
	if age < time.Hour {
		return fmt.Sprintf("%dm", int(age/time.Minute))
	}
	if age < 24*time.Hour {
		return fmt.Sprintf("%dh", int(age/time.Hour))
	}
	return fmt.Sprintf("%dd", int(age/(24*time.Hour)))
}

// createProfileOptions is the values the create modal's Permission profile
// field cycles through. The Agent field instead cycles m.registry().Kinds(),
// so adding an adapter to the registry never requires an internal/tui edit
// (PRD requirement 1). createProfileOptions is the master ordering used only
// as defaultCreateProfile's own fallback ("safe") below; the actual offered
// set while the modal is open is narrowed per selected agent and per
// allow_yolo by createProfileOptionsFor (SPEC §5, task 017).
var createProfileOptions = []string{"safe", "plan", "edits", "yolo"}

// defaultCreateProfile is the Permission profile field's value when the
// create modal opens fresh (steer 017 item 2 / SPEC §5's yolo_default): it
// is "yolo" when config.toml's yolo_default is true AND yolo is actually
// offered for kind (i.e. allow_yolo is true and the adapter declares yolo
// support) -- yolo_default is inert otherwise, per the config key's own
// documented "inert unless allow_yolo" contract, so a stale yolo_default=
// true left over from a disabled deployment never surprises the operator
// with a modal that opens on an unavailable profile. Every other case falls
// back to createProfileOptionsFor's own narrowed list, options[0] ("safe"
// for every adapter today, since every Caps.Profiles declaration starts
// with "safe" -- internal/agent/claude.go, pi.go), exactly as the modal
// opened before this task existed.
func (m Model) defaultCreateProfile(kind string) string {
	options := m.createProfileOptionsFor(kind, m.settings.AllowYolo)
	if m.settings.YoloDefault && m.settings.AllowYolo && contains(options, "yolo") {
		return "yolo"
	}
	if len(options) == 0 {
		return createProfileOptions[0]
	}
	return options[0]
}

// degradedCreateProfile picks the value the Permission profile field falls
// back to when a profile the user explicitly cycled to is not available for
// the newly selected Agent (cycleCreateField's field 2). Whenever the
// adapter itself is the reason -- it does not declare that profile at all --
// the target is Caps.ResolveProfile's own resolved value: the same generic
// internal/agent call service.CreateAgent makes on every create, so this
// package never keeps a per-kind fallback table and an adapter that changes
// what it declares changes this in one place (SPEC §5's degrade-to-safe).
// options[0] covers the other case -- a profile the adapter DOES declare
// but config withholds (yolo without allow_yolo), where ResolveProfile has
// nothing to say because the capability is present and the gate is a
// deployment decision.
func (m Model) degradedCreateProfile(options []string) string {
	if caps, applicable := m.agentCapabilities(m.createAgent); applicable && !caps.SupportsProfile(m.createProfile) {
		if resolved, degraded, _ := caps.ResolveProfile(m.createAgent, m.createProfile); degraded && contains(options, resolved) {
			return resolved
		}
	}
	return options[0]
}

// createProfileDegradeNote is the sentence the create modal prints under the
// Permission profile row once an explicitly requested profile has been
// degraded because the selected agent does not support it (SPEC §5: codex
// and pi have no `plan`, and the UI must say so instead of silently
// showing a different profile than the one asked for). The wording is
// Caps.ResolveProfile's own reason string, re-derived from the adapter's
// declared capabilities on every render rather than copied into this
// package, so it cannot drift from what CreateAgent would have stored had
// the request reached it.
//
// Empty when nothing was explicitly requested, when the request is still
// the value showing, when the selected agent supports it, and for an agent
// with no notion of profiles at all (shell).
func (m Model) createProfileDegradeNote() string {
	requested := m.createProfileRequested
	if requested == "" || requested == m.createProfile {
		return ""
	}
	caps, applicable := m.agentCapabilities(m.createAgent)
	if !applicable || caps.SupportsProfile(requested) {
		return ""
	}
	_, degraded, reason := caps.ResolveProfile(m.createAgent, requested)
	if !degraded {
		return ""
	}
	return reason
}

// createProfileOptionsFor returns exactly the permission profiles the
// selected adapter declares (SPEC §5), narrowed further to exclude "yolo"
// when allowYolo is false so the config gate is honoured before yolo is
// even offered. shell has no notion of permission profiles at all
// (agentCapabilities reports !applicable): its field stays a single
// cosmetic "safe" value, per the existing shell-is-inert-to-profiles rule.
func (m Model) createProfileOptionsFor(kind string, allowYolo bool) []string {
	caps, applicable := m.agentCapabilities(kind)
	if !applicable {
		return []string{"safe"}
	}
	options := make([]string, 0, len(caps.Profiles))
	for _, profile := range caps.Profiles {
		if profile == "yolo" && !allowYolo {
			continue
		}
		options = append(options, profile)
	}
	if len(options) == 0 {
		options = []string{"safe"}
	}
	return options
}

const createFieldCount = 12

// createFieldIsText reports whether field accepts free-typed runes, as
// opposed to being a cycled selection (agent, permission profile, login
// shell) that only left/right/space change.
func createFieldIsText(field int) bool {
	switch field {
	case 0, 1, 4, 5, 6, 7, createFieldEventHookEvents:
		return true
	default:
		return false
	}
}

func cycleOption(options []string, current string, delta int) string {
	index := 0
	for i, option := range options {
		if option == current {
			index = i
			break
		}
	}
	index = (index + delta + len(options)) % len(options)
	return options[index]
}

// agentCapabilities returns the declared capabilities for kind, looked up
// in the model's agent registry, and whether a permission profile is even
// applicable to it. shell has no notion of permission profiles at all
// (SPEC §5/§8): its create field is present for consistency but never
// validated, so a shell session is never rejected for an "unsupported"
// profile that simply does not apply to it. An adapter that declares no
// profiles at all (shell) is treated as not applicable, exactly as the old
// hardcoded switch did.
func (m Model) agentCapabilities(kind string) (agent.Caps, bool) {
	adapter, ok := m.registry().Lookup(kind)
	if !ok {
		return agent.Caps{}, false
	}
	caps := adapter.Capabilities()
	return caps, len(caps.Profiles) > 0
}

// transcriptPathFor resolves the declared transcript path (task 109's
// agent.Adapter.TranscriptPaths) for session against the current
// process's own $HOME, exactly as expandCreateCWD/expandCWDDirForScan
// already resolve `~` elsewhere in this package -- never an inferred or
// guessed directory. ok is false whenever the adapter has no transcript
// convention at all (Capabilities().HasTranscript false, e.g. shell) or
// it does but none could be located for this session right now (missing
// HOME, missing project directory, no matching file) -- task 110's
// purge choice declines in every one of those cases rather than deleting
// anything.
//
// TranscriptInput.Env is filled in for exactly the keys the looked-up
// adapter's own Capabilities().TranscriptEnvKeys names, each resolved
// through resolveEnvKey (task 015, R121) -- the same server env ->
// config [env] -> session env precedence the `e` env editor shows,
// where the server-env layer is the SESSION'S OWN tmux server's actual
// global environment (tmux.Client.ServerEnvironment, `show-environment
// -g`) -- rather than read from this observing TUI process's own ambient
// environment, which can belong to a different session's override
// entirely, or simply differ from what the already-running server
// itself inherited when it started. This function names no key of its
// own and branches on no adapter kind: an adapter that declares no
// TranscriptEnvKeys (pi, shell) simply gets a nil/empty Env, and
// a future adapter with its own env-keyed convention needs no change
// here at all.
func (m Model) transcriptPathFor(session store.Session) (string, bool) {
	adapter, ok := m.registry().Lookup(session.Agent)
	if !ok {
		return "", false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	var env map[string]string
	if keys := adapter.Capabilities().TranscriptEnvKeys; len(keys) > 0 {
		ctx := context.Background()
		env = make(map[string]string, len(keys))
		for _, key := range keys {
			value, _ := m.resolveEnvKey(ctx, key, session)
			env[key] = value
		}
	}
	return adapter.TranscriptPaths(agent.TranscriptInput{
		Home:           home,
		CWD:            session.CWD,
		ConversationID: session.ConversationID,
		Env:            env,
	})
}

// markedSessions resolves task 112's `m` mark set into the actual
// store.Session values, walking m.visualOrder() -- the sidebar's own
// painted order -- rather than m.sessions index order or any range over
// the m.marked map itself (map iteration order is unspecified in Go,
// which would make a "batch" action's own effective order nondeterministic
// run to run). This is the ONE place the mark set is turned into a session
// list; x and dd both call this rather than re-walking m.sessions or
// m.marked themselves.
func (m Model) markedSessions() []store.Session {
	if len(m.marked) == 0 {
		return nil
	}
	var out []store.Session
	for _, c := range m.visualOrder() {
		idx, ok := c.SessionIndex()
		if !ok {
			continue
		}
		session := m.sessions[idx]
		if m.marked[session.ID] {
			out = append(out, session)
		}
	}
	return out
}

// bulkDeleteBatch resolves the batch the OPEN §9.2 bulk `dd` confirm
// actually operates on (task 019/R131 part 2 cure): m.bulkDeleteSessions,
// the explicit, already-complete member set
// settingsRouteGroupDeleteToBulkConfirm froze when a group's destructive
// "d" branch routed here -- archived members and anyone the active filter
// currently hides included -- when that field is non-nil, or
// m.markedSessions()'s ordinary mark-set resolution otherwise (an ordinary
// top-level dd never sets bulkDeleteSessions). bulkDeleteConfirmRegions
// (the prompt/list render) and updateBulkDeleteConfirm (the actual submit)
// are the only two callers, so the group's complete member set is read
// through this ONE seam and never re-filtered through the sidebar's
// current view a second time.
func (m Model) bulkDeleteBatch() []store.Session {
	if m.bulkDeleteSessions != nil {
		return m.bulkDeleteSessions
	}
	return m.markedSessions()
}

// groupMemberSessions resolves a group's COMPLETE persisted member set
// (task 019/R131 part 2 cure): every session, active OR archived, whose
// group_id equals groupID, read via store.ListSessionsIncludingArchived --
// never m.baseSessions (SPEC's default view, which excludes archived rows
// entirely, so an archived-only group would read as empty) and never
// m.sessions (that view further narrowed by whatever filter happens to be
// active, so a filtered-out member would silently drop off the batch).
// This is the ONE place R131's group-delete "d" reads membership from --
// the empty/non-empty decision, the "m" move loop, and the "d" branch's
// hand-off to the bulk dd path all need the same answer, or the confirm
// prompt and the actual batch could each see a different member count.
// Order is whatever ListSessionsIncludingArchived returns (created_at,
// id -- deterministic, same ordering ListSessions itself uses).
func (m Model) groupMemberSessions(ctx context.Context, groupID int64) ([]store.Session, error) {
	if m.store == nil {
		return nil, errors.New("no store is open")
	}
	all, err := m.store.ListSessionsIncludingArchived(ctx)
	if err != nil {
		return nil, err
	}
	var out []store.Session
	for _, s := range all {
		if s.GroupID != nil && *s.GroupID == groupID {
			out = append(out, s)
		}
	}
	return out, nil
}

// validateCreateFields checks the create modal's free-form fields (cwd,
// launch_args JSON, env pairs, and the selected permission profile) before
// any create call is attempted, returning a specific message for the first
// problem found and "" when the fields are acceptable. Name uniqueness and
// slug collisions are deliberately NOT checked here: those can only be
// known by the store at create time, and their specific messages already
// surface through the shellCreated error path (see createView).
//
// Retaining whatever the user typed is automatic here: this function never
// mutates m, so a non-empty result leaves every field exactly as typed.
func (m Model) validateCreateFields() string {
	if msg := m.validateCreateCWD(); msg != "" {
		return msg
	}
	if msg := m.validateCreateLaunchArgs(); msg != "" {
		return msg
	}
	if msg := m.validateCreateEnv(); msg != "" {
		return msg
	}
	if msg := m.validateCreateProfile(); msg != "" {
		return msg
	}
	return m.validateCreateEventKinds()
}

// validateCreateEventKinds is validateCreateFields' event-hook step: the
// session's own list may only name kinds of the offered set (SPEC §10.1).
func (m Model) validateCreateEventKinds() string {
	if _, err := parseEventKinds(m.createText(createFieldEventHookEvents)); err != nil {
		return err.Error()
	}
	return ""
}

// validateCreateCWD is validateCreateFields' working-directory step: the
// field must be non-empty and resolve to an existing directory.
func (m Model) validateCreateCWD() string {
	if strings.TrimSpace(m.createText(createFieldCWD)) == "" {
		return "working directory is required"
	}
	resolvedCWD, err := expandCreateCWD(m.createText(createFieldCWD))
	if err != nil {
		return err.Error()
	}
	info, err := os.Stat(resolvedCWD)
	if err != nil {
		return fmt.Sprintf("working directory %q does not exist", resolvedCWD)
	}
	if !info.IsDir() {
		return fmt.Sprintf("working directory %q is not a directory", resolvedCWD)
	}
	return ""
}

// validateCreateLaunchArgs is validateCreateFields' launch_args step: a
// non-blank field must parse as a JSON array of strings.
func (m Model) validateCreateLaunchArgs() string {
	if strings.TrimSpace(m.createText(createFieldLaunchArgs)) == "" {
		return ""
	}
	var args []string
	if err := json.Unmarshal([]byte(m.createText(createFieldLaunchArgs)), &args); err != nil {
		return "launch_args must be a JSON array of strings: " + err.Error()
	}
	return ""
}

// validateCreateEnv is validateCreateFields' env step: every non-blank
// comma-separated entry must be key=value with a non-blank key.
func (m Model) validateCreateEnv() string {
	if strings.TrimSpace(m.createText(createFieldEnv)) == "" {
		return ""
	}
	for _, entry := range strings.Split(m.createText(createFieldEnv), ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		key, _, ok := strings.Cut(entry, "=")
		if !ok || strings.TrimSpace(key) == "" {
			return fmt.Sprintf("env entry %q must be key=value", entry)
		}
	}
	return ""
}

// validateCreateProfile is validateCreateFields' permission-profile step:
// the agent must support the selected profile, and yolo needs allow_yolo.
func (m Model) validateCreateProfile() string {
	if caps, applicable := m.agentCapabilities(m.createAgent); applicable {
		if !caps.SupportsProfile(m.createProfile) {
			_, _, reason := caps.ResolveProfile(m.createAgent, m.createProfile)
			return "unsupported permission profile: " + reason
		}
	}
	if m.createProfile == "yolo" {
		if !m.settings.AllowYolo {
			return "yolo permission profile is not available: enable allow_yolo in config.toml"
		}
	}
	return ""
}

// cycleCreateCWDRecent implements the cwd field's second declared §11.7
// per-field key set (task 009, moved onto Ctrl+P/Ctrl+N by task 025):
// Ctrl+P/Ctrl+N cycle recents shell-history style. delta is +1 for
// "Ctrl+P" (older) and -1 for "Ctrl+N" (newer, eventually exiting the
// cycle back to whatever the field held before it started).
//
// The first "Ctrl+P" snapshots both the recent_cwds list itself (so it
// cannot change under a live cycle) and the field's pre-cycle editor (value,
// caret and offered flag) so "Ctrl+N" can restore it exactly
// once the cycle runs back past the most recent entry -- an untouched
// §11.7 prefill, or whatever the user had already typed, comes back
// exactly as it was rather than as a blank field or a stale recents[0]. A
// "Ctrl+N" with no cycle in progress, or a store with no history at all,
// is a no-op: there is nothing to cycle to.
func (m *Model) cycleCreateCWDRecent(delta int) {
	if m.createCWDRecentIndex < 0 {
		if delta <= 0 || m.store == nil {
			return
		}
		recents, err := m.store.RecentCwds(context.Background())
		if err != nil || len(recents) == 0 {
			return
		}
		m.createCWDRecents = recents
		m.createCWDPreCycleEdit = m.createEdits[createFieldCWD]
		m.createCWDRecentIndex = 0
		m.setCreateText(createFieldCWD, recents[0].Path)
		return
	}
	next := m.createCWDRecentIndex + delta
	if next < 0 {
		// Ran "Ctrl+N" back past the most recent entry: exit the cycle and
		// restore exactly what was there before the first "Ctrl+P".
		m.createEdits[createFieldCWD] = m.createCWDPreCycleEdit.Fit(m.createFieldWidth(createFieldCWD), m.createEditStyle(createFieldCWD))
		m.createCWDRecentIndex = -1
		return
	}
	if next >= len(m.createCWDRecents) {
		// "Ctrl+P" at the oldest entry stays there rather than wrapping --
		// shell history has an end, and wrapping back to recents[0] would
		// be indistinguishable on screen from having never moved.
		next = len(m.createCWDRecents) - 1
	}
	m.createCWDRecentIndex = next
	m.setCreateText(createFieldCWD, m.createCWDRecents[next].Path)
}

// prefillCreateCWD returns the value and "is an untouched prefill" flag the
// create modal's cwd field opens with (SPEC §11.7): the most recent
// recent_cwds entry (rendered with the "(last used)" label in
// createFieldRows) when the store has any history, otherwise the directory
// deck itself was started in. A store error or no history at all falls back
// to startCWD rather than leaving the field blank, matching every other
// best-effort recent_cwds read in this package (promoteRecentCwd's own
// swallowed error: §11.7 history is never load-bearing).
func (m Model) prefillCreateCWD() (value string, isRecent bool) {
	if m.store != nil {
		if recents, err := m.store.RecentCwds(context.Background()); err == nil && len(recents) > 0 {
			return recents[0].Path, true
		}
	}
	return m.startCWD, false
}

// expandCreateCWD expands a leading `~` or `~/...` in raw to the current
// user's home directory and returns the resolved absolute path, per SPEC
// §11.7's tilde-expansion rule (the minimum slice of it Phase 2b-2 owns:
// no recent_cwds, prefill, history cycling, ghost completion or tab —
// those stay in Phase 3). A bare `~otheruser` form is rejected with a
// stated reason rather than half-expanded, since resolving another user's
// home directory is out of scope. Inputs with no leading `~` are returned
// unchanged, preserving every existing relative/absolute-path behaviour.
func expandCreateCWD(raw string) (string, error) {
	if !strings.HasPrefix(raw, "~") {
		return raw, nil
	}
	if raw != "~" && !strings.HasPrefix(raw, "~/") {
		return "", fmt.Errorf("cannot expand %q: only your own home directory (~ or ~/...) is supported, not another user's", raw)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot expand %q: %w", raw, err)
	}
	if raw == "~" {
		return filepath.Abs(home)
	}
	return filepath.Abs(filepath.Join(home, strings.TrimPrefix(raw, "~/")))
}

// parseCreateLaunchArgs parses the create modal's launch_args field into the
// JSON array of strings service.AgentCreateInput expects. An empty field is
// simply no extra args, matching validateCreateFields' own "" is fine rule.
func parseCreateLaunchArgs(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var args []string
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return nil, fmt.Errorf("launch_args must be a JSON array of strings: %w", err)
	}
	return args, nil
}

// parseCreateEnv parses the create modal's comma-separated key=value env
// field into the map service.AgentCreateInput expects, mirroring the same
// splitting rule validateCreateFields already checked.
func parseCreateEnv(raw string) (map[string]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	env := make(map[string]string)
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		key, value, ok := strings.Cut(entry, "=")
		if !ok || strings.TrimSpace(key) == "" {
			return nil, fmt.Errorf("env entry %q must be key=value", entry)
		}
		env[strings.TrimSpace(key)] = value
	}
	return env, nil
}

func (m Model) updateCreate(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.createGroupNaming {
		return m.updateCreateGroupName(msg), nil
	}
	// The candidate list (task 012) only ever exists while field 1 (cwd)
	// is focused; leaving it any other way -- ↑/↓ away, cycling the
	// Agent/profile fields, anything applyDialogContract's own field
	// navigation does -- must not leave it open and stale for the next
	// time the user moves back onto this field.
	if m.createField != 1 {
		m.closeCreateCWDCandidates()
	}
	if m.createField == 1 {
		if m.updateCreateCWDKey(msg) {
			return m, nil
		}
	}
	if cmd, handled := applyDialogContract(msg, dialogContract{
		Fields: dialogFields{
			Count: createFieldCount,
			Index: &m.createField,
			Cycle: m.cycleCreateField,
			// On a text field left, right and space are the shared line
			// editor's (§11.4, §11.11); Cycle applies to selection fields only.
			TextFocused: func() bool { return createFieldIsText(m.createField) },
		},
		Cancel: func() { m.creating, m.createError = false, "" },
		Submit: m.submitCreate,
	}); handled {
		return m, cmd
	}
	if m.updateCreateExtraKey(msg) {
		return m, nil
	}
	return m.editCreateField(msg), nil
}

// updateCreateCWDKey is updateCreate's first pass while the cwd field (field 1)
// is focused: the tab-completion candidate list's own keys (task 012). It
// reports handled=false for every key the list does not claim, which then
// fall through to applyDialogContract exactly as before.
func (m *Model) updateCreateCWDKey(msg tea.KeyMsg) bool {
	switch msg.String() {
	case "tab":
		// §11.7's bash-completion-contract key (task 012), and (task 025,
		// SPEC §11.4) the ONLY thing tab ever does anywhere in this
		// dialog: "tab completes to the longest common prefix when that
		// advances the text, and otherwise lists the candidates for
		// selection". When there is nothing to do at all -- no directory
		// matches the segment, or the segment already names the one
		// candidate there is in full -- tabCompleteCreateCWD reports
		// false and tab is left UNHANDLED here: applyDialogContract below
		// no longer binds tab at all (field navigation moved to ↑/↓), so
		// falling out of this switch with no return means tab simply does
		// nothing and focus stays exactly where it was.
		if m.tabCompleteCreateCWD() {
			return true
		}
		return true
	case "esc", "enter", "up", "down":
		return m.updateCreateCWDCandidateKey(msg.String())
	}
	return false
}

// updateCreateCWDCandidateKey handles esc/enter/up/down while the cwd
// field's candidate list is open, and reports false (leaving the key to
// applyDialogContract) when it is not.
func (m *Model) updateCreateCWDCandidateKey(key string) bool {
	if len(m.createCWDCandidates) == 0 {
		return false
	}
	switch key {
	case "esc":
		// esc closes an open candidate list without changing the field
		// or the value, one step short of applyDialogContract's own esc
		// (cancel the whole modal) -- consumed here first so a user
		// backing out of the list is not also thrown out of the create
		// modal in the same keystroke.
		m.closeCreateCWDCandidates()
	case "enter":
		// enter selects the highlighted candidate into the field rather
		// than submitting the whole modal, one step short of
		// applyDialogContract's own enter -- exactly like esc above.
		m.acceptCWDCandidate(m.createCWDCandidates[m.createCWDCandidateIndex])
	case "up":
		// While the list is open, up/down move the highlighted entry
		// rather than moving the dialog's focused field or cycling
		// recent_cwds (Ctrl+P/Ctrl+N, below): the three per-field key sets
		// are mutually exclusive, same as the ghost/ambiguous-count/recent
		// labels already are.
		m.createCWDCandidateIndex = (m.createCWDCandidateIndex - 1 + len(m.createCWDCandidates)) % len(m.createCWDCandidates)
	case "down":
		m.createCWDCandidateIndex = (m.createCWDCandidateIndex + 1) % len(m.createCWDCandidates)
	}
	return true
}

// updateCreateExtraKey is updateCreate's pass over the keys applyDialogContract
// leaves alone: the Env reveal toggle, the cwd field's recent_cwds cycling and
// ghost acceptance, and PgUp/PgDn scrolling. handled=false hands the key on to
// the shared line editor.
func (m *Model) updateCreateExtraKey(msg tea.KeyMsg) bool {
	switch msg.String() {
	case "ctrl+r":
		// §6.4's explicit per-view reveal toggle for the Env field's
		// secret-shaped values (masked by default, back to masked on reopen).
		if m.createField == createFieldEnv {
			m.createEnvReveal = !m.createEnvReveal
			return true
		}
	case "ctrl+p", "ctrl+n", "end", "right":
		return m.updateCreateCWDFieldKey(msg.String())
	case "pgup":
		// Task 016: the create modal moved onto framedDialogScrollable
		// (its field set + candidate list + footer/error lines can wrap
		// well past the frame budget), so PgUp/PgDn now scroll it exactly
		// like the three no-fields overlays already do -- measured off
		// m.createBody(), the plain body, never the coloured one, so a
		// theme change can never move where a page boundary falls.
		m.createScroll = m.dialogScrollByPage(m.createScroll, m.createBody(), -1)
		return true
	case "pgdown":
		m.createScroll = m.dialogScrollByPage(m.createScroll, m.createBody(), 1)
		return true
	}
	return false
}

// updateCreateCWDFieldKey handles the keys that only mean something on the
// cwd field (field 1): Ctrl+P/Ctrl+N recent_cwds cycling and the ghost
// completion's acceptance keys. Every other field leaves them to the editor.
func (m *Model) updateCreateCWDFieldKey(key string) bool {
	if m.createField != 1 {
		return false
	}
	switch key {
	case "ctrl+p":
		// §11.7's second declared per-field key set on the cwd field (task
		// 009, moved off up/down onto Ctrl+P/Ctrl+N by task 025 once ↑/↓
		// became the dialog's own field-navigation keys): shell-history-style
		// cycling through recent_cwds, older with each press -- readline's
		// own "previous history" binding. Only field 1 (cwd) binds it --
		// every other field's Ctrl+P/Ctrl+N stays a no-op here.
		m.cycleCreateCWDRecent(1)
		return true
	case "ctrl+n":
		// readline's "next history": newer, eventually exiting the cycle
		// back to whatever the field held before it started.
		m.cycleCreateCWDRecent(-1)
		return true
	}
	// "end"/"right": the ghost completion's two declared acceptance keys
	// (task 010). Only field 1 (cwd) ever has a ghost, and only with the
	// caret at the end of the field (§11.7); with no ghost showing they are
	// §11.11's caret keys and nothing more, so they fall through to the
	// editor.
	return m.acceptCWDGhost()
}

// editCreateField hands a key to the shared line editor on a text field of the
// create modal and returns the resulting model.
func (m Model) editCreateField(msg tea.KeyMsg) Model {
	// Every editing key, a typed rune and a bracketed paste on a text field
	// belong to the shared line editor (§11.11): the cwd's prefill is an
	// offered value, so a printable key or a paste replaces it and a caret or
	// editing key accepts it and edits it in place. A key the editor does not
	// own is left alone, and a selection field has no editor at all.
	if field := m.createField; createFieldIsText(field) {
		before := m.createEdits[field]
		if isFieldCopyKey(msg) {
			return m.copyFieldText(before.Value(), field == createFieldEnv && m.createEnvMasked())
		}
		if field == createFieldName {
			msg = nameFieldKey(msg)
		}
		if edited, ok := before.Update(msg); ok {
			m.createEdits[field] = edited.Fit(m.createFieldWidth(field), m.createEditStyle(field))
			if field == 1 {
				m.createCWDEdited(before)
			}
		}
	}
	return m
}

// createCWDEdited is what an edit of the cwd field ends (task 009/012): a
// change to the text ends any recent_cwds up/down cycle in progress, since the
// field now holds what the user typed rather than a snapshot, and any open
// tab-completion list, whose segment no longer exists. A caret that has left
// the end of the field closes the list too: completion happens at the end of
// the field and only there (§11.7).
func (m *Model) createCWDEdited(before lineedit.Editor) {
	after := m.createEdits[createFieldCWD]
	if after.Value() != before.Value() {
		m.createCWDRecentIndex = -1
		m.closeCreateCWDCandidates()
		return
	}
	if after.Caret() != len(after.Value()) {
		m.closeCreateCWDCandidates()
	}
}

// submitCreate implements the create modal's enter (SPEC §11.4 submit): it
// validates, resolves the cwd, dispatches the right create call for the
// chosen agent, and reports every rejection in-dialog via m.createError,
// exactly as the dialog's own hand-written "enter" case used to before the
// shared §11.4 contract (dialogContract.Submit) took over dispatching the
// key itself.
func (m *Model) submitCreate() tea.Cmd {
	if msg := m.validateCreateFields(); msg != "" {
		m.createError = msg
		return nil
	}
	// validateCreateFields already proved this succeeds; the resolved,
	// absolute path (never the typed tilde) is what gets stored.
	resolvedCWD, err := expandCreateCWD(m.createText(createFieldCWD))
	if err != nil {
		m.createError = err.Error()
		return nil
	}
	name, nameSource := m.resolveCreateName(resolvedCWD)
	// validateCreateFields already proved the kinds parse.
	events, _ := parseEventKinds(m.createText(createFieldEventHookEvents))
	if m.createAgent != "shell" {
		if m.createAgentSession == nil {
			m.createError = "creating " + m.createAgent + " sessions is not available yet"
			return nil
		}
		launchArgs, err := parseCreateLaunchArgs(m.createText(createFieldLaunchArgs))
		if err != nil {
			m.createError = err.Error()
			return nil
		}
		env, err := parseCreateEnv(m.createText(createFieldEnv))
		if err != nil {
			m.createError = err.Error()
			return nil
		}
		input := service.AgentCreateInput{
			Name: name, NameSource: nameSource, CWD: resolvedCWD, Agent: m.createAgent,
			PermissionProfile: m.createProfile, LaunchArgs: launchArgs, Env: env,
			PreLaunch: m.createText(createFieldPreLaunch), LoginShell: m.createLoginShell, PostDestroy: m.createText(createFieldPostDestroy),
			GroupID: m.createGroupIDPointer(), EventHookEnabled: m.createEventHook.enabled(), EventHookEvents: events,
		}
		createAgentSession := m.groupedAgentCreate()
		return func() tea.Msg {
			session, err := createAgentSession(context.Background(), input)
			return shellCreated{session: session, err: err}
		}
	}
	if m.create == nil {
		m.createError = "shell creation is unavailable"
		return nil
	}
	cwd, create, preLaunch, postDestroy, groupID := resolvedCWD, m.groupedShellCreate(), m.createText(createFieldPreLaunch), m.createText(createFieldPostDestroy), m.createGroupIDPointer()
	hookEnabled := m.createEventHook.enabled()
	return func() tea.Msg {
		// The modal's Pre-launch field is offered (and validated) for every
		// agent, `shell` included, and SPEC §6.4's hook fires "on create" for
		// every pane deck launches -- so a shell create passes it through
		// rather than silently dropping what the user typed (task 038). Its
		// Post-destroy field (task 026) is passed through the same way, so a
		// shell session's own teardown hook can be set at create time exactly
		// as an agent session's can.
		session, err := create(context.Background(), service.ShellCreateInput{Name: name, NameSource: nameSource, CWD: cwd, PreLaunch: preLaunch, PostDestroy: postDestroy, GroupID: groupID, EventHookEnabled: hookEnabled, EventHookEvents: events})
		return shellCreated{session: session, err: err}
	}
}

// resolveCreateName implements SPEC.md:174-176's blank-name default (PRD
// requirement 6): a name the user actually typed (after trimming) is
// always used verbatim, exactly as before this task -- the default is only
// *derived*, never special, so it goes through the identical uniqueness
// path as any other name (the store's own UNIQUE constraint surfaces a
// collision on an explicitly typed name as "already exists", per
// validateCreateFields' doc comment). Only a blank field synthesises
// `<basename of cwd>-<MMDD-HHMM>` from m.settings.Clock (so a frozen
// DECK_CLOCK makes it deterministic, per SPEC.md:176) via
// service.DerivedSessionName (the rule `deck new` shares), then appends the smallest free `-2`, `-3`,
// ... suffix by checking the store's current names -- never failing the
// create outright on a collision, per SPEC.md:175 ("collisions append a
// suffix rather than failing the create"). SPEC.md:203-204's basename
// rule is a session-NAMING default, entirely independent of §11's manual
// group model (task 008, R128): group.go's group-key seam owns no
// basename derivation.
func (m *Model) resolveCreateName(resolvedCWD string) (name, nameSource string) {
	if trimmed := agent.StoredName(m.createText(createFieldName)); trimmed != "" {
		return trimmed, "user"
	}
	return m.deriveCreateName(resolvedCWD), "derived"
}

// deriveCreateName is the blank-name default's text: the name is recorded as
// `derived` provenance (R248) by resolveCreateName.
func (m *Model) deriveCreateName(resolvedCWD string) string {
	now := time.Now()
	if m.settings.Clock != nil {
		now = m.settings.Clock.Now()
	}
	taken := make(map[string]bool)
	if m.store != nil {
		if sessions, err := m.store.ListSessions(context.Background()); err == nil {
			for _, session := range sessions {
				taken[session.Name] = true
			}
		}
	}
	return service.DerivedSessionName(resolvedCWD, now, taken)
}

// cycleCreateField advances a selection-type field's value by delta; it is a
// no-op on the free-text fields.
func (m *Model) cycleCreateField(delta int) {
	switch m.createField {
	case 2:
		m.createAgent = cycleOption(m.createAvailableAgentKinds, m.createAgent, delta)
		// The value showing is now a deliberate cycle, not the remembered
		// one (task 024) -- clear the "(last used)" label regardless of
		// which way the cycle landed, even back on the original value,
		// exactly as createCWDLastUsed is cleared on the cwd field's first
		// edit rather than only on a value change.
		m.createAgentLastUsed = false
		// createProfileTouched (steer 017 item 2 / yolo_default): as long as
		// the user has not yet cycled the Permission profile field itself
		// (case 3 below), the value showing there is still "whatever the
		// default would pick for the currently selected agent", not a
		// deliberate choice -- so changing agent here must re-run
		// defaultCreateProfile for the NEW agent (SPEC §5/§6.5: yolo_default
		// should be visible once an agent that offers yolo is selected, not
		// only when it happens to be the very first agent defaultCreateAgent
		// picks, which is always "shell" and never offers yolo at all). Once
		// touched, the user's own explicit selection is never overridden by
		// an agent change; it only falls back to options[0] if the chosen
		// value becomes unavailable for the new agent, exactly as before.
		if !m.createProfileTouched {
			m.createProfile = m.defaultCreateProfile(m.createAgent)
			// Nothing was requested, so a later degrade note would have
			// nothing honest to report: this value is a default.
			m.createProfileRequested = ""
		} else if options := m.createProfileOptionsFor(m.createAgent, m.settings.AllowYolo); !contains(options, m.createProfile) {
			m.createProfile = m.degradedCreateProfile(options)
		}
	case 3:
		options := m.createProfileOptionsFor(m.createAgent, m.settings.AllowYolo)
		m.createProfile = cycleOption(options, m.createProfile, delta)
		m.createProfileTouched = true
		// This value is now an explicit request, which is what makes a
		// later degrade (an Agent change onto an adapter that does not
		// declare it) worth explaining rather than silently snapping.
		m.createProfileRequested = m.createProfile
	case 8:
		m.createLoginShell = !m.createLoginShell
	case createFieldEventHook:
		m.createEventHook = cycleEventHookMode(m.createEventHook, delta)
	case createFieldGroup:
		m.cycleCreateGroup(delta)
	}
}

// cycleCreateGroup steps the Group field by delta through its options.
func (m *Model) cycleCreateGroup(delta int) {
	options := m.createGroupCycleOptions()
	idx := 0
	for i, g := range options {
		if g.ID == m.createGroupID {
			idx = i
			break
		}
	}
	idx = (idx + delta + len(options)) % len(options)
	if options[idx].ID == newGroupOptionID {
		m.openCreateGroupName()
		return
	}
	m.createGroupID = options[idx].ID
	// The value showing is now a deliberate cycle, not the remembered
	// one -- clear the "(last used)" label regardless of which way the
	// cycle landed, even back on the original value, exactly as
	// createAgentLastUsed/createCWDLastUsed are cleared on their own
	// field's first edit.
	m.createGroupLastUsed = false
}

// contains reports whether options includes value.
func contains(options []string, value string) bool {
	for _, option := range options {
		if option == value {
			return true
		}
	}
	return false
}

// createCWDHelp prefixes the cwd field's usual one-line explanation with
// one of: "N matches — tab to list" (task 011, requirement 15) while raw's
// segment has several directory candidates and no ghost is shown at all
// (checked first, since it only ever applies while actively typing, which
// already means the field holds neither a prefill nor an in-progress
// recent_cwds cycle); "(last used)" (task 008) while the field still holds
// its untouched most-recent recent_cwds prefill; or "recent N/M" (task 009,
// SPEC §11.7's declared up/down per-field key set) while an up/down cycle
// through recent_cwds is in progress -- never more than one of the three
// at once, since starting a cycle or typing a fresh segment clears the
// others' flags. Each label is prefixed onto the field's short,
// constant-length help text rather than appended to the value itself: the
// value line's own width varies with the resolved path length, and
// framedDialog's word-wrap (task 030) can split a value-suffixed label
// across two rendered lines at an arbitrary point depending on that
// length, whereas a label prefixed to the help text never does. The plain
// directory-deck-started-in fallback (no history, not cycling, not
// ambiguous) carries no label at all.
// createCWDGhostSuffix is the cwd field's ghost completion (task 010) as
// the PLAIN trailing suffix of createCWDDisplayValue's value: non-empty
// only when a unique directory match exists AND the cwd field is actually
// focused -- "cursor at end of field" only means something while this
// field is the one being edited, so a ghost is never shown, and right/end
// never has anything to accept, on any OTHER field's rendering of this
// same row.
//
// It exists so the ghost's own colouring (task 1203 moved it off the
// sub-floor `dimmed` onto `hint`, which clears R84's 3.0:1 floor over
// theme.Selection on every built-in) can be applied where the frame is
// drawn (styledCreateBody, which asks this for the cwd row and colours
// exactly those trailing bytes) instead of inside the value itself:
// colouring it here baked SGR bytes into the string
// createFieldRows returns, which createBody then interpolated into the
// very body wrapDialogLines/dialogMaxScroll measure -- so an escape
// sequence counted as display width and moved where a page boundary fell,
// exactly what SPEC.md:1355 forbids.
func (m Model) createCWDGhostSuffix() string {
	if m.createField != 1 || !m.createCWDCaretAtEnd() {
		return ""
	}
	ghost, ok := createCWDGhostCompletion(m.createText(createFieldCWD))
	if !ok {
		return ""
	}
	return ghost
}

// createCWDDisplayValue is the cwd field's rendered value: the editor's
// view of the typed text plus its ghost completion -- see
// createCWDGhostSuffix for where the ghost's `hint` token is applied.
func (m Model) createCWDDisplayValue() string {
	return m.createFieldText(createFieldCWD) + m.createCWDGhostView()
}

// createCWDGhostView is the ghost as drawn: the caret sits on its first
// character, a reverse-video cell (§11.11), exactly where it would sit if the
// completion were already typed, so the ghost is never pushed along by a
// reversed blank between it and the text. It ends the row's value, and is ""
// whenever createCWDGhostSuffix is.
func (m Model) createCWDGhostView() string {
	ghost := m.createCWDGhostSuffix()
	if ghost == "" {
		return ""
	}
	first, rest := lineedit.FirstCluster(ghost)
	return "\x1b[7m" + first + "\x1b[27m" + rest
}

// createAgentHelp is the Agent field's help-text label (task 024,
// SPEC.md:1364-1367), mirroring createCWDHelp's "(last used)" prefix for
// the cwd field: prefixed onto the field's constant-length help rather
// than appended to the value, for the identical reason createCWDHelp gives
// -- the value's own width varies (with the registry's kind names) and
// framedDialog's word-wrap can split a value-suffixed label unpredictably.
func (m Model) createAgentHelp() string {
	help := "which coding agent adapter launches this session"
	if missing := m.createUnavailableAgentKinds(); len(missing) > 0 {
		help += "; not on PATH: " + strings.Join(missing, ", ")
	}
	if m.createAgentLastUsed {
		return "(last used) " + help
	}
	return help
}

// createUnavailableAgentKinds names the registered kinds the Agent field's
// left/right cycle does NOT offer -- m.registry().Kinds() minus the
// per-open available set (m.createAvailableAgentKinds when the "n"
// handler has already populated it, else m.computeAvailableAgentKinds()'s
// own fallback, mirroring pickCreateAgent's identical choice above) --
// preserving the registry's own order, so createAgentHelp can say why a
// kind the user might expect (e.g. from a previous install) is missing
// from the cycle instead of leaving it unexplained (task 008).
func (m Model) createUnavailableAgentKinds() []string {
	available := m.createAvailableAgentKinds
	if available == nil {
		available = m.computeAvailableAgentKinds()
	}
	var missing []string
	for _, k := range m.registry().Kinds() {
		if !contains(available, k) {
			missing = append(missing, k)
		}
	}
	return missing
}

func (m Model) createCWDHelp() string {
	help := "the session's cwd; must exist and be a directory; Ctrl+P/Ctrl+N cycles recent history; right/end completes a shown directory match"
	// Ambiguous-match counting (task 011, requirement 15) only applies
	// while this field is actually focused and being typed into, exactly
	// like createCWDDisplayValue's ghost: "the cursor is at end of field"
	// only means something during an edit of THIS field, so another
	// field's rendering of this same row never shows a stale count left
	// over from before the user tabbed away.
	if m.createField == 1 && m.createCWDCaretAtEnd() {
		if count, ok := createCWDAmbiguousMatchCount(m.createText(createFieldCWD)); ok {
			return fmt.Sprintf("%d matches \u2014 tab to list ", count) + help
		}
	}
	if m.createCWDRecentIndex >= 0 && len(m.createCWDRecents) > 0 {
		return fmt.Sprintf("recent %d/%d ", m.createCWDRecentIndex+1, len(m.createCWDRecents)) + help
	}
	if m.createCWDLastUsed && m.createEdits[createFieldCWD].Offered() {
		return "(last used) " + help
	}
	return help
}

// createNameReuseWarning reports the specific, in-dialog reason to show on
// the Name field before submit (PRD R77 / SPEC §11.4's "the dialog says so
// before it happens"): when the typed name (or its §3.2 slug) is currently
// held ONLY by a tombstoned row, submitting reuses it, and CreateSession's
// own tx-scoped reap (task 003, reapTombstonedHolderTx) silently removes
// that row -- events, files and all -- forfeiting its 60s undo as a side
// effect the user would otherwise only discover after the fact. "" means
// nothing to warn about: a blank field (resolveCreateName's synthesized
// default was never typed by the user, so it is not checked here), a name
// that is free, or one held by a LIVE or ARCHIVED row (those refuse the
// create outright instead -- store's own UNIQUE constraint / R78 -- so
// there is no undo at stake to warn about). A nil store (e.g. this Model
// used in a unit test with no backing store) is treated the same as
// "nothing to warn about" rather than a panic.
func (m Model) createNameReuseWarning() string {
	name := agent.StoredName(m.createText(createFieldName))
	if name == "" || m.store == nil {
		return ""
	}
	holders, err := m.store.TombstonedNameHolders(context.Background(), name)
	if err != nil || len(holders) == 0 {
		return ""
	}
	return "this name belongs to a deleted session; reuse discards its undo"
}

// createFieldRows describes the create modal's field set: label, current
// value renderer and a one-line explanation of what the field does. Keeping
// this as one table (rather than scattered Fprintf calls) is what lets a
// keyboard-only PTY test assert every label and its explanation are
// rendered together (task 015).
func (m Model) createFieldRows() []struct{ label, value, help string } {
	loginShell := "off"
	if m.createLoginShell {
		loginShell = "on"
	}
	profileOptions := m.createProfileOptionsFor(m.createAgent, m.settings.AllowYolo)
	profileValue := m.createProfile + " (left/right cycles: " + strings.Join(profileOptions, ", ") + ")"
	profileHelp := "how much the agent may do without asking; an unsupported profile degrades to safe"
	if !m.settings.AllowYolo {
		profileHelp += "; yolo is not offered because allow_yolo is not enabled in config.toml"
	}
	groupOptions := m.createGroupCycleOptions()
	groupNames := make([]string, 0, len(groupOptions))
	for _, g := range groupOptions {
		groupNames = append(groupNames, g.Name)
	}
	groupHelp := "which group this session belongs to; cycles alphabetically, default then " + newGroupOptionLabel + " last"
	if m.createGroupLastUsed {
		groupHelp = "(last used) " + groupHelp
	}
	return []struct{ label, value, help string }{
		{createFieldLabels[createFieldName], m.createFieldText(createFieldName), "the display name; also the source of the session's tmux slug"},
		{"Working directory", m.createCWDDisplayValue(), m.createCWDHelp()},
		{"Agent", m.createAgent + " (left/right cycles: " + strings.Join(m.createAvailableAgentKinds, ", ") + ")", m.createAgentHelp()},
		{"Permission profile", profileValue, profileHelp},
		{createFieldLabels[createFieldLaunchArgs], m.createFieldText(createFieldLaunchArgs), "extra arguments appended verbatim after the adapter's own argv"},
		{createFieldLabels[createFieldEnv], m.createFieldText(createFieldEnv), m.createEnvHelp()},
		{createFieldLabels[createFieldPreLaunch], m.createFieldText(createFieldPreLaunch), "a command run in the pane before the agent starts, e.g. to load secrets"},
		{createFieldLabels[createFieldPostDestroy], m.createFieldText(createFieldPostDestroy), "a command run after this session's own Archive or Delete durably succeeds; a non-zero exit or timeout never blocks teardown (fail-open)"},
		{"Login shell", loginShell + " (space toggles)", "makes captured_path advisory only (not applied): runs via $SHELL -lc instead of the agent argv, so the login shell sets PATH"},
		{createFieldLabels[createFieldEventHook], eventHookModeName(m.createEventHook) + " (left/right cycles: inherit, on, off)", "whether the event hook (event_hook) runs for this session; inherit follows event_hook_default"},
		{createFieldLabels[createFieldEventHookEvents], m.createFieldText(createFieldEventHookEvents), "kinds offered to the hook, e.g. waiting, error, ended; replaces the global list; empty inherits it, none offers nothing"},
		m.createGroupRow(groupNames, groupHelp),
	}
}

// createFieldMarker is the create modal's own ">"/"  " focus marker
// (task 016 split this out of createBody so styledCreateBody can build
// the identical plain label line it colours, without duplicating the
// marker literal in two places).
func (m Model) createFieldMarker(field int) string {
	if m.createField == field {
		return "> "
	}
	return "  "
}

// createBody builds the create modal's PLAIN, unstyled content -- byte
// for byte what createView rendered directly before task 016 added a
// themed rendering pass. It stays the one text scroll math measures
// (dialogScrollByPage in updateCreate's new pgup/pgdown cases, mirroring
// helpText/eventLogBody's own plain body passed to their PgUp/PgDn
// handlers) so a colour token this task adds can never move where a page
// boundary falls. styledCreateBody (below) is createView's only other
// caller, and never re-derives this structure independently -- both walk
// createFieldRows/createNameReuseWarning/createCWDCandidates in the same
// order, so the two can never drift into a different physical line count.
func (m Model) createBody() string {
	var b strings.Builder
	b.WriteString(m.createTitle() + "\n")
	for field, row := range m.createFieldRows() {
		fmt.Fprintf(&b, "%s%s\n    %s\n", m.createFieldLabel(field), row.value, row.help)
		if field == 0 {
			// The reuse warning (PRD R77 / SPEC §11.4) gets its own
			// dedicated line rather than being folded into the Name
			// row's own one-line explanation above: that explanation is
			// already long enough on its own that appending this to it
			// risks framedDialog's word-wrap splitting the warning's own
			// sentence across two physical lines at a point that varies
			// with dialogWidth, whereas a short, dedicated line stays
			// intact.
			if warning := m.createNameReuseWarning(); warning != "" {
				fmt.Fprintf(&b, "    %s\n", warning)
			}
		}
		if field == 3 {
			// The degrade sentence gets its own dedicated line for exactly
			// the reason the name-reuse warning above does: folding it into
			// the Permission profile row's already long one-line help would
			// leave framedDialog's word-wrap splitting it at a point that
			// varies with dialogWidth.
			if note := m.createProfileDegradeNote(); note != "" {
				fmt.Fprintf(&b, "    %s\n", note)
			}
		}
	}
	m.writeCreateCandidates(&b)
	b.WriteString(m.createFooterLine() + "\n")
	m.writeCreateError(&b)
	return b.String()
}

func (m Model) createTitle() string {
	if m.createAgent == "shell" {
		return "Create shell session"
	}
	return "Create session"
}

// writeCreateCandidates lists the cwd field's tab-completion candidates, if
// any are open.
func (m Model) writeCreateCandidates(b *strings.Builder) {
	if len(m.createCWDCandidates) == 0 {
		return
	}
	// task 012's tab-completion listing branch: rendered directly under
	// the field set (not buried in the one-line help text, unlike
	// "N matches" -- an actually navigable list needs its own lines) so
	// a scenario can assert both the candidate set and which one is
	// highlighted.
	b.WriteString("  candidates (up/down selects, enter or tab accepts, esc closes):\n")
	for i, name := range m.createCWDCandidates {
		marker := "    "
		if i == m.createCWDCandidateIndex {
			marker = "  > "
		}
		fmt.Fprintf(b, "%s%s/\n", marker, name)
	}
}

// writeCreateError appends the create modal's failure line, if there is one.
func (m Model) writeCreateError(b *strings.Builder) {
	if m.createError == "" {
		return
	}
	if strings.Contains(m.createError, "collides with existing slug") {
		b.WriteString("Cannot create session: name collides with existing slug.\n")
		return
	}
	fmt.Fprintf(b, "Cannot create session: %s\n", m.createError)
}

// createFooterKeyTokens is the create modal's footer legend vocabulary
// (task 016), mirroring help_style.go's helpKeycapTokens one section
// down: the leading token of each " · "-separated entry in createBody's
// own footer line ("↑/↓ field · Left/Right/Space cycles ·
// Enter submits · Esc cancels"), used only to decide which already-
// wrapped word gets theme.Key instead of theme.Hint -- see
// styledCreateBody's colorFooterLine for why this runs word-by-word on
// the PLAIN, already-wrapped line rather than colouring before wrapping.
var createFooterKeyTokens = map[string]bool{
	"\u2191/\u2193":    true,
	"Left/Right/Space": true,
	"Enter":            true,
	"Esc":              true,
}

// renderCreateRowSegments composes segs onto one already-wrapped physical
// line (task 016): a plain colorToken call per segment for an unfocused
// row (each self-resetting, exactly like every other themed line
// styledCreateBody builds), or -- for the one row m.createField currently
// names -- SPEC.md:1355's "focused field carrying the same selection
// treatment a selected list row does": composed through
// settingsRenderRowOpen (settings.go), which opens each segment's own
// foreground colour but never closes it, wrapped in exactly one
// bgColorToken(theme.Selection, ...) reset at the very end. A per-segment
// colorToken reset would double as clearing that outer background the
// instant the first segment's own text ended (foregroundSGR's own doc
// comment on theme_color.go), which is why a focused row cannot reuse the
// unfocused branch's plain per-segment colorToken calls.
func (m Model) renderCreateRowSegments(focused bool, segs []settingsRowSegment) string {
	if focused {
		return m.bgColorToken(theme.Selection, m.settingsRenderRowOpen(segs))
	}
	var b strings.Builder
	for _, s := range segs {
		b.WriteString(m.colorToken(s.Tok, s.Text))
	}
	return b.String()
}

// renderCreateGhost draws the cwd ghost completion, SPEC §11.7's "theme's
// `dimmed` token". It is deliberately not composed over `selection` with the
// rest of the focused row: `dimmed` is below R84's 3.0:1 floor against
// `selection` on cobalt, empire and parchment, so the band ends where the
// ghost begins and the ghost sits on `surface`, the dialog interior that
// internal/theme holds `dimmed` to the floor against on every built-in
// (dimmed/surface, hex and 16-colour). The caret SGR the ghost carries
// (createCWDGhostView, §11.11) is inside the text and survives. "" draws "".
func (m Model) renderCreateGhost(ghost string) string {
	if ghost == "" {
		return ""
	}
	return m.bgColorToken(theme.Surface, m.colorToken(theme.Dimmed, ghost))
}

// styledCreateBody re-derives createBody's exact structure -- same field
// loop, same reuse-warning/candidate/footer/error branches, in the same
// order -- but colours each finished PHYSICAL line rather than the
// logical one: every call below wraps a plain (uncoloured) string via
// wrap (m.wrapDialogLines) FIRST, and only ever colours the strings that
// call already returned. A colour token this task adds can therefore
// never straddle a word-wrap boundary wrapDialogLines hasn't drawn yet --
// the failure mode SPEC.md:1355's "colour is applied where the frame is
// drawn and never baked into the strings the model holds" warns against,
// and the reason createBody above stays the one plain body every scroll
// measurement uses. Token mapping is SPEC.md:1355 verbatim: the title in
// `title`, a field's label in `hint` and its value in `text`, its help in
// `dimmed`, the footer legend's keys in `key`, a validation message in
// `error`, and the focused field in `selection` (renderCreateRowSegments).
// The one-line reuse warning (R77) is not itself a validation message --
// it renders before any submit is attempted -- so it takes `dimmed`,
// matching every other inline explanatory caveat in this dialog.
func (m Model) styledCreateBody() string {
	w := &styledCreateWriter{m: m}

	title := "Create session"
	if m.createAgent == "shell" {
		title = "Create shell session"
	}
	w.colorWhole(theme.Title, title)

	w.fieldRows()
	w.candidateLines()
	w.colorFooterLine(m.createFooterLine())
	w.errorLines()
	return strings.Join(w.out, "\n")
}

// styledCreateWriter accumulates styledCreateBody's coloured physical lines.
// It is a value copy of the Model it renders (never mutated), so it carries
// exactly what the closures in the pre-split styledCreateBody captured.
type styledCreateWriter struct {
	m   Model
	out []string
}

func (w *styledCreateWriter) wrap(line string) []string {
	return w.m.wrapDialogLines(line)
}

func (w *styledCreateWriter) colorWhole(tok theme.Token, line string) {
	for _, l := range w.wrap(line) {
		w.out = append(w.out, w.m.colorToken(tok, l))
	}
}

// fieldRows renders every field row, its help line and the per-field notes
// (name-reuse warning under field 0, profile degrade note under field 3).
func (w *styledCreateWriter) fieldRows() {
	m := w.m
	for field, row := range m.createFieldRows() {
		labelPrefix := m.createFieldLabel(field)
		// Field 1 is the cwd row (createFieldRows' own order): the one row
		// whose value can end in a ghost completion rather than typed text.
		ghost := ""
		if field == 1 {
			ghost = m.createCWDGhostView()
		}
		w.colorLabelValue(labelPrefix, labelPrefix+row.value, ghost, field == m.createField)
		w.colorWhole(theme.Dimmed, "    "+row.help)
		if field == 0 {
			if warning := m.createNameReuseWarning(); warning != "" {
				w.colorWhole(theme.Dimmed, "    "+warning)
			}
		}
		if field == 3 {
			// createBody's own dedicated degrade line, coloured like the
			// name-reuse warning it mirrors (both are explanatory prose
			// about a field's value, not an error that blocked a submit --
			// createError below is what carries those).
			if note := m.createProfileDegradeNote(); note != "" {
				w.colorWhole(theme.Dimmed, "    "+note)
			}
		}
	}
}

// candidateLines renders the open tab-completion candidate list, if any.
func (w *styledCreateWriter) candidateLines() {
	m := w.m
	if len(m.createCWDCandidates) == 0 {
		return
	}
	w.colorWhole(theme.Hint, "  candidates (up/down selects, enter or tab accepts, esc closes):")
	for i, name := range m.createCWDCandidates {
		marker := "    "
		if i == m.createCWDCandidateIndex {
			marker = "  > "
		}
		w.colorWhole(theme.Text, marker+name+"/")
	}
}

// errorLines renders the validation message, if any.
func (w *styledCreateWriter) errorLines() {
	m := w.m
	if m.createError == "" {
		return
	}
	if strings.Contains(m.createError, "collides with existing slug") {
		w.colorWhole(theme.Error, "Cannot create session: name collides with existing slug.")
	} else {
		w.colorWhole(theme.Error, "Cannot create session: "+m.createError)
	}
}

// colorLabelValue colours one field row's already-wrapped label/value
// line. ghost is the plain trailing suffix of plainLine that is a ghost
// completion rather than typed text (createCWDGhostSuffix; "" for every
// row but the focused cwd one): those bytes take `dimmed` while the typed
// part keeps `text`, which is how the ghost stays visibly provisional
// now that the suffix itself reaches here uncoloured. The ghost's token
// is `dimmed`, as SPEC §11.7 specifies. `dimmed` is below R84's 3.0:1
// floor against theme.Selection on cobalt/empire/parchment, so
// renderCreateGhost does not compose the ghost over Selection: the
// selection band ends at the ghost, which is drawn on theme.Surface,
// where internal/theme holds dimmed to the floor on every built-in.
func (w *styledCreateWriter) colorLabelValue(labelPrefix, plainLine, ghost string, focused bool) {
	lines := w.wrap(plainLine)
	ghostSpan := ghostSpans(lines, ghost)
	for i, l := range lines {
		w.out = append(w.out, w.labelValueLine(labelPrefix, l, ghostSpan[i], focused))
	}
}

// ghostSpans returns, per physical line, how many TRAILING bytes of that line
// belong to the ghost. Walking the physical lines backwards, consuming the
// ghost from its own end, attributes it correctly even when wrapping splits it
// across two lines. A line whose tail does not match the ghost's remaining
// tail byte for byte (wrapping dropped a space at the break) stops the walk
// instead of guessing: the affected line then renders wholly as `text`, never
// as a mis-aligned colour span.
func ghostSpans(lines []string, ghost string) []int {
	ghostSpan := make([]int, len(lines))
	for i, rem := len(lines)-1, ghost; i >= 0 && rem != ""; i-- {
		n := len(rem)
		if n > len(lines[i]) {
			n = len(lines[i])
		}
		if !strings.HasSuffix(lines[i], rem[len(rem)-n:]) {
			break
		}
		ghostSpan[i] = n
		rem = rem[:len(rem)-n]
	}
	return ghostSpan
}

// labelValueLine renders one physical line of a field row, whose last n bytes
// are the ghost completion.
func (w *styledCreateWriter) labelValueLine(labelPrefix, l string, n int, focused bool) string {
	var segs []settingsRowSegment
	value := l
	if strings.HasPrefix(l, labelPrefix) {
		segs = append(segs, settingsRowSegment{Text: labelPrefix, Tok: theme.Hint})
		value = strings.TrimPrefix(l, labelPrefix)
	}
	// Otherwise this is a physical continuation line (the value
	// overflowed onto its own line): no label prefix left to split
	// out, so the whole line is the value's own overflow.
	if n > len(value) {
		n = len(value)
	}
	if typed := value[:len(value)-n]; typed != "" {
		segs = append(segs, settingsRowSegment{Text: typed, Tok: theme.Text})
	}
	ghostText := value[len(value)-n:]
	if len(segs) == 0 && ghostText == "" {
		segs = []settingsRowSegment{{Text: l, Tok: theme.Text}}
	}
	// The ghost is NOT a segment of the focused row's selection
	// band: see renderCreateGhost.
	var rendered string
	if len(segs) > 0 {
		rendered = w.m.renderCreateRowSegments(focused, segs)
	}
	return rendered + w.m.renderCreateGhost(ghostText)
}

// colorFooterLine colours createBody's already-wrapped footer legend
// line word by word (never before wrap: see styledCreateBody's own doc
// comment) -- safe because every createFooterKeyTokens entry and its
// one-word meaning ("↑/↓ field", "Enter submits", ...) is
// exactly two whitespace-delimited words, so no colour span this adds
// ever covers more than one word, and rejoining strings.Fields' output
// with single spaces reproduces createBody's own single-space-and-
// " · "-separated layout exactly.
func (w *styledCreateWriter) colorFooterLine(line string) {
	for _, l := range w.wrap(line) {
		fields := strings.Fields(l)
		for i, f := range fields {
			if createFooterKeyTokens[f] {
				fields[i] = w.m.colorToken(theme.Key, f)
			} else {
				fields[i] = w.m.colorToken(theme.Hint, f)
			}
		}
		w.out = append(w.out, strings.Join(fields, " "))
	}
}

// createView renders the create modal through framedDialogScrollable
// (task 016) rather than the unbounded framedDialog: its own field set
// alone already reaches 29 lines untouched (framedDialogScrollable's doc
// comment), well past an 80x24 frame's budget, and this task's theming
// pass adds no new content but must not regress that -- PgUp/PgDn
// (updateCreate) scroll m.createScroll so the submit line stays reachable
// instead of ever silently truncated off the bottom.
//
// A rejection is the one case that must not wait for a manual PgDn: every
// existing validation/collision test in this package (predating this
// task, e.g. create_validation_test.go) submits, then reads createView's
// OWN string for the rejection reason with no scroll keystroke in
// between -- exactly the SPEC.md requirement-15 contract ("names the
// specific problem in-dialog"). So whenever an error is set and the user
// has not already scrolled away from the top (m.createScroll == 0, its
// value the instant `n`/submit opened or last redrew this dialog), the
// view scrolls itself to the bottom -- where every error/collision line
// this file ever appends always lands, since createBody appends them
// last -- rather than requiring a page-down to see why the submit
// failed. A user who has already scrolled elsewhere keeps their own
// position; this only ever overrides the untouched default.
func (m Model) createView() string {
	scroll := m.createScroll
	if m.createError != "" && scroll == 0 {
		scroll = m.dialogMaxScroll(m.createBody())
	}
	return m.framedDialogScrollable(m.styledCreateBody(), scroll)
}

// helpView renders the `?` help overlay (SPEC requirement 16: bordered like
// every other panel/dialog/overlay). It is a Model method rather than a
// free function so it can reuse framedDialog's box-drawing without
// duplicating boxGlyphs/ASCII-fallback logic here. Task 078 (requirement
// 39 residual): the overlay is height-bounded via framedDialogScrollable
// rather than framedDialog -- helpText alone wraps to 379 lines at 80x24
// (task 014's re-measurement after R73's added lines), far
// past the frame budget -- with m.helpScroll (PgUp/PgDn a page,
// up/down/j/k and the wheel a line; updateHelpView, R73)
// selecting the visible window instead of ever truncating content away.
// Task 082 (steer 005 item 2): the rendered body is styledHelpText, not
// the bare helpText -- see help_style.go's own doc comment for why the
// colouring lives here and never touches helpText itself.
func (m Model) helpView() string {
	return m.framedDialogScrollable(m.styledHelpText(), m.helpScroll)
}

// updateHelpView handles every key while the `?` help overlay is open
// (task 078). It is dispatched ahead of the list-mode switch exactly like
// updateDetailView/updateEventLog, which is why those two, and every
// `!m.help` guard still scattered through that switch, now only ever see
// m.help == false: PgUp/PgDn scroll the overlay's own window by a page
// and up/down (with their j/k sidebar aliases) by a single line (R73,
// issue #7); q/Ctrl+C
// still quit (matching the help text's own unconditional "q or Ctrl+C
// quit deck", not "while help is closed"); esc and a second ? both close
// it, esc also clearing the mark set exactly like the top-level esc case
// this replaces for m.help already did. Every other key is a no-op, same
// as the `!m.help` guards already made it.
func (m Model) updateHelpView(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if cmd, handled := applyDialogContract(msg, dialogContract{Cancel: func() {
		m.help = false
		m.detail = false
		m.marked = nil
	}}); handled {
		return m, cmd
	}
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "?":
		m.help = false
	case "pgup":
		m.helpScroll = m.dialogScrollByPage(m.helpScroll, m.helpBody(), -1)
	case "pgdown":
		m.helpScroll = m.dialogScrollByPage(m.helpScroll, m.helpBody(), 1)
	case "up", "k":
		// R73 (issue #7): the arrows and their sidebar aliases scroll by
		// ONE line, never a second PgUp/PgDn.
		m.helpScroll = m.dialogScrollByLines(m.helpScroll, m.helpBody(), -1)
	case "down", "j":
		m.helpScroll = m.dialogScrollByLines(m.helpScroll, m.helpBody(), 1)
	}
	return m, nil
}

func helpText(ascii bool) string {
	return helpTextFor(ascii, false)
}

// helpBody is the `?` overlay's text for this model: helpText plus, with the
// bookmarks setting on, the bookmark keys (R277); nothing about bookmarks
// appears while it is off.
func (m Model) helpBody() string {
	text := helpTextFor(m.settings.ASCII, m.settings.Bookmarks)
	if m.updateOffered() {
		text = strings.Replace(text, bookmarkHelpAnchor, updateHelpLines+bookmarkHelpAnchor, 1)
	}
	return text
}

func helpTextFor(ascii, bookmarks bool) string {
	text := helpTextBase(ascii)
	if !bookmarks {
		return text
	}
	return strings.Replace(text, bookmarkHelpAnchor, bookmarkHelpLines+bookmarkHelpAnchor, 1)
}

func helpTextBase(ascii bool) string {
	text := `deck help

Keys
  ↑/↓ or j/k select a session; as the selection settles (coalesced
    against DECK_PREVIEW_MS, not once per row while a key is held),
    deck also fits the newly selected session's window to the preview
    panel -- [ui] preview_fit, on by default -- the same cost ↵ below
    pays at entry: a SIGWINCH, and scrollback consumed faster while the
    window is narrower than usual. Skipped below the interactive floor
    (never resizes into a box too cramped to be worth it, and never
    enters interactive mode as a side effect); best-effort, so a session
    an attached client is also watching simply keeps that client's own
    size the next time it redraws. preview_fit = false turns this off
    and leaves a session cropped bottom-left instead. While ? help, E the
    event log or i the detail view covers the list, these same keys
    instead scroll that overlay's own content by exactly one line per
    press, leaving the session selection where it was
  PgUp/PgDn page up/down through the list, one page at a time; while ?
    help, E the event log or i the detail view covers the list, the
    same keys instead page that overlay's own content once it grows
    taller than the frame -- a whole page per press, so consecutive
    pages share no line; ↑/↓ or j/k there move one line at a time, and
    with mouse reporting on a wheel notch over the overlay does the same
  ↵ enter interactive mode on the selected running session: keystrokes
    forward to its live pane exactly as a real attached client's would,
    until Ctrl+Q leaves and returns the terminal to this list; entering
    resizes the agent's window to fit the preview panel, and output the
    agent produces while that window is narrower than its usual size
    consumes its own scrollback faster than the same output would at
    full width; while interactive, a wheel notch or Shift+PgUp/PgDn
    scrolls this bounded, deck-owned scrollback of the fitted view --
    seeded on entry from the pane's own tmux history where it has any,
    then grown from what the pane prints -- unless the pane's program
    tracks the mouse (less, btop, an agent's full-screen renderer), in
    which case a wheel notch is forwarded to it as the pane cell under
    the pointer, the way tmux does under mouse on, and Shift+wheel
    still scrolls the scrollback;
    a wheel notch over the sidebar instead scrolls the list,
    without leaving interactive mode or resizing anything (see Mouse
    below), exactly as it does outside interactive mode;
    a full-screen app (editor, pager, agent TUI) sits on the
    alternate screen, which keeps no history, so its preview starts
    with none; typing snaps the view back to the live bottom;
    alt+u / alt+Shift+U here switch to the next / previous unseen one
  F force-enter interactive mode on the selected session, stealing it from
    any client already attached to it and claiming ownership over a
    live holder of the window's claim instead of standing down for one --
    the two refusals ↵ itself still respects that F exists to skip; every
    other refusal ↵ has (the 7-row floor, no-width squeeze, a stopped
    session, no live pane) still applies
  a attach the selected running session (full-screen, like Ctrl+Q never
    happened -- ↵ enters interactive mode instead)
  Y acknowledge the selected waiting/error session, clear its unseen marker
  n create a session (shell, or an agent: claude or pi); once the new
    session's pane is live, deck enters interactive mode on it exactly
    as ↵ would, refusals included -- [ui] attach_on_new, on by
    default; any key or click before then cancels it, and
    attach_on_new = false only selects the new session; in the modal's
    Env field secret-shaped values are masked (SPEC §6.4) and Ctrl+R
    reveals them, back to masked each time the modal opens
  x kill the selected running session; a toast naming undo stays visible
    for DECK_UNDO_MS afterward
  u undo the most recent x within its DECK_UNDO_MS window: resumes that
    session with its own resume argv, exactly like r; once the window has
    expired, or nothing has been killed since the last undo, it does nothing
  dd delete the selected session: the first d shows a pending indicator and
    changes nothing; Esc or any other key cancels it; the second d opens a
    confirm dialog naming what survives -- the conversation and its working
    directory are never touched; the dialog also offers a non-default
    purge choice naming the exact transcript path it will delete, or
    declining when the agent has none to locate; Enter kills the live pane
    (if any) and tombstones the row, which disappears from the list
    immediately; a toast naming undo stays visible for DECK_DELETE_GRACE_MS
    afterward -- u within that window restores the row (deleted_at
    cleared, back in the list); once the window expires the row is reaped
    and u does nothing
  A archive the selected session, hidden from the default list from then
    on: a confirm dialog opens first, naming the session -- and, on a row
    that is not stopped, saying that confirming does "kill and archive" as
    a single action rather than refusing the keypress the way x refuses an
    already-stopped row; nothing is written until you confirm;
    archived_at is a flag, never a status, so the row keeps whatever status
    it had; U below is the way back
  U unarchive the selected archived row: clears archived_at so the row
    returns to the default list, keeping whatever status it had (a session
    killed on its way into the archive comes back stopped -- r resumes it
    as a separate step). Reachable from inside the / filter's results,
    which is where an archived row is found in the first place: type enough
    of its name to surface it, Enter to keep the filter applied, then U
  m toggle a mark on the selected session (kept by session id, so it
    survives a re-sort or re-group); with the mark set non-empty, x and dd
    act on the whole batch instead of just the selected row, and ONE u
    restores the entire batch in one action; the marks clear on that
    action and on Esc
  p toggle the pin on the selected session: pinned rows sort first within
    their own group, above waiting/error, under every sort order, marked
    with ✦ before the name; p again unpins it, no dialog and no confirm;
    with the mark set non-empty, p acts on the whole set instead of just
    the selected row -- unpinning it when every marked row is already
    pinned, pinning it otherwise -- and does not clear the marks
  r resume the selected stopped session with its own agent argv (never
    --continue or "most recent"); resumed agents read "starting · awaiting
    signal" until a hook or sampled probe reports ready, while live shells
    become "running" on reconciliation; a client that loses the launch-lease
    race sees "starting elsewhere" instead of an error; with
    [ui] attach_on_resume on (off by default) a successful r, or R below,
    then enters interactive mode on the session once its pane is live,
    exactly as n does under attach_on_new
  R restart the selected non-stopped session: kills its live pane if one
    exists and relaunches it with the same resume argv and conversation id
    (never a fresh conversation); this is the only action that applies a
    pending env↻ edit to the new pane and clears env↻ once it is up
  i toggle detail view for the selected session; r inside it renames the
    session's display name only -- the tmux session keeps its own name
    (deck_<slug>), never renamed, so a rename can never move or disturb a
    live pane's identity; g inside it opens a picker that moves the session
    to a different group (or back to default), left/right cycles the
    candidate, Enter confirms; P switch the permission profile of the
    selected session, reachable only from inside detail; only takes
    effect on the next launch or resume ("restart to apply"), never the
    live pane; c inside detail changes the resume mode to lock onto the
    selected session's own conversation id so future resumes always reuse it,
    or launches a one-shot fresh conversation (reverts to normal auto-resume
    afterward, it does not stay locked or cleared), reachable only from
    inside detail
  e open the env editor for the selected session: every key deck resolved a
    layer for, its effective value, and which layer won -- server env,
    captured_path, config [env] or session env (SPEC §6.1/§6.3); j/k select
    a key, Enter edits its value, typing then Enter saves it into the
    session's own env and marks it env-dirty until a later restart picks
    it up; the save mirrors into tmux's own environment for future panes,
    never into whatever the pane's already-running process started with;
    secret-shaped keys mask by default (§6.4); r toggles reveal, resets on
    reopen; Esc cancels an edit in progress, or closes the dialog otherwise
  E open/close the event log: every recorded event across every session --
    kind, reason, a bounded payload -- newest first; a payload's
    secret-shaped values mask the same way the env editor's do; Esc closes
  / filter the list by name, group or cwd, incrementally as you type;
    Enter keeps the filter applied and returns the keymap to the (now
    narrowed) list, Esc clears it back to the full list; this is also the
    only route to an archived session (A), which is hidden from the
    default list entirely -- type enough of its name, group or cwd to
    match it and it appears like any other row, and U there unarchives it
  space move to the next session needing attention (waiting or error),
    wrapping around; does nothing when nothing needs attention and never
    changes any session's status
  alt+u / alt+Shift+U move to the next / previous unseen session (the ◆
    marker), wrapping around; landing views the row but moves no row and
    acknowledges nothing; a one-line message when nothing is unseen
  c / ←/→ toggle (c), fold (←) or unfold (→) the group whose header is
    under the cursor -- from a session row, that row's own group
  g / G jump to the first / last visible row
  , open/close settings (edit config.toml's keys); Esc closes, prompting to
    discard if there are unsaved changes
  t open/close the theme picker; previews live on the real session list,
    Enter selects, Esc reverts byte-for-byte
  | cycle the layout mode: auto → side-by-side → stacked → collapsed →
    auto; a chosen mode is pinned regardless of terminal width until you
    cycle again or the terminal cannot hold its floors, when deck falls
    back to auto without forgetting the pin
  < / > shrink/grow the sidebar by one column
  ? open/close help; Esc closes help
  q or Ctrl+C quit deck

Create dialog fields
  Name                the display name; also the source of the tmux slug
  Working directory    the session's cwd; must exist and be a directory
  Agent               shell, claude, or pi; which adapter launches it
  Permission profile  how much the agent may do without asking (safe, plan,
                      edits, yolo); an unsupported profile for the chosen
                      agent degrades visibly instead of silently
  Launch args         extra argv appended after the adapter's own argv
  Env                 session-level environment variables (highest priority
                      in PATH resolution)
  Pre-launch command  runs in the pane before the agent starts, on EVERY
                      launch, so it must be idempotent (safe to run again);
                      the SPEC's intended use is loading secrets into the
                      pane's environment without deck ever storing or
                      logging them -- see "Hooks" below for the full
                      fail-closed/fail-open contract and the safe way to
                      export a secret
  Login shell         run the pane via $SHELL -lc instead of execing the
                      agent argv directly
  Group               the group the session joins; the last option,
                      + new group…, opens a name input (Enter accepts, Esc
                      goes back) and the group is created when you confirm
  ↑/↓ changes field; ↵ advances or submits; Esc cancels

Group move dialog (i, then g)
  New group           ←/→ cycles the groups, default, then the last option,
                      + new group…, which opens a name input (Enter accepts,
                      Esc goes back to the group selected before); the
                      group is created when you confirm with Enter

Text fields (create, rename, launch inputs, env editor, settings, the / filter)
  One line editor with a real caret everywhere (SPEC §11.11):
  ←/→ or ctrl+b/ctrl+f  caret one character left/right
  home/end or ctrl+a/ctrl+e  caret to the start/end
  alt+b/alt+f or ctrl+←/ctrl+→  caret one word left/right
  backspace (ctrl+h) / delete (ctrl+d)  delete the character before/under the caret
  ctrl+w                delete back to the previous whitespace
  alt+backspace         delete back one word
  ctrl+u / ctrl+k       delete from the caret to the start / to the end
  typing, paste         insert at the caret (a paste is one insertion)
  alt+w                 copy the whole field's text (tmux buffer and, best
                        effort, the system clipboard); a masked secret
                        copies only while revealed
  A value a field merely offers (the last-used cwd, the current value a
  rename or edit opens on) is drawn as a selection: typing replaces it,
  any caret or editing key accepts it first. ↑/↓, ↵ and Esc keep their
  dialog meaning.

Yolo is gated by allow_yolo: it must be enabled in config.toml, or yolo is
not offered at all (the UI states why). Once allow_yolo is enabled, choosing
yolo -- at create time or when switching profile with P -- takes effect
immediately, with no separate confirm keystroke. yolo_default (also
config.toml, default false) opens the create modal already on yolo once
allow_yolo is also enabled; with allow_yolo disabled it is inert, and
settings says so on its own row rather than silently ignoring it. In yolo,
permission prompts never fire, so the waiting column goes quiet for that
session -- attention then comes only from questions/needs-input
notifications, not from waiting; this is expected, not deck failing to
notice, and is worth remembering now that yolo_default can put a brand new
session there without the user ever having chosen yolo by hand.

Hooks (pre_launch/post_destroy, global in config.toml or per-session)
  pre_launch is a launch hook: it runs in the pane before the agent
  starts, on EVERY launch -- create, r, R, the r after a U, and the first
  r after a host restart (a restart restores nothing; every row simply
  reads stopped) -- so a hook that provisions something external must be
  idempotent, safe to run again rather than only once. It is fail-closed:
  a non-zero exit means the agent never starts, the pane is retained
  with the hook's own output visible, and the row lands in error with
  that as the reason.
  post_destroy is a teardown hook: it runs once a session's pane is
  gone, after A (archive) or dd (delete) -- and not after x, which
  leaves the row stopped and resumable with its external resources
  expected to still be there. It is fail-open: a non-zero exit or a
  timeout never blocks the archive/delete that already happened, only
  raises a toast and records an event. If post_destroy ran and you then
  undo (u), the row comes back stopped -- the next r rebuilds whatever
  that post_destroy released.
  The safe way for either hook to hand the agent a secret: print
  "export K=V" on stdout for the caller to eval "$(...)", send any
  diagnostics to stderr, and never echo the value -- pane scrollback
  is captured, so an echoed secret is written to disk. Mark the
  session sensitive (in the env editor) if a hook cannot be that
  careful.

Event hook (script set in config.toml or settings; SPEC §10)
  One script, run when a session changes state. No script set means the
  whole feature is inert. deck filters before it spawns: an event whose
  kind is not enabled for the session never starts a process.
  argv      script <kind> [fixed args...]; kind is argv[1], one of
            started resumed waiting idle error ended killed renamed.
  env       every DECK_SESSION_* variable (as pre_launch sees them), plus
            DECK_EVENT_KIND, DECK_EVENT_REASON, DECK_EVENT_MESSAGE
            (truncated, secrets redacted; withheld for a sensitive
            session) and DECK_EVENT_AT (RFC 3339). Env values never appear.
  stdin     the whole payload as one JSON object: version, session,
            event, deck. A script that needs only the kind ignores it.
  timeout   the hook timeout setting (default 3s); the script's whole process
            group is killed when it expires. Exit status and an output
            tail are recorded on the event and shown in the detail.
  no retry  deck keeps no outbox and never retries: a script that wants
            retries owns them, and a failure at 02:00 has failed.
  dedupe    per attention episode (notify_epoch): a (kind, reason) pair
            spawns once, and the same prompt tomorrow spawns again. A
            script that must not act twice has to be idempotent.
  A session's own event list replaces the global one; it is not merged.
  Three limits:
   1. There is no retry and no outbox; the exit status is the only record.
   2. Probe-classified agents fire only while a deck TUI is running:
      an agent before its first hook, a Pi change its extension did not
      report. A shell is never probed; only its pane's death fires.
      Claude, Codex and Pi fire unattended; only Claude reports turn
      failures that way.
   3. Process death is detected late: a SIGKILLed or OOM-killed agent
      fires no hook, so its error waits for the next tick or hook.

Settings takeover (opened with ,)
  Tab or Left/Right      switch focus between the category list and the
                         field list
  Up/Down or j/k         move within the focused list
  Enter or Space         toggle/cycle the focused field's value
  + / -                  adjust a bounded-integer field
  /                      fuzzy-search every field by label or description
  Ctrl+S                 save staged edits to config.toml
  Esc                    close; with unsaved changes, prompts to discard
                         (y/Enter discards, any other key keeps editing)
  [env] entries editor: - removes an entry, r reveals/masks secret-shaped
                         values (SPEC §6.4, resets to masked on reopen)

Theme picker (opened with t)
  Left/Right or Up/Down or Space   change the previewed theme
  Enter                  select the previewed theme and save it
  Esc                    revert to the theme active before the picker opened

Runtime controls
  DECK_HOME             isolated data/config/state root
  DECK_PROFILE          select a named profile (default: default); the
                        positional argument wins over it, and an empty
                        value is treated as unset (SPEC §3.4)
  DECK_TMUX_SOCKET      private tmux socket (default: deck)
  DECK_CLOCK            freeze wall clock (RFC3339); clock.now overrides it
  DECK_CLOCK_STEP       exact amount advanced by each on-demand trigger
  Trigger             kill -USR1 <deck-client-pid>; each invocation advances
                        the shared clock by exactly DECK_CLOCK_STEP
  clock.now             shared RFC3339 state under the resolved data root;
                        the trigger updates it and every process reads it
  DECK_ID_SEED          deterministic generated UUIDs
  DECK_RECONCILE_MS     list/reconciliation interval in milliseconds
  DECK_PREVIEW_MS       pane-preview interval in milliseconds
  DECK_CONFIG_POLL_MS   config/theme reload poll interval in milliseconds
                        (test-only; default and production: 30000)
  DECK_UNDO_MS          undo-toast window after x, in milliseconds
  DECK_DELETE_GRACE_MS  undo/reap window after dd, in milliseconds
  DECK_ASCII=1          use ASCII instead of optional glyphs
  DECK_ANIM=0           disable animation
  DECK_COLOR            explicitly enable or disable colour
  DECK_COLOR_DEPTH      force truecolor or 16-colour (quantised) rendering
                         instead of terminal auto-detection
  NO_COLOR              disable colour

Sessions use a private tmux server. Inspect it with:
  tmux -L deck ls
(or swap deck with DECK_TMUX_SOCKET). Plain tmux attach does not find deck
sessions. Attach clears TMUX because nested tmux is unsupported. Attached
clients share one pane geometry; the latest active client controls it.
With mouse reporting on, a wheel notch in an attached pane scrolls its own
scrollback via tmux's copy-mode instead of typing into the shell; the cost
is that a drag no longer makes the terminal's own text selection there
either -- hold your terminal's override modifier (usually Shift) to select
and copy pane text, or use tmux's own copy-mode.

deck never deletes a profile -- it owns a socket that may hold live agents.
To remove a named profile by hand: tmux -L deck-<name> kill-server, then
remove its profiles/<name>/ directories.

Mouse (every binding duplicates a key above; nothing here is mouse-only)
  click a sidebar row       select it and enter interactive mode on it
                            (like ↑/↓ then ↵); while interactive, a click
                            on another row re-targets interactive mode to
                            it, and on the current target changes nothing
                            (Ctrl+Q returns to the list)
  click a group header      toggle that group's collapse (like c)
  wheel over the sidebar    scroll the list without changing selection
                            (like ↑/↓/PgUp/PgDn); while interactive, does
                            the same instead of leaving interactive mode
                            or resizing anything -- the panel under the
                            pointer decides what the wheel scrolls
  wheel over an overlay     scroll ? help, E the event log or i the
                            detail view by one line (like ↑/↓ or j/k);
                            no other overlay scrolls, and a click or a
                            drag over any overlay still does nothing,
                            except a click on + new group… in the create
                            and move dialogs' Group row (like cycling to it)
  drag the seam             adjust sidebar_width live (like </>)
  click the collapsed strip restore the previous layout mode (like |)
  click over the preview     enters interactive mode on the current
                            selection (like ↵), sharing the whole entry
                            refusal ladder and the same recorded
                            attachment
  click empty sidebar space  while interactive, leaves interactive mode
                            (like Ctrl+Q) without moving the selection;
                            in list mode, or any other click outside a
                            dialog, this still does nothing (Esc cancels)
  wheel over the preview     while interactive, scrolls the grid's own
                            bounded scrollback (like Shift+PgUp/PgDn);
                            when the pane's program has mouse reporting
                            on, the notch is forwarded to it instead,
                            unless the grid is already scrolled back;
                            Shift+wheel always scrolls the scrollback;
                            otherwise does nothing
  drag over the preview      while interactive, selects text; releasing
                            copies it into deck's own tmux buffer and
                            (best-effort) the system clipboard via OSC 52
                            (like a, then tmux's own copy-mode); otherwise
                            does nothing -- hold your terminal's override
                            modifier (usually shift) for its own selection
  DECK_MOUSE=0 (or [ui] mouse = false) disables all mouse reporting and
  every mouse binding above; every keyboard path keeps working, only the
  shortcuts are lost
  Mouse reporting takes over the terminal's own click-drag text selection;
  hold your terminal's override modifier (usually shift) to select and
  copy text while deck is running

? closes help; Esc closes help; q quits deck.
`
	if ascii {
		return strings.NewReplacer("↵", "Enter", "·", "-", "—", "-").Replace(text)
	}
	return text
}

// TmuxHealth verifies the runtime dependency without creating a tmux server.
func TmuxHealth(settings config.Settings) string {
	client := tmux.Client{Socket: settings.Socket}
	if _, err := client.Discover(context.Background()); err != nil {
		return err.Error()
	}
	return ""
}
