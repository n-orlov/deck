// Command deck starts the deck terminal user interface.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/term"
	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/hookrecv"
	"github.com/n-orlov/deck/internal/notify"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
	"github.com/n-orlov/deck/internal/tui"
)

func main() { os.Exit(run(os.Args, os.Stdin, os.Stdout, os.Stderr)) }

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if isCtlRequest(args) {
		return runCtl(args, stdin, stdout, stderr)
	}
	if code, handled := runEarlyVerb(args, stdout, stderr); handled {
		return code
	}
	if code, handled := runDetachedVerb(args, stdin, stdout, stderr); handled {
		return code
	}
	isHook := len(args) == 2 && args[1] == "_hook"
	positional, code, proceed := resolveStartupProfile(args, isHook, stdin, stderr)
	if !proceed {
		return code
	}
	settings, err := loadStartupSettings(isHook, positional)
	if err != nil {
		sayln(stderr, "deck configuration:", err)
		if isHook {
			return 1
		}
		return 0
	}
	if isHook {
		return runHookCommand(settings, stdin, stderr)
	}

	return launchTUI(settings, stderr)
}

// loadStartupSettings loads the settings of a TUI launch or of `_hook`, which
// alone goes on past a config.toml that cannot be read or parsed (SPEC §6.5).
func loadStartupSettings(isHook bool, positional string) (config.Settings, error) {
	load := config.LoadFromProfile
	if isHook {
		load = config.LoadForHook
	}
	return load(os.Getenv, os.UserHomeDir, positional)
}

// runEarlyVerb answers `deck help`, --version, --schema, --profiles,
// --create-profile and `deck update` before any config or tmux check, so they
// work on a machine with neither.
func runEarlyVerb(args []string, stdout, stderr io.Writer) (int, bool) {
	switch {
	case isHelpRequest(args):
		return runHelpCommand(args, stdout, stderr), true
	case isVersionRequest(args):
		printVersion(stdout)
		return 0, true
	case isSchemaRequest(args):
		printSchema(stdout)
		return 0, true
	case isProfilesRequest(args):
		return profilesVerb(stdout), true
	case isCreateProfileRequest(args):
		return runCreateProfileCommand(args, os.Getenv, os.UserHomeDir, stdout, stderr), true
	case isUpdateRequest(args):
		return runUpdateCommand(args, stdout, stderr), true
	}
	return 0, false
}

// profilesVerb is `deck --profiles` against the real environment.
func profilesVerb(stdout io.Writer) int {
	return runProfilesListing(os.Getenv, os.UserHomeDir, stdout)
}

// runDetachedVerb runs the verbs that act on the profile's store with no TUI:
// `deck new --agent ...` and the hidden `_apply_name` it starts.
func runDetachedVerb(args []string, stdin io.Reader, stdout, stderr io.Writer) (int, bool) {
	switch {
	case isNewCreateRequest(args):
		return runNewCommand(args, stdin, stdout, stderr), true
	case isApplyNameRequest(args):
		return runApplyNameCommand(args, stdin, stderr), true
	}
	return 0, false
}

// runHookCommand runs the hidden `_hook` verb and returns its exit code: 0 on
// success, 1 with the failure on stderr, or a re-exec'd writer's own non-zero
// exit code (whose stderr already said why).
func runHookCommand(settings config.Settings, stdin io.Reader, stderr io.Writer) int {
	return hookExitCode(runHook(context.Background(), settings, stdin, stderr), stderr)
}

// hookExitCode is the exit status `_hook` gives the error its run ended with.
func hookExitCode(err error, stderr io.Writer) int {
	var reexit *hookReexecExit
	switch {
	case err == nil:
		return 0
	case errors.As(err, &reexit):
		return reexit.code
	}
	sayln(stderr, "deck hook:", hookFailureMessage(err))
	return 1
}

// launchTUI is the seam run() starts the TUI through, so a test can prove
// which argv reach it without opening one.
var launchTUI = runTUI

// runTUI is run()'s normal launch path once the profile is resolved and its
// settings loaded: touch last-used, open the store, run the startup sweeps,
// wire the service and the TUI model, and run the Bubble Tea program until it
// exits. The returned code is always 0, as every failure here is reported on
// stderr and never turns into a non-zero exit.
func runTUI(settings config.Settings, stderr io.Writer) int {
	// SPEC §3.4: "last used" (deck --profiles' own listing) is the mtime
	// of a last_used marker the TUI touches in the profile's data root at
	// launch, default included. Best-effort, like the tombstone sweep
	// below -- an unwritable data root must never stop deck from starting.
	touchLastUsedBestEffort(settings, stderr)

	stopClockStep := startClockStepTrigger(settings.Clock, stderr)
	defer stopClockStep()

	db, err := store.Open(settings.Paths)
	if err != nil {
		sayln(stderr, "deck state:", err)
		return 0
	}
	defer func() {
		if closeErr := db.CloseWithoutCheckpoint(); closeErr != nil {
			sayln(stderr, "deck state: close:", closeErr)
		}
	}()

	// R62 (steer 3e-001 §6.4/§7): the first EnforceEventRetention call --
	// right here, on store open -- always performs its deletion pass (no
	// ui_state row yet records a last run); every later call, from
	// tuiReconcile below, is throttled internally to at most once an hour.
	// The hidden hook command's own store.Open (below, in runHook) does NOT
	// call this: hooks share the same tight, measured budget that already
	// keeps pane-text probing out of their critical path (see tuiReconcile's
	// own comment), and the throttle above already guarantees this main
	// process's own next reconcile tick will catch up within the hour.
	if err := db.EnforceEventRetention(context.Background(), settings.EventRetentionDays, settings.Clock.Now().UnixMilli()); err != nil {
		sayln(stderr, "deck event retention:", err)
		return 0
	}
	// Task 010's store-open call site, deliberately right beside R62's above
	// and throttled by the same ui_state mechanism: a row tombstoned by `dd`
	// and then abandoned (deck quit, was killed, or crashed before its
	// tea.Tick deleteGraceExpired could fire) has nothing left in-process to
	// reap it, so the next open does it. A sweep failure must not stop deck
	// from starting -- unlike the event-retention call above, this is a
	// best-effort backlog catch-up, not part of any user-visible promise made
	// at open time -- so it is reported and stepped over. It reaps at most one
	// bounded batch before returning, so the work here cannot grow with the
	// size of the backlog; tuiReconcile's very first tick below (a fraction of
	// a second later, per settings.Reconcile) then calls db.DrainExpiredTombstones
	// instead of a single bounded pass, so a backlog bigger than one batch
	// finishes draining in that SAME open/startup cycle (review finding 3,
	// R79) rather than needing an extra real hour per leftover batch.
	preFrameTombstoneSweep(context.Background(), db, settings, stderr)

	logger, err := audit.New(settings.Paths, settings.Clock)
	if err != nil {
		sayln(stderr, "deck audit:", err)
		return 0
	}
	executable, err := absoluteExecutable()
	if err != nil {
		sayln(stderr, "deck executable:", err)
		return 0
	}
	client := tmux.ClientFor(settings.Socket, settings.TmuxMouse)
	// PRD R89/task 030: reclaim any interactive pipe a PRIOR deck process
	// leaked by dying somewhere SIGKILL cannot be caught -- disarms the
	// stale `pipe-pane`, restores the claimed window's geometry byte-exact
	// (SPEC §11.9) and releases ownership, then removes the leaked FIFO/temp
	// dir. Same best-effort shape as the tombstone sweep just below: a
	// failure here must never stop deck from starting, since this is a
	// backlog catch-up, not part of any promise made at open time.
	reclaimLeakedPipesBestEffort(stderr)
	registry := newAgentRegistry()
	sessions := newSessionService(db, settings, logger, client, registry, executable)
	// The events deck detects by itself (a probe verdict, a process death, the
	// user's kill) dispatch the event hook from this running TUI (SPEC §10.4).
	host, _ := os.Hostname()
	eventHook := service.NewLiveEventHook(settings, notify.Deck{Host: host, Version: buildVersion()}, os.Environ())
	sessions.EventHook = eventHook.Dispatcher
	sessions.AdoptNames = eventHook.AdoptNames
	// The TUI owns pane-text sampling. Its reconcile callback performs liveness
	// first and then probes stale eligible agents; the hidden hook command below
	// deliberately wires only ReconcileWithin and can therefore never probe. It
	// also enforces R62's event retention window (steer 3e-001 §6.4/§7) on every
	// tick, throttled internally by Store.EnforceEventRetention to at most once
	// an hour -- settings is captured once here, so a sort_order-shaped
	// restart-to-apply: a save changes config.toml immediately, but this already
	// running client keeps enforcing the OLD window until deck restarts.
	if sessions.Output == nil {
		sessions.Output = service.NewOutputClock(settings.OutputBucket)
		sessions.Output.Audit = sessions.Audit
	}
	tuiReconcile := newTUIReconcile(db, sessions, settings)
	model := newDeckModel(db, settings, sessions, client, registry, tuiReconcile).WithEventHookLive(eventHook).WithUpdateSource(updateIndicatorSource(settings)).WithUpdateInstaller(updateInstallSource(settings))
	// wrapForInteractiveShutdownOnPanic is deliberately the OUTERMOST wrap
	// (applied last, around everything else): its own recover must see a
	// panic thrown by any of the layers below it too, not only one from
	// inside the real tui.Model's own Update (see cmd/deck/interactive_shutdown.go).
	finalModel, runErr := tea.NewProgram(wrapForInteractiveShutdownOnPanic(wrapForInputCounting(wrapForDeliberateTestPanic(model))), tuiProgramOptions(settings)...).Run()
	// PRD R89/task 031: SIGTERM's QuitMsg (Bubble Tea's own signal handler)
	// returns the model completely unchanged, without ever calling Update --
	// so unlike a panic (already handled inside the wrapper above, before
	// this point), a SIGTERM mid-interactive never reaches any recover at
	// all. finalModel is exactly what QuitMsg's own early return in
	// eventLoop handed back, so this is deck's only remaining chance to tear
	// an armed claim down before the process exits. A no-op whenever
	// interactive mode was not armed (ShutdownInteractive's own guard), so
	// this is safe to call unconditionally on every other exit route too.
	shutdownArmedInteractiveClaim(finalModel)
	if runErr != nil {
		sayln(stderr, "deck:", runErr)
		return 0
	}
	saveSelectionOnExit(finalModel, stderr)
	return 0
}

// touchLastUsedBestEffort touches the profile's last_used marker and reports
// a failure on stderr without stopping the launch.
func touchLastUsedBestEffort(settings config.Settings, stderr io.Writer) {
	if err := config.TouchLastUsed(settings.Paths); err != nil {
		sayln(stderr, "deck last used:", err)
	}
}

// reclaimLeakedPipesBestEffort reclaims interactive pipes a prior deck
// process leaked and reports a failure on stderr without stopping the launch.
func reclaimLeakedPipesBestEffort(stderr io.Writer) {
	if _, err := tmux.ReclaimLeakedInteractivePipes(context.Background()); err != nil {
		sayln(stderr, "deck interactive pipe reclaim:", err)
	}
}

// tuiProgramOptions are the Bubble Tea program options for settings: the
// alternate screen always, and [ui] mouse / DECK_MOUSE (requirement 3)
// gates SGR mouse reporting for the whole program lifetime; §11.8's
// hit-testing and gesture handling land in later phase-2b1 tasks, but the
// on/off control itself is honoured here. A test-only raw-byte counting
// build appends its own option last.
func tuiProgramOptions(settings config.Settings) []tea.ProgramOption {
	// WithReportFocus asks the host terminal for focus in/out reports: R322's
	// dwell does not run while the deck window is unfocused. The reports are
	// consumed by the model and never forwarded to a pane.
	options := []tea.ProgramOption{tea.WithAltScreen(), tea.WithReportFocus()}
	if settings.Mouse {
		options = append(options, tea.WithMouseCellMotion())
	}
	return append(options, rawByteCountingProgramOptions()...)
}

// absoluteExecutable is the absolute path of the running deck binary, which
// the service hands to the hooks it installs.
func absoluteExecutable() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Abs(executable)
}

// newDeckModel builds the tui.Model with every service-backed dependency
// wired in: the positional constructor chain first, then each narrower
// dependency through its With... option.
func newDeckModel(db *store.Store, settings config.Settings, sessions service.Service, client tmux.Client, registry *agent.Registry, tuiReconcile func(context.Context) error) tui.Model {
	// Archive and Delete now also return SPEC §9.2's teardown-hook toast
	// message (task 013). WithTeardownHookReporters below wires that message
	// through to an on-screen note (task 042); the constructor's own
	// archiver/deleter params below still need the pre-task-013
	// `func(context.Context, store.Session) error` shape (see
	// footer_handler_agreement_test.go, which must keep passing unedited) so
	// that Submit's nil-check knows archiving/deleting is available at all --
	// these discard-adapters exist ONLY to satisfy that fallback signature.
	// Once WithTeardownHookReporters is set, the model's submit handlers call
	// exclusively the matching reporter and never these adapters, so
	// sessions.Archive/Delete each still run exactly once per submit.
	archiveAdapter := func(ctx context.Context, session store.Session) error {
		_, callErr := sessions.Archive(ctx, session)
		return callErr
	}
	deleteAdapter := func(ctx context.Context, session store.Session) error {
		_, callErr := sessions.Delete(ctx, session)
		return callErr
	}
	model := tui.NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterRestarterInjectorDeleterRestorerReaperPurgerArchiverRenamerAndUnarchiver(db, settings, tui.TmuxHealth(settings), sessions.CreateShell, client.AttachCommand, sessions.Kill, tuiReconcile, sessions.Resume, sessions.SetPermissionProfile, sessions.ResumeMode, sessions.CreateAgent, registry, client.CapturePreview, sessions.SetSessionEnv, sessions.Restart, sessions.InjectEnv, deleteAdapter, sessions.Restore, sessions.Reap, sessions.Purge, archiveAdapter, sessions.Rename, sessions.Unarchive)
	// task 043: wire the message-carrying reporters themselves so the toast
	// added by task 042 actually shows -- sessions.Archive/Delete already have
	// the exact `func(context.Context, store.Session) (string, error)` shape
	// WithTeardownHookReporters wants, so they are passed directly (no
	// adapter, no discarding).
	model = model.WithTeardownHookReporters(sessions.Archive, sessions.Delete)
	// R252: a rename in the `i` dialog is also pushed into a running harness.
	model = model.WithRenamePusher(sessions.RenameAndPush)
	// R457: a stale, unmodified copy of the deck skill is rewritten at start.
	model = model.WithSkillAutoUpdater(skillAutoUpdater)
	// §11.9 interactive mode (task 061, PRD Part II onward) is the one Model
	// dependency that needs the raw tmux.Client itself rather than one more
	// narrow func field: window geometry, ownership and dispatcher/transport
	// construction all take a live Client value directly (see
	// internal/tui/interactive.go). Wiring it through WithTmuxClient rather
	// than growing the NewWith...And-chain above keeps that already-absurd
	// parameter list from growing a 22nd entry for a dependency of a
	// genuinely different shape.
	model = model.WithTmuxClient(client)
	// R513: the `?` overlay's first line names the running version.
	model = model.WithVersionLine(versionLine())
	// R305: deck-caused resizes, attaches and forwarded keys are discounted
	// by the same output clock the reconcile callback feeds.
	if sessions.Output != nil {
		model = model.WithOutputDiscounter(sessions.Output).WithAttachOutputObserver(sessions.ObserveAttachedOutput)
	}
	// The `i` detail dialog's launch-inputs editor (task 023, SPEC §6.2/§11.4,
	// PRD R108) is wired the same way and for the same reason: one narrow
	// dependency, added without growing the positional chain above any
	// further. Without this line the dialog renders but every submit reports
	// "editing launch inputs is unavailable"; with it, Enter persists all four
	// editable launch inputs and marks the row launch_dirty, which only `R`
	// clears once a relaunch has actually carried them into a live pane.
	model = model.WithLaunchInputsSetter(sessions.SetLaunchInputs)
	model = model.WithEventHookSetter(sessions.SetEventHook)
	model = model.WithAdoptSetter(sessions.SetHarnessNameAdopt)
	// R130 part 2's `i`-dialog-only `g` move-group picker (SPEC §11) is
	// wired the same way and for the same reason: one narrow dependency,
	// added without growing the positional chain above any further.
	// Without this line the picker renders but every submit reports
	// "moving a session's group is unavailable"; with it, Enter persists
	// the chosen group_id (or clears it back to the structural default).
	model = model.WithGroupMover(sessions.SetSessionGroup)
	// Task 006/PRD R111-R112: wire task 002's shared availability probe
	// (sessions.AvailableKinds, itself backed by internal/service's
	// lookPathIn against the launch PATH) into task 005's seam, so the
	// create dialog's Agent field cycles only kinds actually on PATH
	// instead of the full registry. Every other caller of the seam
	// (registry_guard_test.go, TestBlackBoxRegistrySwapNeedsNoTUIEdit) still
	// injects its own prober in setup; this is the one production wiring.
	model = model.WithAvailableAgentKindsProber(sessions.AvailableKinds)
	return model
}

// resolveStartupProfile runs run()'s profile gate: the hidden hook verb's
// profile check, or for a normal launch the argument parse, the SPEC §3.4
// name validation and the confirm-and-create step for an unknown profile. It
// reports the positional profile argument and, when proceed is false, the
// exit code run must return immediately.
func resolveStartupProfile(args []string, isHook bool, stdin io.Reader, stderr io.Writer) (positional string, code int, proceed bool) {
	if isHook {
		if !refuseBadHookProfile(os.Getenv, os.UserHomeDir, stderr) {
			return "", 1, false
		}
		return "", 0, true
	}
	positional, provided, ok := parseProfileArgs(args[1:], stderr)
	if !ok {
		return "", 2, false
	}
	if err := validateResolvedProfile(positional, provided, os.Getenv); err != nil {
		sayln(stderr, err)
		return "", 2, false
	}
	// SPEC §3.4's launch order is validate -> confirm if unknown -> create
	// -> launch: the name above is already syntactically valid, so this is
	// the one remaining gate before config.LoadFromProfile (and therefore
	// store.Open/tmux) below ever touches this profile's directories.
	resolved := config.ResolveProfileName(positional, os.Getenv)
	exists, err := config.ProfileExists(os.Getenv, os.UserHomeDir, resolved)
	if err != nil {
		sayln(stderr, "deck profile:", err)
		return "", 0, false
	}
	if !exists {
		if exit := confirmAndCreateProfile(resolved, os.Getenv, os.UserHomeDir, stdin, stderr); exit != 0 {
			return "", exit, false
		}
	}
	return positional, 0, true
}

// parseProfileArgs parses the CLI arguments after the program name into
// deck's optional single positional profile argument (SPEC §3.4). Flags are
// recognized before the positional: any argument starting with "-" that
// reaches here (isVersionRequest and the hidden "_hook" verb are both
// checked by the caller first) is unknown and is reported exactly as SPEC's
// own example (`error: unknown flag -x`); a second non-flag argument is
// rejected the same way (`deck work home` is an error, and so is `deck ""
// work` and `deck "" ""` -- the count of positional arguments is what
// matters, not whether any of them happens to be empty). Both cases exit 2
// before anything below this call touches disk or tmux. provided reports
// whether exactly one positional argument was actually supplied on argv,
// so the caller can tell an explicitly empty argument (`deck ""`, provided
// == true, positional == "") apart from no argument at all (provided ==
// false, positional == "") -- collapsing the two let an explicitly empty
// profile slip through as though it were unset.
func parseProfileArgs(rest []string, stderr io.Writer) (positional string, provided bool, ok bool) {
	for _, arg := range rest {
		if strings.HasPrefix(arg, "-") {
			sayf(stderr, "error: unknown flag %s\n", arg)
			return "", false, false
		}
		if provided {
			sayf(stderr, "error: at most one profile argument, got %q and %q\n", positional, arg)
			return "", false, false
		}
		positional = arg
		provided = true
	}
	return positional, provided, true
}

// validateResolvedProfile runs SPEC §3.4's one validator against whichever
// source ResolveProfileName would actually select (positional argument,
// then DECK_PROFILE, then DefaultProfile, which always passes and is never
// itself validated). It is called before config.LoadFromProfile so an
// invalid name -- "Work", "a.b", a 17-character name, or an explicitly
// empty positional argument (`deck ""`) -- is rejected before resolvePaths,
// store.Open or any tmux client is ever reached, whether the bad name
// arrived as the positional argument or as DECK_PROFILE. positionalProvided
// must be exactly parseProfileArgs' own provided result: when true, the
// positional argument is validated even when it is empty (SPEC's 1-16
// character rule makes an empty name invalid, never a stand-in for unset);
// only when no positional argument was supplied at all does an empty
// DECK_PROFILE fall back to unset, per SPEC's documented
// empty-environment-as-unset rule.
func validateResolvedProfile(positional string, positionalProvided bool, getenv func(string) string) error {
	if positionalProvided {
		return config.ValidateProfileName(positional)
	}
	if env := getenv("DECK_PROFILE"); env != "" {
		return config.ValidateProfileNameEnv(env)
	}
	return nil
}

// confirmAndCreateProfile implements SPEC §3.4's typo guard for a profile
// name that validateResolvedProfile already accepted as syntactically
// valid but config.ProfileExists (run by the caller, run()) found no
// directory for yet: on a terminal it asks once and only y creates the
// profile; when stdin is not a terminal it asks nothing and refuses in one
// line that names the command that creates the profile. It returns 0 to let
// run() continue to config.LoadFromProfile/launch, or the exit code run() must
// return immediately (always 1 here -- SPEC names no other code for this path).
func confirmAndCreateProfile(profile string, getenv func(string) string, userHome func() (string, error), stdin io.Reader, stderr io.Writer) int {
	known, err := config.KnownProfiles(getenv, userHome)
	if err != nil {
		sayln(stderr, "deck profile:", err)
		return 1
	}
	missing := fmt.Sprintf("deck: no profile %q yet (known: %s)", profile, strings.Join(known, ", "))
	file, isFile := stdin.(*os.File)
	if !isFile || !term.IsTerminal(file.Fd()) {
		// No question where no answer can be given.
		sayf(stderr, "%s; create it with: deck %s %s\n", missing, createProfileFlag, profile)
		return 1
	}
	prompt := missing + ". Create it? [y/N]"
	say(stderr, prompt+" ")
	answer, _ := bufio.NewReader(stdin).ReadString('\n')
	// SPEC §3.4: "only y creates it" -- exactly a lowercase y, with only
	// the line terminator stripped. "Y", "yes", " y" and an empty line are
	// all "anything else" and exit 1 creating nothing.
	if strings.TrimRight(answer, "\r\n") != "y" {
		return 1
	}
	if err := config.CreateProfile(getenv, userHome, profile); err != nil {
		sayln(stderr, "deck profile:", err)
		return 1
	}
	return 0
}

// preFrameTombstoneSweep is task 010's store-open call site, extracted so
// task 214's cmd/deck integration test can invoke this EXACT production
// pre-first-frame startup sweep rather than duplicating it or calling
// Store.SweepTombstones from a test-owned loop. It reaps at most one bounded
// batch before returning, so the work here cannot grow with the size of the
// backlog; newTUIReconcile's reconcile callback (the first tick after this
// call, per settings.Reconcile) then drains any remainder within the same
// open/startup cycle (review finding 3, R79). A sweep failure must not stop
// deck from starting -- this is a best-effort backlog catch-up, not part of
// any user-visible promise made at open time -- so it is reported and
// stepped over.
func preFrameTombstoneSweep(ctx context.Context, db *store.Store, settings config.Settings, stderr io.Writer) {
	if _, err := db.SweepTombstones(ctx, settings.DeleteGrace, settings.Clock.Now().UnixMilli()); err != nil {
		sayln(stderr, "deck tombstone sweep:", err)
	}
}

// newTUIReconcile builds the exact reconcile callback/helper cmd/deck wires
// into the TUI, extracted (task 214) so the same integration test can drive
// it directly instead of calling Store.DrainExpiredTombstones on its own.
// It performs liveness+probe reconciliation, then R62's throttled event
// retention (steer 3e-001 §6.4/§7), then task 010's tombstone sweep: Store.
// SweepTombstones throttles internally, so all but one call an hour is a
// single ui_state SELECT. DrainExpiredTombstones (review finding 3, R79)
// chains as many SweepTombstones batches as the store itself reports remain,
// so a backlog abandoned across a prior crash or long-dead process finishes
// draining on the FIRST tick after store open -- still the same open/startup
// cycle -- instead of one bounded batch per real hour; once caught up, the
// hourly throttle re-engages exactly as before for anything that arrives
// afterwards. Last comes R517's thinning of old repeated probe events, under
// its own hourly claim: it runs from here only, never on store open, so it
// cannot delay the first frame.
func newTUIReconcile(db *store.Store, sessions service.Service, settings config.Settings) func(context.Context) error {
	if sessions.Output == nil {
		sessions.Output = service.NewOutputClock(settings.OutputBucket)
		sessions.Output.Audit = sessions.Audit
	}
	// A rename waits for its agent's composer: the pass does not wait with it.
	sessions.Typing = &service.PaneTyping{}
	return func(ctx context.Context) error {
		if err := sessions.ReconcileWithProbes(ctx, settings.StaleAfter); err != nil {
			return err
		}
		if err := db.EnforceEventRetention(ctx, settings.EventRetentionDays, settings.Clock.Now().UnixMilli()); err != nil {
			return err
		}
		if err := db.DrainExpiredTombstones(ctx, settings.DeleteGrace, settings.Clock.Now().UnixMilli()); err != nil {
			return err
		}
		_, err := db.ThinProbeEvents(ctx, settings.Clock.Now().UnixMilli())
		return err
	}
}

// startClockStepTrigger makes SIGUSR1 the on-demand DECK_CLOCK_STEP trigger for
// a running client. AdvanceShared's file lock serializes signals handled by
// different clients that share DECK_HOME, and clock.now publishes the result to
// every already-running client and later deck subprocess. No signal is claimed
// unless both DECK_CLOCK and DECK_CLOCK_STEP configure a step-capable clock.
func startClockStepTrigger(clock *config.Clock, stderr io.Writer) func() {
	if !clock.StepEnabled() {
		return func() {}
	}
	requests := make(chan os.Signal, 16)
	done := make(chan struct{})
	signal.Notify(requests, syscall.SIGUSR1)
	go func() {
		for {
			select {
			case <-requests:
				if _, err := clock.AdvanceShared(); err != nil {
					sayln(stderr, "deck clock step:", err)
				}
			case <-done:
				return
			}
		}
	}()
	return func() {
		signal.Stop(requests)
		close(done)
	}
}

// refuseBadHookProfile implements SPEC §3.4's _hook profile guard: "every
// pane carries DECK_PROFILE ... and _hook resolves its paths from it with
// the same resolver the TUI uses ... If the pane's DECK_PROFILE is invalid,
// or names a profile whose directory no longer exists, _hook writes
// nothing, creates nothing, never falls back to default's database ...
// prints one line on stderr naming the pane and the profile, and exits
// exactly 1." It runs before config.LoadFromProfile (and therefore before
// store.Open or any tmux client) is ever reached, so a rejection here
// touches nothing on disk. It returns true when the pane's profile
// resolved cleanly (default included) and the caller may continue to
// config.LoadFromProfile/runHook; false means the caller must return exit
// code 1 immediately, having already reported the one stderr line.
func refuseBadHookProfile(getenv func(string) string, userHome func() (string, error), stderr io.Writer) bool {
	// _hook never takes a positional argument, so this is exactly the
	// resolution DECK_PROFILE (or default, unset) produces for the pane.
	profile := config.ResolveProfileName("", getenv)
	if err := validateResolvedProfile("", false, getenv); err != nil {
		reportHookProfileRefusal(stderr, getenv, profile, err)
		return false
	}
	exists, err := config.ProfileExists(getenv, userHome, profile)
	if err != nil {
		reportHookProfileRefusal(stderr, getenv, profile, err)
		return false
	}
	if !exists {
		reportHookProfileRefusal(stderr, getenv, profile, fmt.Errorf("profile %q has no directory", profile))
		return false
	}
	return true
}

// reportHookProfileRefusal prints refuseBadHookProfile's single required
// stderr line, naming both TMUX_PANE (identifying which pane the hook fired
// from, empty when unset) and the profile that failed to resolve.
func reportHookProfileRefusal(stderr io.Writer, getenv func(string) string, profile string, err error) {
	sayf(stderr, "deck hook: TMUX_PANE=%q profile %q: %v\n", getenv("TMUX_PANE"), profile, err)
}

// maxHookStdinBytes caps what `deck _hook` reads from stdin. Agents run the
// hook with one JSON object that can carry a whole prompt or tool input, so
// the cap is generous (the largest payload in the repo's hook fixtures and
// fake agents is a few KiB); its only job is that a runaway or hostile
// writer on the pipe cannot grow the hook process's memory, or the stored
// event, without bound.
const maxHookStdinBytes = 16 << 20

var errHookPayloadTooLarge = fmt.Errorf("stdin payload exceeds the %d byte hook limit", maxHookStdinBytes)

// cappedHookReader hands out at most `remaining` bytes of r. The first byte
// past the cap is never requested beyond one extra read byte: it flips
// `exceeded` and reports an error, so no further bytes are pulled.
type cappedHookReader struct {
	r         io.Reader
	remaining int64
	exceeded  bool
}

func (c *cappedHookReader) Read(p []byte) (int, error) {
	if c.exceeded {
		return 0, errHookPayloadTooLarge
	}
	if c.remaining <= 0 {
		// Probe a single byte: EOF here means the payload fit exactly.
		var one [1]byte
		n, err := c.r.Read(one[:])
		if n > 0 {
			c.exceeded = true
			return 0, errHookPayloadTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > c.remaining {
		p = p[:c.remaining]
	}
	n, err := c.r.Read(p)
	c.remaining -= int64(n)
	return n, err
}

// readHookPayload reads exactly one JSON object from stdin (capped at
// maxHookStdinBytes) and returns it with surrounding whitespace trimmed.
func readHookPayload(stdin io.Reader) ([]byte, error) {
	var raw json.RawMessage
	capped := &cappedHookReader{r: stdin, remaining: maxHookStdinBytes}
	decoder := json.NewDecoder(capped)
	if err := decoder.Decode(&raw); err != nil {
		if capped.exceeded {
			return nil, errHookPayloadTooLarge
		}
		return nil, fmt.Errorf("read one JSON object: %w", err)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("stdin must contain one JSON object")
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, errors.New("stdin contains more than one JSON value")
		}
		if capped.exceeded {
			return nil, errHookPayloadTooLarge
		}
		return nil, fmt.Errorf("reject trailing stdin: %w", err)
	}
	return trimmed, nil
}

// requireStateDatabase refuses a hook when the state database is missing or
// not a regular file: a late hook must never create it.
func requireStateDatabase(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("state database does not exist: %s", path)
		}
		return fmt.Errorf("inspect state database: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("state database is not a regular file: %s", path)
	}
	return nil
}

// runHook is intentionally selected before opening the normal application
// store or constructing a tmux client. A late hook must not recreate deleted
// state or bootstrap a tmux server. stderr receives the one line a liveness
// pass that ran out of its bound leaves behind (SPEC §3.1).
func runHook(ctx context.Context, settings config.Settings, stdin io.Reader, stderr io.Writer) (runErr error) {
	trimmed, err := readHookPayload(stdin)
	if err != nil {
		return err
	}
	if err := requireStateDatabase(settings.Paths.StateDB); err != nil {
		return err
	}
	db, err := openHookStore(ctx, settings, trimmed)
	warnBrokenConfig(settings, db, err, stderr)
	if db == nil {
		return err
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			runErr = errors.Join(runErr, fmt.Errorf("close state database: %w", closeErr))
		}
	}()
	logger, err := audit.New(settings.Paths, settings.Clock)
	if err != nil {
		return fmt.Errorf("open audit log: %w", err)
	}
	timed := timedHookStore{Store: db, Audit: logger}
	// The id or the name this hook writes reaches the pane's tmux session too,
	// but only once the event is stored and its script started.
	changes := service.Service{Store: db, TMux: tmux.HookClientFor(settings.Socket), Audit: logger}.HoldRowChanges()
	// The pane's own launch generation travels with the row identity so the
	// receiver can tell a hook from the current launch apart from a late hook
	// from a launch deck has already replaced (issue #11, R74). Absent when
	// this pane's launch took no lease, which Receive reads as "no token".
	adopt, follow := hookAdopter(db, logger, settings)
	result, err := hookrecv.ReceiveFrom(ctx, timed, trimmed, hookrecv.Origin{
		SessionID:        os.Getenv("DECK_SESSION_ID"),
		LaunchGeneration: os.Getenv(agent.LaunchGenerationEnv),
		Event:            os.Getenv(agent.CopilotHookEventEnv),
		CopilotRoot:      hookrecv.CopilotRoot(os.Getenv, os.UserHomeDir),
		Adopt:            adopt,
		Follow:           follow,
	}, settings.Clock.Now().UnixMilli())
	if err != nil {
		// A change committed before the failure stands, so it is followed too.
		changes.Follow(ctx, settings.Reconcile)()
		return err
	}
	// SessionEnd shares the agent's tight shutdown budget and is deliberately
	// one store write and exit. Every other hook pays for one bounded liveness
	// pass after (and therefore outside) the measured store callback. This is
	// the unattended path that notices and collects a different crashed pane;
	// ReconcileWithin is liveness-only and never runs pane-text probes.
	// The hook's own script runs while that pass does (its death offers then
	// overlap it too), so the agent-facing call is held for one
	// event_hook_timeout plus the reconcile budget, never two serial timeouts.
	waitHook := dispatchHookEvent(ctx, db, logger, settings, result)
	defer waitHook()
	if result.Kind == "session_end" {
		return nil
	}
	// Beside the pass and within the same budget, so a tmux that hangs on it
	// neither adds to the bound above nor takes the pass's time.
	defer changes.Follow(ctx, settings.Reconcile)()
	return runLivenessPass(ctx, db, logger, settings, stderr)
}

// runLivenessPass is the hook's one bounded liveness pass. A process death it
// records is the "next `_hook` invocation" of SPEC §7: it is offered to the
// event hook here, the same way the TUI's reconcile offers it (SPEC §10.4), so
// an unattended crash still fires.
func runLivenessPass(ctx context.Context, db *store.Store, logger *audit.Logger, settings config.Settings, stderr io.Writer) error {
	liveness := service.Service{
		Store:     db,
		TMux:      tmux.HookClientFor(settings.Socket),
		Audit:     logger,
		Clock:     settings.Clock,
		EventHook: hookEventHookSource(settings),
	}
	err := liveness.ReconcileWithin(ctx, settings.Reconcile)
	if err == nil {
		return nil
	}
	// R416: a pass that runs out of its bound has only skipped work the
	// next reconcile or hook repairs, so it leaves the hook the status
	// its own event handling earned. Only a timeout-shaped error at the
	// pass's deadline (context.DeadlineExceeded, the bounded store begin's
	// busy answer, a tmux child's `signal: killed`) is running out of it;
	// any other failure, whenever it lands, still fails the hook.
	var ranOut *service.BoundExceededError
	if errors.As(err, &ranOut) {
		sayln(stderr, "deck hook: post-hook liveness pass skipped, ran out of its", ranOut.Budget.String(), "bound:", ranOut.CallThatRanOut())
		return nil
	}
	return fmt.Errorf("post-hook liveness pass: %w", err)
}

// warnBrokenConfig prints the one line a hook leaves when it runs on the
// defaults because config.toml cannot be read or parsed (SPEC §6.5). The line
// names the file and quotes nothing from it: a parse error carries the file's
// own text, which can be a secret. db and openErr are openHookStore's answer:
// a payload handed to a re-exec'd writer prints nothing here, because that
// writer reads the file itself and prints its own line.
func warnBrokenConfig(settings config.Settings, db *store.Store, openErr error, stderr io.Writer) {
	var reexit *hookReexecExit
	handedOver := db == nil && (openErr == nil || errors.As(openErr, &reexit))
	if settings.BrokenConfig == "" || handedOver {
		return
	}
	sayf(stderr, "deck hook: cannot read or parse %q: using the defaults, with no event hook and no name adoption\n", settings.BrokenConfig)
}

// openHookStore opens the existing state database for a hook. It returns a nil
// store with a nil error when a newer database made the hook hand its payload
// to the recorded writer binary and that re-exec succeeded (healHook): the
// update has landed and there is nothing left to do. A nil store with an error
// is a failed hook, including a re-exec'd writer that itself exited non-zero.
func openHookStore(ctx context.Context, settings config.Settings, payload []byte) (*store.Store, error) {
	db, err := store.Open(settings.Paths)
	if err == nil {
		return db, nil
	}
	if handled, outcome := healHook(ctx, err, payload); handled {
		return nil, outcome
	}
	return nil, fmt.Errorf("open existing state database: %w", err)
}

// timedHookStore leaves resolution reads outside the measured span and wraps
// exactly the receiver's single durable mutation (resolved or orphan).
type timedHookStore struct {
	*store.Store
	Audit *audit.Logger
}

func (s timedHookStore) UpdateSessionStatus(ctx context.Context, input store.StatusUpdateInput) error {
	return s.Audit.HookStoreWrite(input.SessionID, func() error {
		return s.Store.UpdateSessionStatus(ctx, input)
	})
}

func (s timedHookStore) RecordOrphanEvent(ctx context.Context, input store.EventInput) error {
	return s.Audit.HookStoreWrite("", func() error {
		return s.Store.RecordOrphanEvent(ctx, input)
	})
}

// hookFailureMessage is the text `deck _hook` prints for a failed run. A state
// database newer than this hook binary (a long-lived agent keeps the hook
// command of the deck that launched it) gets the restart-the-session message,
// never the TUI's "upgrade deck": the user cannot upgrade a hook command
// inside a running agent, only restart the session so deck rewrites it.
func hookFailureMessage(err error) string {
	var newer *store.NewerSchemaError
	if !errors.As(err, &newer) {
		return err.Error()
	}
	exe, exeErr := os.Executable()
	if exeErr != nil {
		exe = os.Args[0]
	}
	if abs, absErr := filepath.Abs(exe); absErr == nil {
		exe = abs
	}
	return newerSchemaHookMessage(exe, buildVersion(), newer)
}

// newerSchemaHookMessage names the hook executable, its version and schema,
// and the database schema, and says to restart the session from deck (R).
func newerSchemaHookMessage(exe, ver string, newer *store.NewerSchemaError) string {
	return fmt.Sprintf("the state database (schema %d) is newer than this hook command %s (deck %s, schema %d); "+
		"this session was launched by an older deck. Restart the session from deck (R) so it gets the current hook command",
		newer.DB, exe, ver, newer.Supported)
}
