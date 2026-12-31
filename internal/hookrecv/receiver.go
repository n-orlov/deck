package hookrecv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
)

// ErrUnresolved means the payload could not be associated with a live deck
// row. Receive preserves such payloads as orphan events before returning this
// error, so callers may report the stale hook without losing evidence.
var ErrUnresolved = errors.New("hook session could not be resolved")

// Store is the deliberately small durable surface used by the hook receiver.
// UpdateSessionStatus performs the status and event writes atomically.
// Resolution reads ListSessionsIncludingArchived, NOT ListSessions: the
// latter's `archived_at = 0` term is a display rule and resolving through it
// orphaned every hook an archived row emitted (issue #8).
type Store interface {
	ListSessionsIncludingArchived(context.Context) ([]store.Session, error)
	UpdateSessionStatus(context.Context, store.StatusUpdateInput) error
	RecordOrphanEvent(context.Context, store.EventInput) error
	// SetConversationID follows requirement 44: a SessionStart whose payload
	// names a different conversation than the row currently holds moves the
	// row's stored identity, recording the change as its own durable event.
	SetConversationID(ctx context.Context, sessionID, conversationID, source string, at int64) error
	// RecordTranscript stores the transcript file a Copilot agentStop named.
	RecordTranscript(ctx context.Context, sessionID, path string, at int64) error
}

// Mapping combines SPEC §8.1's hook-to-status mapping with the event's own
// payload fields. It deliberately carries no AllowedFrom list: §7's
// `user-terminal > hook > probe > tmux` precedence is what decides whether a
// hook's write lands, not an enumeration of the current status VALUE. A
// per-event predecessor-status allow-list conflated "this is the only legal
// prior FSM state" with "this is the only prior state I trust" -- and the
// second question is answered by precedence (source), not by status value.
// Enforcing it therefore defeated precedence exactly where it mattered: a
// hook (higher precedence) arriving after a stale tmux- or probe-sourced
// verdict (lower precedence) that happened to land the row on a status
// outside the list -- notably a tmux-sourced launch failure at `error` --
// was rejected instead of applied. What actually needs to hold is enforced
// once, generically, in internal/store.Store.UpdateSessionStatus: a
// killed_by_user row is not resurrected (user-terminal outranks hook), a
// `stopped` row is not resurrected (no return edge from `stopped` except the
// explicit `r` resume, which does not go through this table), and a hook
// cannot revive a process-crash verdict into `running`. See the before/after
// table in docs/reports/phase2b2-findings.md.
type Mapping struct {
	Status       string
	Kind         string
	ReasonField  string
	MessageField string
	// Reason is the fixed reason of an event with no reason field, or the
	// default when the ReasonField is absent from the payload (Copilot only).
	Reason string
	// Agents are the kinds whose rows take this event; nil means every kind.
	// On a row of another kind the event is unsupported and nothing is stored.
	Agents []string
}

// Mappings is the single hook mapping table. Its keys are the upstream hook
// event names deck receives -- most are Claude's, and codex reuses the same
// names for the four events its own hook table shares with Claude
// (SessionStart, UserPromptSubmit, Stop, SessionEnd; see internal/agent's
// codexHookEvents). PermissionRequest is codex's own fifth event -- SPEC
// §8.2's "deck must branch on tool_name" instruction lives here as this one
// mapping's ReasonField, not as a second receiver, a per-agent table or a
// codex-only payload struct: the receiver has no notion of which agent kind
// sent a hook, only of which event name arrived.
var Mappings = map[string]Mapping{
	// SessionStart (startup, --resume, --continue, clear, compact) lands on
	// idle for Claude and Codex (R307): a session that has only started has
	// not been asked anything. UserPromptSubmit, or a working indicator the
	// probe sees, is what enters running. Pi keeps running (piSessionStartStatus).
	"SessionStart":      {Status: "idle", Kind: "session_start", ReasonField: "source"},
	"UserPromptSubmit":  {Status: "running", Kind: "user_prompt_submitted"},
	"Notification":      {Status: "waiting", Kind: "notification", ReasonField: "notification_type"},
	"PermissionRequest": {Status: "waiting", Kind: "permission_request", ReasonField: "tool_name"},
	"Stop":              {Status: "idle", Kind: "stop", MessageField: "last_assistant_message"},
	"StopFailure":       {Status: "error", Kind: "stop_failure", ReasonField: "error_type"},
	"SessionEnd":        {Status: "stopped", Kind: "session_end", ReasonField: "reason"},
	// PostToolUse belongs to the kinds deck subscribes to it for. Its status is
	// the rule of that kind (see forQwen).
	"PostToolUse": {Kind: "post_tool_use", ReasonField: "tool_name", Agents: []string{"qwen"}},
	// session_info_changed is Pi's name-change event (deck's own extension
	// sends it). It carries no status: it is recorded, never applied, and it
	// triggers a name adoption.
	"session_info_changed": {Kind: "session_info_changed"},
}

// waitingNotifications are the Notification notification_type values that are a
// status (R309 hook half): a permission prompt and an elicitation dialog ask
// the operator for something. idle_prompt (R308) only says the agent has been
// idle for a while; auth_success and any unrecognised type say nothing about a
// question either. Those are recorded as events and change no status.
var waitingNotifications = map[string]bool{"permission_prompt": true, "elicitation_dialog": true}

// piSessionStartStatus is the status Pi's SessionStart keeps: R307 moves
// Claude, Codex and Copilot onto idle, and the shared SessionStart mapping
// follows them, so Pi's own extension event (SPEC §8.3) is held at running here.
const piSessionStartStatus = "running"

// adoptionTriggers are the hook events after which deck reads the harness's
// name for the row (SPEC §8): Stop, UserPromptSubmit, Copilot's agentStop and
// Pi's session_info_changed.
var adoptionTriggers = map[string]bool{
	"Stop": true, "UserPromptSubmit": true, "agentStop": true, "session_info_changed": true,
}

// AdoptionTrigger reports whether a hook event name triggers a name adoption.
func AdoptionTrigger(eventName string) bool { return adoptionTriggers[eventName] }

// sessionEndInSessionReasons are the SessionEnd `reason` values that are
// documented, in requirement 43's evidence, as an in-session restart rather
// than the process going away: Claude's own `/resume` and `/clear` end one
// conversation and start another in the SAME pane, so the tmux session, the
// pane and the process all survive. Every other reason (including any this
// deck build has not seen yet) keeps the pre-existing terminal behaviour --
// see the reason taxonomy recorded in docs/reports/phase2b2-findings.md for
// the rationale and the residual risk of an unenumerated non-terminal reason.
var sessionEndInSessionReasons = map[string]bool{
	"resume": true,
	"clear":  true,
}

// noCurrentStatusMatches is a deliberately unreachable AllowedFrom sentinel:
// no session's status column ever holds this value, so a StatusUpdateInput
// carrying it always fails its precondition and never mutates the row --
// while store.UpdateSessionStatus still records the event unconditionally.
// This is how an in-session SessionEnd is "recorded but not applied"
// without adding a second, event-only write path to the store.
var noCurrentStatusMatches = []string{"__no_current_status_matches__"}

// Result describes the durable write attempted by Receive.
type Result struct {
	SessionID string
	Status    string
	Kind      string
	Reason    string
	Orphan    bool
	// Message is the hook's last assistant message (the Stop payload's
	// last_assistant_message), the text an event hook receives as
	// DECK_EVENT_MESSAGE. Empty for every other event.
	Message string
	// InSession marks a SessionEnd that only ended one conversation inside a
	// pane that lives on (requirement 43: /resume and /clear). The event is
	// recorded and the row is not stopped, so it is not an `ended` event.
	InSession bool
	// Superseded means the hook named a launch generation that is not the
	// one the row currently holds, so its status write was recorded as an
	// event but deliberately never applied (issue #11, R74). The stored
	// event's own kind and reason columns say so too: supersededEventKind
	// and supersededReason are what Receive writes for it, distinct from
	// the plain mapping.Kind/payload-reason an applied hook of the same
	// event name would get.
	Superseded bool
	// EventSeq is the seq of the event row the hook wrote, which the event
	// hook's result is recorded against; zero when no row was written.
	EventSeq int64
}

// payload contains only fields deck interprets. The original JSON, not a
// re-marshaled form of this struct, is persisted in the matching event.
type payload struct {
	EventName      string `json:"hook_event_name"`
	ConversationID string `json:"session_id"`
	Source         string `json:"source"`
	Notification   string `json:"notification_type"`
	ErrorType      string `json:"error_type"`
	EndReason      string `json:"reason"`
	LastMessage    string `json:"last_assistant_message"`
	// ToolName is PermissionRequest's own reason field (codex's own event;
	// see Mappings). Not a codex-only payload struct: this is the same
	// generic payload every hook decodes into, one more field on it.
	ToolName string `json:"tool_name"`
	// Error is Qwen's StopFailure reason. It is raw because other harnesses
	// send an object under the same key.
	Error json.RawMessage `json:"error"`
	// TranscriptFile (transcript_path) and SessionTitle are Claude's optional payload fields
	// (SPEC §8.1). Neither is required of any hook; they only hint the name
	// adoption that follows a trigger hook.
	TranscriptFile string `json:"transcript_path"`
	SessionTitle   string `json:"session_title"`

	// Pi's optional name fields (SPEC §8.3, R262): SessionName rides
	// SessionStart (the name Pi already holds at start), Name and Cleared ride
	// session_info_changed (Cleared means Pi's name was removed). None is
	// required of any hook.
	SessionName string `json:"session_name"`
	Name        string `json:"name"`
	Cleared     bool   `json:"cleared"`

	// Copilot's camelCase payload. All optional: no field here is required of
	// any hook.
	CopilotSessionID string `json:"sessionId"`
	StopReason       string `json:"stopReason"`
	TranscriptPath   string `json:"transcriptPath"`

	// Antigravity's camelCase payload (see agy.go). ToolCall is raw so that no
	// other harness's value of that key can fail the decode.
	AgyEventName      string          `json:"hookEventName"`
	AgyConversationID string          `json:"conversationId"`
	AgyRootID         string          `json:"rootConversationId"`
	AgyToolCall       json.RawMessage `json:"toolCall"`

	// copilot is set by decodeHook for a call whose Origin names a Copilot
	// event; ConversationID then holds the payload's sessionId.
	copilot bool
	// agy is set by decodeHook for an Antigravity payload; ConversationID then
	// holds the payload's conversationId.
	agy bool
	// noName is set once the row's kind is known: the payload says the
	// harness holds no name for the conversation.
	noName bool
}

// supersededLaunch decides, for the whole hook class at once, whether a hook
// write belongs to a launch deck has already replaced (issue #11, R74).
//
// The row's launch_lease_owner names the generation of the launch whose pane is
// the current one; every instrumented launch that took a lease exports that
// token into its pane (DECK_LAUNCH_GENERATION), so a hook hands back the token
// of the launch it actually came from. A token that is not the row's current
// one therefore came from a pane deck has already killed and replaced, and its
// verdict describes a process that is gone -- SessionEnd->stopped is the one
// that visibly wrecked a live row (it stopped a row whose new pane was
// running), but Stop->idle and Notification->waiting are the same lie about the
// same dead pane, so the rule is applied to the whole class rather than to one
// event name.
//
// The two token-absent cases are decided deliberately, not by accident:
//
//   - row token empty: nothing to discriminate. No launch lease has ever been
//     taken on this row (its only launch came from CreateAgent, which takes
//     none), so deck has no opinion about which launch is current and every
//     hook applies exactly as it did before R74. This is what keeps pre-R74
//     rows, and any uninstrumented path, working unchanged.
//   - hook token empty while the row holds one: superseded. The row says a
//     leased launch is current, and such a launch always exports its token, so
//     a hook with no token cannot have come from it -- it comes from the row's
//     pre-lease (create-time) pane, which is exactly the older launch this rule
//     exists to discount. Treating it as "unknown, therefore allow" would leave
//     the first-launch hooks of every resumed row still able to stop it.
func supersededLaunch(rowGeneration, hookGeneration string) bool {
	if rowGeneration == "" {
		return false
	}
	return hookGeneration != rowGeneration
}

// supersededEventKind names the stored event for a hook supersededLaunch has
// declined, distinct from the plain mapping.Kind an applied hook of the same
// event name gets. ".superseded" keeps the base kind visible (so a reader
// scanning for e.g. every "stop" event still finds it with a LIKE/prefix
// query) while making it unambiguous, from the kind column alone, that this
// row's write never reached the session.
func supersededEventKind(baseKind string) string {
	return baseKind + ".superseded"
}

// supersededReason explains, in the stored event's own reason column, why a
// superseded hook's status write was declined: the launch generation it
// named is not the row's current one, so it came from a pane deck has
// already replaced (see supersededLaunch for the token-absent cases this
// covers). The original payload -- including whatever reason field the hook
// itself carried -- is untouched in the event's payload column, so nothing
// is lost by overwriting the reason column with this explanation instead.
func supersededReason(rowGeneration, hookGeneration string) string {
	if hookGeneration == "" {
		return fmt.Sprintf("declined: hook carries no launch generation, row is on %q", rowGeneration)
	}
	return fmt.Sprintf("declined: hook launch generation %q does not match row launch generation %q", hookGeneration, rowGeneration)
}

// Receive maps and persists one already-framed JSON hook object. Session
// resolution follows SPEC §8.1 exactly: payload conversation id first, then
// the deck row id injected into the pane environment. Shell rows are resolved
// but rejected because shell instrumentation is forbidden.
//
// injectedLaunchGeneration is the DECK_LAUNCH_GENERATION value the hook's pane
// carries (empty when it carries none); see supersededLaunch for what a
// mismatch means and how the token-absent cases are decided.
func Receive(ctx context.Context, db Store, raw []byte, injectedSessionID, injectedLaunchGeneration string, at int64) (Result, error) {
	return ReceiveFrom(ctx, db, raw, Origin{SessionID: injectedSessionID, LaunchGeneration: injectedLaunchGeneration}, at)
}

// ReceiveFrom is Receive for a call that may also be Copilot's: origin.Event
// names the Copilot event the payload does not.
func ReceiveFrom(ctx context.Context, db Store, raw []byte, origin Origin, at int64) (Result, error) {
	injectedSessionID, injectedLaunchGeneration := origin.SessionID, origin.LaunchGeneration
	p, mapping, err := decodeHook(db, raw, origin.Event, at)
	if err != nil {
		return Result{}, err
	}
	if p.agySubAgent() {
		return Result{}, nil
	}
	p.ToolName = cleanToolName(p.ToolName)
	// What is stored never holds a prompt's text, or a tool's input or
	// output; p, decoded above, is unaffected.
	raw = storedPayload(p, raw)
	// eventKind is what actually gets persisted as the event's kind column; it
	// stays mapping.Kind unless supersededLaunch below declines the write, in
	// which case it is overridden to supersededEventKind's distinct name.
	eventKind := mapping.Kind

	reason := payloadReason(p, mapping)
	allowedFrom := sessionEndAllowedFrom(p, reason)
	result := Result{
		Status: mapping.Status, Kind: mapping.Kind, Reason: cleanToolName(reason),
		Message:   payloadField(p, mapping.MessageField),
		InSession: allowedFrom != nil,
	}
	session, err := resolveHookTarget(ctx, db, p, mapping, raw, injectedSessionID, at, &result)
	if err != nil {
		return result, err
	}

	result.SessionID = session.ID
	p.noName = p.reportsNoName(session.Agent)
	mapping, allowedFrom = forKind(p, session.Agent, mapping, allowedFrom, &result)
	reason = result.Reason
	if copilotMismatch(p, session.ConversationID) {
		return receiveMismatch(ctx, db, p, mapping, session, raw, at, result)
	}
	write := newHookWrite(mapping, session, reason, eventKind, allowedFrom, injectedLaunchGeneration, &result)
	result, err = persistHook(ctx, db, p, mapping, session, raw, origin, at, write, result)
	if err == nil {
		adoptAfterHook(ctx, origin, p, session.NameGuard(), result)
	}
	return result, err
}

// forKind applies the rules of one row's kind that differ from its mapping
// table: it returns the mapping to apply and the statuses the write is limited
// to (nil: any), and brings result up to date.
func forKind(p payload, kind string, mapping Mapping, allowedFrom []string, result *Result) (Mapping, []string) {
	switch {
	case kind == "qwen":
		return forQwen(p, mapping, result)
	case p.agy:
		return mapping, agyAllowedFrom(p)
	case kind == "pi" && p.EventName == "SessionStart":
		mapping.Status, result.Status = piSessionStartStatus, piSessionStartStatus
	}
	return mapping, allowedFrom
}

// sessionEndAllowedFrom is the AllowedFrom list for a SessionEnd that is not
// the process going away (requirement 43): the event is kept (kind
// session_end, this reason) but the unsatisfiable list never lets it stop the
// row. Any other event has no restriction (nil).
func sessionEndAllowedFrom(p payload, reason string) []string {
	if p.EventName == "SessionEnd" && sessionEndInSessionReasons[reason] {
		return noCurrentStatusMatches
	}
	return nil
}

// newHookWrite is the status write a resolved hook asks for. An event that is
// not a status (a Copilot errorOccurred, a notification of another type) is
// recorded, never applied. A hook of a launch deck has replaced is recorded,
// never applied, by the same mechanism: the unsatisfiable AllowedFrom makes the
// status write a no-op inside the store's own transaction, so the row is never
// wrong even momentarily and nothing has to repair it after.
func newHookWrite(mapping Mapping, session store.Session, reason, eventKind string, allowedFrom []string, injectedLaunchGeneration string, result *Result) hookWrite {
	write := hookWrite{status: mapping.Status, reason: reason, eventKind: eventKind, allowedFrom: allowedFrom}
	if write.status == "" {
		write.status = session.Status
		write.allowedFrom = noCurrentStatusMatches
	}
	if supersededLaunch(session.LaunchGeneration, injectedLaunchGeneration) {
		result.Superseded = true
		write.allowedFrom = noCurrentStatusMatches
		write.eventKind = supersededEventKind(mapping.Kind)
		write.reason = supersededReason(session.LaunchGeneration, injectedLaunchGeneration)
	}
	return write
}

// adoptAfterHook hands a landed trigger hook's row to origin.Adopt. A hook of
// a launch deck has replaced describes a pane that is gone, so it triggers
// nothing.
func adoptAfterHook(ctx context.Context, origin Origin, p payload, before store.NameGuard, result Result) {
	if origin.Adopt == nil || result.Superseded {
		return
	}
	if !AdoptionTrigger(p.EventName) && !p.carriesSessionName() {
		return
	}
	origin.Adopt(ctx, result.SessionID, p.adoptHint(before))
}

// adoptHint is what this hook adds to the adoption of its row. before holds
// the row's guard values from its lookup, taken before the hook was stored.
func (p payload) adoptHint(before store.NameGuard) AdoptHint {
	return AdoptHint{TranscriptPath: p.TranscriptFile, SessionTitle: p.harnessTitle(), NoName: p.noName, Before: before}
}

// carriesSessionName reports a SessionStart that says what Pi's session is
// called, or that it has no name: the one hook outside AdoptionTrigger that
// triggers an adoption.
func (p payload) carriesSessionName() bool {
	return p.EventName == "SessionStart" && (p.SessionName != "" || p.noName)
}

// reportsNoName reports a payload of a row of kind that says its harness holds
// no name: Pi's SessionStart without session_name and its cleared name change.
func (p payload) reportsNoName(kind string) bool {
	if kind != "pi" || p.harnessTitle() != "" {
		return false
	}
	return p.EventName == "SessionStart" || (p.EventName == "session_info_changed" && p.Cleared)
}

// harnessTitle is the name the payload reports a human chose: Claude's
// session_title, or Pi's session_name (SessionStart) and name
// (session_info_changed). A cleared Pi name carries no title.
func (p payload) harnessTitle() string {
	switch {
	case p.SessionTitle != "":
		return p.SessionTitle
	case p.EventName == "SessionStart":
		return p.SessionName
	case p.EventName == "session_info_changed" && !p.Cleared:
		return p.Name
	}
	return ""
}

// hookWrite is the status write one hook resolves to.
type hookWrite struct {
	status, reason, eventKind string
	allowedFrom               []string
}

// persistHook follows the conversation, writes the status and its event, and
// records a Copilot transcript. A superseded launch does only the write.
func persistHook(ctx context.Context, db Store, p payload, mapping Mapping, session store.Session, raw []byte, origin Origin, at int64, w hookWrite, result Result) (Result, error) {
	if !result.Superseded {
		if err := followConversation(ctx, db, p, session, origin.Follow, at); err != nil {
			return result, err
		}
	}
	if err := db.UpdateSessionStatus(ctx, store.StatusUpdateInput{
		EventSeq:               &result.EventSeq,
		SessionID:              session.ID,
		Status:                 w.status,
		Reason:                 w.reason,
		Source:                 "hook",
		At:                     at,
		EventKind:              w.eventKind,
		Payload:                string(raw),
		LastMessage:            payloadField(p, mapping.MessageField),
		UsedConversationID:     usedConversation(p, w.eventKind),
		AllowedCurrentStatuses: w.allowedFrom,
		AdvancesHookClock:      !result.Superseded && p.agyToolDone(),
	}); err != nil {
		return result, fmt.Errorf("apply %s hook: %w", p.EventName, err)
	}
	if result.Superseded {
		return result, nil
	}
	return result, recordCopilotTranscript(ctx, db, p, origin.CopilotRoot, session.ID, at)
}

// usedConversation is the conversation a hook shows deck a message of (R542):
// the one a prompt or stop hook names. A superseded launch's event kind is
// neither, so its hook marks nothing.
func usedConversation(p payload, eventKind string) string {
	if eventKind == "user_prompt_submitted" || eventKind == "stop" {
		return p.ConversationID
	}
	return ""
}

// receiveMismatch records the single event of a Copilot payload whose sessionId
// is not the row's conversation id, and applies nothing: result keeps the
// row's own id and reports no status.
func receiveMismatch(ctx context.Context, db Store, p payload, mapping Mapping, session store.Session, raw []byte, at int64, result Result) (Result, error) {
	result.Status = ""
	result.Reason = mismatchReason(session.ConversationID, p.ConversationID)
	if err := db.UpdateSessionStatus(ctx, store.StatusUpdateInput{
		SessionID:              session.ID,
		Status:                 session.Status,
		Reason:                 result.Reason,
		Source:                 "hook",
		At:                     at,
		EventKind:              mapping.Kind + identityMismatchSuffix,
		Payload:                string(raw),
		AllowedCurrentStatuses: noCurrentStatusMatches,
	}); err != nil {
		return result, fmt.Errorf("record %s identity mismatch: %w", p.EventName, err)
	}
	return result, nil
}

// decodeHook validates Receive's preconditions in their fixed order (store,
// timestamp, JSON payload, supported event name) and returns the decoded
// payload with the event's mapping.
func decodeHook(db Store, raw []byte, event string, at int64) (payload, Mapping, error) {
	if db == nil {
		return payload{}, Mapping{}, errors.New("hook store is required")
	}
	if at == 0 {
		return payload{}, Mapping{}, errors.New("hook timestamp is required")
	}
	var p payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return payload{}, Mapping{}, fmt.Errorf("decode hook payload: %w", err)
	}
	if event != "" {
		return decodeCopilot(p, event)
	}
	if p.isAgy() {
		return decodeAgy(p)
	}
	mapping, ok := Mappings[p.EventName]
	if !ok {
		return payload{}, Mapping{}, unsupportedEvent(p.EventName)
	}
	if p.EventName == "Notification" && !waitingNotifications[p.Notification] {
		// R308/R309: idle_prompt, auth_success and any type deck does not
		// recognise are recorded, never applied. Only a notification that asks
		// the operator something is waiting.
		mapping.Status = ""
	}
	return p, mapping, nil
}

// decodeCopilot reads p as Copilot's payload for the event deck's plugin named:
// the event comes from the environment, the conversation from sessionId.
func decodeCopilot(p payload, event string) (payload, Mapping, error) {
	p.copilot = true
	p.EventName = event
	p.ConversationID = p.CopilotSessionID
	mapping, ok := copilotMapping(event, p)
	if !ok {
		return payload{}, Mapping{}, unsupportedEvent(event)
	}
	return p, mapping, nil
}

// unsupportedEvent rejects an event deck does not take, or does not take for
// the kind of the row it resolved to.
func unsupportedEvent(event string) error {
	return fmt.Errorf("unsupported hook event %q", event)
}

// payloadReason is the reason an event is stored with.
func payloadReason(p payload, mapping Mapping) string {
	if reason := payloadField(p, mapping.ReasonField); reason != "" {
		return reason
	}
	return mapping.Reason
}

// resolveHookTarget finds the row a hook addresses. An unresolved hook is
// preserved as an orphan event (result.Orphan set) and answered with
// ErrUnresolved; a row of a kind that does not take the event, and a shell row,
// are rejected with nothing stored.
func resolveHookTarget(ctx context.Context, db Store, p payload, mapping Mapping, raw []byte, injectedSessionID string, at int64, result *Result) (store.Session, error) {
	session, found, err := resolve(ctx, db, p.ConversationID, injectedSessionID)
	if err != nil {
		return session, err
	}
	if !found {
		result.Orphan = true
		if err := db.RecordOrphanEvent(ctx, store.EventInput{
			At: at, Kind: mapping.Kind, Reason: result.Reason, Payload: string(raw),
		}); err != nil {
			return session, fmt.Errorf("preserve unresolved hook: %w", err)
		}
		return session, fmt.Errorf("%w (conversation_id=%q injected_session_id=%q)", ErrUnresolved, p.ConversationID, injectedSessionID)
	}
	if mapping.Agents != nil && !slices.Contains(mapping.Agents, session.Agent) {
		*result = Result{}
		return session, unsupportedEvent(p.EventName)
	}
	if session.Agent == "shell" {
		return session, fmt.Errorf("hook target %q is a shell session", session.ID)
	}
	return session, nil
}

// namesConversation reports an event whose conversation id is the one the pane
// is now on: a SessionStart, and Antigravity's PreInvocation, since a resumed
// agy conversation sends no SessionStart.
func (p payload) namesConversation() bool {
	return p.EventName == "SessionStart" || (p.agy && p.EventName == "PreInvocation")
}

// followConversation moves the row onto the live conversation of a hook that
// names it (see namesConversation). An id that is not one plain path component
// (it holds a separator or a glob character, R460) is never stored.
// A hook that changes the conversation and carries its name commits the two
// together through follow.
func followConversation(ctx context.Context, db Store, p payload, session store.Session, follow FollowFunc, at int64) error {
	if !p.namesConversation() || p.ConversationID == "" || p.ConversationID == session.ConversationID || !agent.SafeConversationID(p.ConversationID) {
		return nil
	}
	// Requirement 44: the row deck already owns follows the live
	// conversation, independent of whether the status transition is itself
	// allowed from the row's current state. A superseded launch is the
	// exception (the caller skips this): its conversation belongs to the
	// replaced pane, so moving the row's identity onto it would hand the row
	// the id of a conversation that is already over.
	handled, err := followNamed(ctx, p, session, follow)
	if err != nil {
		// Never the id without its name: neither was committed, and setting
		// the id here would record a half of the change.
		return fmt.Errorf("update conversation id and name: %w", err)
	}
	if handled {
		return nil
	}
	if err := db.SetConversationID(ctx, session.ID, p.ConversationID, "hook", at); err != nil {
		return fmt.Errorf("update conversation id: %w", err)
	}
	return nil
}

// followNamed hands a conversation change to follow when the hook carries a
// name of the new conversation, or says it has none.
func followNamed(ctx context.Context, p payload, session store.Session, follow FollowFunc) (handled bool, err error) {
	if follow == nil || (p.harnessTitle() == "" && !p.noName) {
		return false, nil
	}
	return follow(ctx, session.ID, p.ConversationID, p.adoptHint(session.NameGuard()))
}

func payloadField(p payload, name string) string {
	switch name {
	case "source":
		return p.Source
	case "notification_type":
		return p.Notification
	case "error_type":
		return p.ErrorType
	case "reason":
		return p.EndReason
	case "last_assistant_message":
		return p.LastMessage
	case "tool_name":
		return p.ToolName
	case "stopReason":
		return p.StopReason
	default:
		return ""
	}
}

func resolve(ctx context.Context, db Store, conversationID, injectedSessionID string) (store.Session, bool, error) {
	// Every row deck still retains, archived ones included: an archived row
	// is hidden from the sidebar, not disowned, and SPEC §8.1's two keys both
	// name a row that exists. Resolving against the sidebar's own query
	// (ListSessions, which also requires archived_at = 0) meant a live agent
	// behind the `/` filter had its every hook recorded as an orphan with
	// session_id NULL while its status column froze -- issue #8, whose
	// captured banner named a correct conversation id AND a correct injected
	// row id. Tombstoned rows stay unresolvable (deleted_at = 0 is still in
	// the accessor's WHERE clause): a row awaiting the reaper is deliberately
	// no longer a hook target.
	sessions, err := db.ListSessionsIncludingArchived(ctx)
	if err != nil {
		return store.Session{}, false, fmt.Errorf("list sessions for hook resolution: %w", err)
	}
	if conversationID != "" {
		var match store.Session
		matches := 0
		for _, session := range sessions {
			if session.ConversationID == conversationID {
				match = session
				matches++
			}
		}
		if matches == 1 {
			return match, true, nil
		}
		// A duplicate conversation id is not safe to guess. Continue to the
		// injected row identity, which is the specified fallback and can
		// disambiguate an otherwise corrupt/legacy store.
	}
	for _, session := range sessions {
		if injectedSessionID != "" && session.ID == injectedSessionID {
			return session, true, nil
		}
	}
	return store.Session{}, false, nil
}
