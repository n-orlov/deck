// Package audit writes deck's append-only structured observability log.
package audit

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/n-orlov/deck/internal/config"
)

const fileName = "deck.jsonl"

// Logger appends one JSON object per line to $DECK_HOME/log/deck.jsonl.  It is
// safe for concurrent callers in one process. The append flag also means that
// independently started deck clients never truncate prior audit records. A log
// that reached its size limit is rotated before the next append (R516).
type Logger struct {
	path         string
	makeDir      bool // create path's directory before each append
	clock        *config.Clock
	monotonicNow func() time.Time
	mu           sync.Mutex
}

// Record is the common envelope for every audit line. DurationMS is deliberately
// derived from Clock.Elapsed rather than its wall clock, so it remains useful
// when DECK_CLOCK freezes displayed timestamps.
type Record struct {
	Event      string `json:"event"`
	SessionID  string `json:"session_id,omitempty"`
	Timestamp  string `json:"timestamp"`
	DurationMS int64  `json:"duration_ms,omitempty"`
}

// LaunchRecord is written for every command launched in a pane. EnvKeys holds
// names only: callers must not put environment values in the audit log.
type LaunchRecord struct {
	Record
	Argv    []string `json:"argv"`
	EnvKeys []string `json:"env_keys"`
}

// HookStoreWriteRecord reports the duration of exactly one hook's store
// callback. StoreDurationMS is separate from Record.DurationMS: the latter is
// process lifetime, while this value excludes hook parsing, store setup,
// notification work, and the audit append itself.
type HookStoreWriteRecord struct {
	Record
	StoreDurationMS float64 `json:"store_duration_ms"`
	Succeeded       bool    `json:"succeeded"`
}

// OutputRecordedRecord is written for every last_output_at write the output
// clock makes (R413). It carries the numbers that explain the write and never
// the captured pane text or a hash of it. The old value is 0 for a session
// that had no output yet.
type OutputRecordedRecord struct {
	Record
	OldLastOutputAt  int64  `json:"old_last_output_at"`
	NewLastOutputAt  int64  `json:"new_last_output_at"`
	WindowActivity   int64  `json:"window_activity"`
	Bucket           int64  `json:"bucket"`
	PaneSize         string `json:"pane_size"`
	BaselinePaneSize string `json:"baseline_pane_size"`
	DiscountSpan     bool   `json:"discount_span"`
}

// OutputRebaselinedRecord is written when the output clock re-baselines a pane
// whose size differs from its stored reading's (R409, R413).
type OutputRebaselinedRecord struct {
	Record
	OldSize string `json:"old_size"`
	NewSize string `json:"new_size"`
}

// MessageDigest stands for a message that was sent: its length in bytes and the
// first 12 hex digits of its SHA-256. The text is never recorded.
type MessageDigest struct {
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// CtlRecord is written for each changing `-ctl` verb: the event is
// ctl.<verb>, and Message is set for a verb that carried one (new, send).
type CtlRecord struct {
	Record
	Message *MessageDigest `json:"message,omitempty"`
}

// Ctl appends one ctl.<verb> line for the session the verb changed.
func (l *Logger) Ctl(sessionID, verb string, message *MessageDigest) error {
	if sessionID == "" || verb == "" {
		return fmt.Errorf("audit ctl requires a session id and a verb")
	}
	return l.write(CtlRecord{
		Record:  Record{Event: "ctl." + verb, SessionID: sessionID, Timestamp: l.clock.Now().Format(time.RFC3339Nano), DurationMS: positiveMilliseconds(l.clock.Elapsed())},
		Message: message,
	})
}

// CtlGroupRecord is written once for each changing `-ctl group` subcommand: the
// event is ctl.group.<sub>, Group is the group's name (the new name of a
// rename, the target of a move) and Sessions the count of sessions a move
// changed. It carries no session id: one call may touch several sessions or none.
type CtlGroupRecord struct {
	Record
	Group    string `json:"group"`
	Sessions int    `json:"sessions,omitempty"`
}

// CtlGroup appends one ctl.group.<sub> line.
func (l *Logger) CtlGroup(sub, group string, sessions int) error {
	if sub == "" {
		return fmt.Errorf("audit ctl group requires a subcommand")
	}
	return l.write(CtlGroupRecord{
		Record: Record{Event: "ctl.group." + sub, Timestamp: l.clock.Now().Format(time.RFC3339Nano), DurationMS: positiveMilliseconds(l.clock.Elapsed())},
		Group:  group, Sessions: sessions,
	})
}

// OutputRecorded appends one output.recorded line.
func (l *Logger) OutputRecorded(sessionID string, rec OutputRecordedRecord) error {
	rec.Record = Record{Event: "output.recorded", SessionID: sessionID, Timestamp: l.clock.Now().Format(time.RFC3339Nano), DurationMS: positiveMilliseconds(l.clock.Elapsed())}
	return l.write(rec)
}

// OutputRebaselined appends one output.rebaselined line.
func (l *Logger) OutputRebaselined(sessionID, oldSize, newSize string) error {
	return l.write(OutputRebaselinedRecord{
		Record:  Record{Event: "output.rebaselined", SessionID: sessionID, Timestamp: l.clock.Now().Format(time.RFC3339Nano), DurationMS: positiveMilliseconds(l.clock.Elapsed())},
		OldSize: oldSize, NewSize: newSize,
	})
}

// New creates the log directory if needed and returns a logger rooted at paths.
// It intentionally does not retain an open descriptor: each append is visible
// promptly to another deck client or an external black-box observer.
func New(paths config.Paths, clock *config.Clock) (*Logger, error) {
	if clock == nil {
		return nil, fmt.Errorf("audit logger requires a clock")
	}
	if err := os.MkdirAll(paths.LogDir, 0o700); err != nil {
		return nil, fmt.Errorf("create audit log directory: %w", err)
	}
	return &Logger{path: filepath.Join(paths.LogDir, fileName), clock: clock, monotonicNow: time.Now}, nil
}

// NewDeferred is New for a caller that seldom has anything to record: nothing
// is created until the first append, so a process that only reads leaves no log
// directory. A nil clock gives a nil logger.
func NewDeferred(paths config.Paths, clock *config.Clock) *Logger {
	if clock == nil {
		return nil
	}
	return &Logger{path: filepath.Join(paths.LogDir, fileName), makeDir: true, clock: clock, monotonicNow: time.Now}
}

// Path returns the JSONL file path for external observers and diagnostics.
func (l *Logger) Path() string { return l.path }

// Transition records a session state transition. sessionID is required because
// a transition always applies to one durable session.
func (l *Logger) Transition(sessionID, event string) error {
	if sessionID == "" {
		return fmt.Errorf("audit transition requires a session id")
	}
	return l.write(Record{Event: event, SessionID: sessionID, Timestamp: l.clock.Now().Format(time.RFC3339Nano), DurationMS: positiveMilliseconds(l.clock.Elapsed())})
}

// Event records an event that may not belong to a session, such as startup.
func (l *Logger) Event(event string) error {
	return l.write(Record{Event: event, Timestamp: l.clock.Now().Format(time.RFC3339Nano), DurationMS: positiveMilliseconds(l.clock.Elapsed())})
}

// Launch records the exact argv and resolved environment variable names. It
// copies and sorts key names, producing deterministic output and preventing a
// mutable caller slice from changing the record during encoding.
func (l *Logger) Launch(sessionID string, argv []string, env map[string]string) error {
	if sessionID == "" {
		return fmt.Errorf("audit launch requires a session id")
	}
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return l.write(LaunchRecord{
		Record: Record{Event: "launch", SessionID: sessionID, Timestamp: l.clock.Now().Format(time.RFC3339Nano), DurationMS: positiveMilliseconds(l.clock.Elapsed())},
		Argv:   append([]string(nil), argv...), EnvKeys: keys,
	})
}

// HookStoreWrite runs one hook store transaction callback and audits only that
// callback's monotonic duration. Callers must put no parsing, database opening,
// notification, liveness, or other hook work inside write. An empty sessionID is
// valid for an orphan hook. Failed writes are timed and audited too; their store
// error remains the primary returned error.
func (l *Logger) HookStoreWrite(sessionID string, write func() error) error {
	if write == nil {
		return errors.New("audit hook store write requires a callback")
	}
	started := l.monotonicNow()
	writeErr := write()
	duration := l.monotonicNow().Sub(started)
	if duration < 0 {
		duration = 0
	}
	auditErr := l.write(HookStoreWriteRecord{
		Record: Record{
			Event:     "hook.store_write",
			SessionID: sessionID,
			Timestamp: l.clock.Now().Format(time.RFC3339Nano),
		},
		StoreDurationMS: float64(duration) / float64(time.Millisecond),
		Succeeded:       writeErr == nil,
	})
	if writeErr != nil {
		return errors.Join(writeErr, auditErr)
	}
	return auditErr
}

func positiveMilliseconds(elapsed time.Duration) int64 {
	milliseconds := elapsed.Milliseconds()
	if milliseconds < 1 {
		return 1
	}
	return milliseconds
}

// ensureDir creates the directory a deferred logger has not created yet.
func (l *Logger) ensureDir() error {
	if !l.makeDir {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return fmt.Errorf("create audit log directory: %w", err)
	}
	return nil
}

func (l *Logger) write(value any) error {
	// Marshal first: a failed marshal must not create a partial JSONL line.
	line, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode audit record: %w", err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.ensureDir(); err != nil {
		return err
	}
	l.rotateIfFull()
	file, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open audit log: %w", err)
	}
	if _, err := file.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("append audit record: %w", errors.Join(err, file.Close()))
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close audit log: %w", err)
	}
	return nil
}
