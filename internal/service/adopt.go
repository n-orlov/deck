package service

import (
	"context"
	"fmt"
	"os"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
)

// harnessPlaceholders are the titles a harness shows before it has a real one.
// Adopting one would rename a row to the harness's own product name.
var harnessPlaceholders = map[string]bool{"Claude Code": true, "GitHub Copilot": true, "π": true}

// adoptionEligible reports whether the agent's name for a row can be observed:
// a live agent conversation deck has bound, whatever the row's name_source.
func adoptionEligible(session store.Session) bool {
	return session.Agent != "shell" && session.ConversationID != ""
}

// adoptionOn reports whether name adoption and rename push are enabled for
// session (SPEC §11.4): the session's own override when set, else the global
// adopt_harness_names, which is on when Service.AdoptNames is nil.
func (s Service) adoptionOn(session store.Session) bool {
	if session.HarnessNameAdopt != nil {
		return *session.HarnessNameAdopt
	}
	return s.AdoptNames == nil || s.AdoptNames()
}

// AdoptName reads the harness's current name for one session and applies the
// naming rules to it (SPEC §8 "Adopting a harness name"). It is the entry the
// hook paths call (Stop, UserPromptSubmit, agentStop, session_info_changed);
// the reconcile tick reaches the same code through adoptOnTick. The returned
// bool reports whether the row was renamed.
func (s Service) AdoptName(ctx context.Context, sessionID string) (bool, error) {
	return s.AdoptNameWith(ctx, sessionID, NameHint{})
}

// NameHint is what a trigger hook's payload adds to an adoption: the transcript
// file the agent named and the title it reports a human chose. Both are
// optional and untrusted. Before holds the guard values taken when the hook's
// row was looked up; nil means take them from the row read now.
type NameHint struct {
	TranscriptPath string
	SessionTitle   string
	// NoName reports that the harness's hook says it holds no name, which is
	// the observation none.
	NoName bool
	Before *store.NameGuard
}

// guard is the guard values an observation of session is committed against.
func (h NameHint) guard(session store.Session) store.NameGuard {
	if h.Before != nil {
		return *h.Before
	}
	return session.NameGuard()
}

// AdoptNameWith is AdoptName for a hook that carried a hint.
func (s Service) AdoptNameWith(ctx context.Context, sessionID string, hint NameHint) (bool, error) {
	if s.Store == nil || s.Clock == nil || s.Agents == nil {
		return false, nil
	}
	session, err := s.Store.GetSession(ctx, sessionID)
	if err != nil {
		return false, err
	}
	return s.adoptRow(ctx, session, hint)
}

// adoptOnTick is adoption on a reconcile pass: a row that is gone or terminal
// only has its pending push settled, and a failure is never allowed to fail
// the pass.
func (s Service) adoptOnTick(ctx context.Context, session store.Session) {
	if s.Agents == nil {
		return
	}
	s.applyLaunchName(ctx, session)
	if rowIsTerminal(session) {
		if session.PendingHarnessName != "" {
			s.settlePush(ctx, session)
		}
		return
	}
	_, _ = s.adoptRow(ctx, session, NameHint{})
}

// adoptRow observes the agent's name for the row, then settles a push that is
// still waiting for its echo.
func (s Service) adoptRow(ctx context.Context, session store.Session, hint NameHint) (bool, error) {
	renamed, _, err := s.observeName(ctx, session, hint)
	if session.PendingHarnessName != "" {
		if fresh, readErr := s.Store.GetSession(ctx, session.ID); readErr == nil && fresh.PendingHarnessName != "" {
			s.settlePushWith(ctx, fresh, hint)
		}
	}
	return renamed, err
}

// observeName reads the agent's name and commits it under the naming rules.
// observed reports that the agent's own store or hook answered and the answer
// was not dropped.
func (s Service) observeName(ctx context.Context, session store.Session, hint NameHint) (renamed, observed bool, err error) {
	if !adoptionEligible(session) || !s.adoptionOn(session) {
		return false, false, nil
	}
	before := hint.guard(session)
	obs := s.readObservation(ctx, session, hint)
	if !obs.Observed && obs.Generated == "" {
		return false, false, nil
	}
	holders, err := s.placeName(ctx, session, &obs)
	if err != nil {
		return false, false, err
	}
	outcome, err := s.Store.CommitNameObservation(ctx, session.ID, before, obs, s.Clock.Now().UnixMilli())
	if err != nil || outcome.Dropped {
		return false, false, err
	}
	if !outcome.Renamed {
		return false, obs.Observed, nil
	}
	return true, obs.Observed, s.announceAdopted(ctx, session.ID, obs, holders)
}

// announceAdopted follows a committed adoption: the renamed event hook, and
// the files of a tombstoned row whose name was taken over.
func (s Service) announceAdopted(ctx context.Context, sessionID string, obs store.NameObservation, holders []string) error {
	s.offerRenamed(ctx, sessionID, obs.Source, obs.Name)
	if err := s.reapedHolderFiles(ctx, holders); err != nil {
		return fmt.Errorf("clean up the session reaped by adopting name %q: %w", obs.Name, err)
	}
	return nil
}

// readObservation asks the hook's hint, else the adapter, for the agent's
// name. A hook that says the agent holds no name is the answer none. A title the harness reports in its own hook is a name a human chose. A
// pane title is never an observation; it can only be a generated name. For an
// adapter that tells its records apart, the record it reads wins over the
// hook's title, which says nothing about when it was written.
func (s Service) readObservation(ctx context.Context, session store.Session, hint NameHint) store.NameObservation {
	if hint.NoName {
		return store.NameObservation{Observed: true}
	}
	title := harnessName(hint.SessionTitle)
	adapter, ok := s.Agents.Lookup(session.Agent)
	records := s.recordsTitles(session.Agent)
	if title != "" && !records {
		return store.NameObservation{Observed: true, Chosen: title}
	}
	var obs store.NameObservation
	if ok {
		obs = s.probeObservation(ctx, adapter, session, hint)
	}
	if title != "" && obs.Record.File == "" {
		return store.NameObservation{Observed: true, Chosen: title, Unrecorded: true}
	}
	obs.Unrecorded = records && obs.Record.File == ""
	return obs
}

// recordsTitles reports whether an agent kind's chosen names are records deck
// tells apart. A title from its hook is none of them, so it uses up no sent name.
func (s Service) recordsTitles(kind string) bool {
	if s.Agents == nil {
		return false
	}
	adapter, _ := s.Agents.Lookup(kind)
	_, records := adapter.(agent.TitleRecorder)
	return records
}

// probeObservation is what the adapter's own read says.
func (s Service) probeObservation(ctx context.Context, adapter agent.Adapter, session store.Session, hint NameHint) store.NameObservation {
	answered := false
	var record agent.TitleRecord
	probe := s.nameProbe(ctx, adapter, session, hint)
	probe.Answered, probe.Record = &answered, &record
	name, explicit, ok := agent.ReadName(adapter, probe)
	switch {
	case ok && explicit:
		_, first := adapter.(agent.FirstTitler)
		return store.NameObservation{Observed: true, Chosen: harnessName(name), Record: store.NameRecord(record), FirstGenerated: first}
	case ok:
		return store.NameObservation{Observed: answered, Generated: harnessName(name)}
	}
	return store.NameObservation{Observed: answered}
}

// harnessName is a harness-reported title in the form deck compares and stores
// it, or "" for one that is empty or a placeholder.
func harnessName(raw string) string {
	name := agent.SanitiseHarnessName(raw)
	if harnessPlaceholders[name] {
		return ""
	}
	return name
}

// placeName fills what an observation needs to rename the row: the row's
// present name in comparison form, the event source and the name the row
// would take, placed past collisions. holders are the tombstoned rows such a
// rename would reap; the name the row already has reaps none.
func (s Service) placeName(ctx context.Context, session store.Session, obs *store.NameObservation) (holders []string, err error) {
	obs.RowName = agent.SanitiseHarnessName(session.Name)
	obs.Source = "harness:" + session.Agent
	obs.Name = session.Name
	name := obs.Chosen
	if name == "" {
		name = obs.Generated
	}
	if name == "" || name == obs.RowName {
		return nil, nil
	}
	obs.Name, err = s.uniqueAdoptedName(ctx, session.ID, name)
	if err != nil || obs.Name == session.Name {
		return nil, err
	}
	return s.tombstonedNameHolders(ctx, obs.Name)
}

// FollowConversationNamed commits a hook's new conversation id together with
// the name the hook carries, or that it says there is none, as the first
// observation of that conversation. handled is false when the hook says neither, and the caller then
// only follows the conversation. An error means neither was committed.
func (s Service) FollowConversationNamed(ctx context.Context, sessionID, conversationID string, hint NameHint) (bool, error) {
	title := harnessName(hint.SessionTitle)
	if s.Store == nil || s.Clock == nil || (title == "" && !hint.NoName) {
		return false, nil
	}
	session, err := s.Store.GetSession(ctx, sessionID)
	if err != nil || session.Agent == "shell" || !s.adoptionOn(session) {
		return false, err
	}
	err = s.commitConversationNamed(ctx, session, conversationID, title, hint)
	return err == nil, err
}

func (s Service) commitConversationNamed(ctx context.Context, session store.Session, conversationID, title string, hint NameHint) error {
	obs := store.NameObservation{Observed: true, Chosen: title, Unrecorded: s.recordsTitles(session.Agent)}
	holders, err := s.placeName(ctx, session, &obs)
	if err != nil {
		return err
	}
	outcome, err := s.Store.SetConversationIDNamed(ctx, session.ID, conversationID, "hook", hint.guard(session), obs, s.Clock.Now().UnixMilli())
	if err != nil {
		return err
	}
	if outcome.Renamed {
		// Both are committed by now: a file left behind is no reason to fail.
		_ = s.announceAdopted(ctx, session.ID, obs, holders)
	}
	return nil
}

// nameProbe fills the probe input for session: the user's home, the working
// directory, the bound conversation and the env keys the adapter names.
func (s Service) nameProbe(ctx context.Context, adapter agent.Adapter, session store.Session, hint NameHint) agent.NameProbeInput {
	home, _ := os.UserHomeDir()
	return agent.NameProbeInput{
		Home: home, CWD: session.CWD, ConversationID: session.ConversationID,
		Env:            s.probeEnv(ctx, adapter.Capabilities().TranscriptEnvKeys, session),
		TranscriptPath: hint.TranscriptPath,
		PaneTitle:      s.paneTitleReader(ctx, session),
	}
}

// paneTitler is the optional pane access that reads a pane's title.
type paneTitler interface {
	PaneTitle(ctx context.Context, slug string) (string, error)
}

// paneTitleReader returns the read of session's pane title, taken per pane and
// only when called. A pane that cannot be read has no title.
func (s Service) paneTitleReader(ctx context.Context, session store.Session) func() string {
	return func() string {
		var reader paneTitler = s.TMux
		if titler, ok := s.NamePane.(paneTitler); ok {
			reader = titler
		}
		title, err := reader.PaneTitle(ctx, session.Slug)
		if err != nil {
			return ""
		}
		return title
	}
}

// probeEnv resolves keys the way the `e` editor does: the session's own env,
// then config [env], then the session's own tmux server's global environment.
func (s Service) probeEnv(ctx context.Context, keys []string, session store.Session) map[string]string {
	if len(keys) == 0 {
		return nil
	}
	env := make(map[string]string, len(keys))
	for _, key := range keys {
		env[key] = s.resolveProbeKey(ctx, key)
		if v, ok := session.Env[key]; ok {
			env[key] = v
		}
	}
	return env
}

func (s Service) resolveProbeKey(ctx context.Context, key string) string {
	if v, ok := s.ConfigEnv[key]; ok {
		return v
	}
	if s.TMux.Socket == "" {
		return ""
	}
	v, _, _ := s.TMux.ServerEnvironment(ctx, key)
	return v
}

// uniqueAdoptedName returns name, or name-2, name-3, ... for the first one no
// other row holds (by name, by slug, or by sanitised name form). Names are not unique across harnesses,
// so a clash is resolved here and never refused.
func (s Service) uniqueAdoptedName(ctx context.Context, sessionID, name string) (string, error) {
	rows, err := s.Store.ListSessionsIncludingArchived(ctx)
	if err != nil {
		return "", fmt.Errorf("list sessions to place an adopted name: %w", err)
	}
	for n := 1; ; n++ {
		candidate := name
		if n > 1 {
			candidate = fmt.Sprintf("%s-%d", name, n)
		}
		if !nameTaken(rows, sessionID, candidate) {
			return candidate, nil
		}
	}
}

func nameTaken(rows []store.Session, sessionID, candidate string) bool {
	slug := store.Slug(candidate)
	form := agent.NameComparisonForm(candidate)
	for _, row := range rows {
		if row.ID != sessionID && (row.Name == candidate || row.Slug == slug || agent.NameComparisonForm(row.Name) == form) {
			return true
		}
	}
	return false
}

// offerRenamed offers a committed rename to the event hook (SPEC §10.4). The
// reason is the rename's source: "user" for a rename typed in deck and
// "harness:<kind>" for a name adopted from a harness.
func (s Service) offerRenamed(ctx context.Context, sessionID, source, name string) {
	s.offerHook(ctx, HookEvent{
		SessionID: sessionID, StoredKind: "renamed", Reason: source, Message: name, At: s.Clock.Now(),
	})
}
