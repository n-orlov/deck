package audit

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/config"
)

func TestJSONLRecordsTransitionsAndLaunchAudit(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	clock, err := config.NewClock("2030-01-02T03:04:05Z", "")
	if err != nil {
		t.Fatal(err)
	}
	logger, err := New(config.Paths{Home: home, LogDir: filepath.Join(home, "log")}, clock)
	if err != nil {
		t.Fatal(err)
	}
	if err := logger.Transition("session-1", "session.stopped"); err != nil {
		t.Fatal(err)
	}
	if err := logger.Launch("session-1", []string{"env", "MODE=fast", "/bin/sh", "-lc", "echo hello"}, map[string]string{"SECRET_TOKEN": "must-not-appear", "MODE": "fast"}); err != nil {
		t.Fatal(err)
	}

	file, err := os.Open(logger.Path())
	if err != nil {
		t.Fatalf("open JSONL audit log: %v", err)
	}
	defer file.Close()
	var records []map[string]any
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var record map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			t.Fatalf("line is not one JSON object: %v", err)
		}
		records = append(records, record)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("record count = %d, want 2", len(records))
	}
	transition, launch := records[0], records[1]
	if transition["event"] != "session.stopped" || transition["session_id"] != "session-1" {
		t.Errorf("transition = %#v", transition)
	}
	if launch["event"] != "launch" || launch["session_id"] != "session-1" {
		t.Errorf("launch envelope = %#v", launch)
	}
	if got := launch["argv"]; !equalJSONStrings(got, []string{"env", "MODE=fast", "/bin/sh", "-lc", "echo hello"}) {
		t.Errorf("launch argv = %#v", got)
	}
	if got := launch["env_keys"]; !equalJSONStrings(got, []string{"MODE", "SECRET_TOKEN"}) {
		t.Errorf("launch env keys = %#v", got)
	}
	contents, err := os.ReadFile(logger.Path())
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) == "" || contains(string(contents), "must-not-appear") {
		t.Errorf("environment values leaked to log: %q", contents)
	}
}

func TestDurationAdvancesWithFrozenWallClock(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	clock, err := config.NewClock("2030-01-02T03:04:05Z", "")
	if err != nil {
		t.Fatal(err)
	}
	logger, err := New(config.Paths{Home: home, LogDir: filepath.Join(home, "log")}, clock)
	if err != nil {
		t.Fatal(err)
	}
	if err := logger.Event("started"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)
	if err := logger.Event("finished"); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(logger.Path())
	if err != nil {
		t.Fatal(err)
	}
	var records []map[string]any
	for _, line := range splitLines(string(data)) {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		records = append(records, record)
	}
	if records[0]["timestamp"] != records[1]["timestamp"] {
		t.Errorf("frozen timestamps differ: %v, %v", records[0]["timestamp"], records[1]["timestamp"])
	}
	first, second := records[0]["duration_ms"].(float64), records[1]["duration_ms"].(float64)
	if first < 1 || second <= first {
		t.Errorf("durations must be positive and advancing: %v, %v", first, second)
	}
}

func TestHookStoreWriteMeasuresOnlyCallbackWithMonotonicClock(t *testing.T) {
	t.Parallel()
	clock, err := config.NewClock("2030-01-02T03:04:05Z", "")
	if err != nil {
		t.Fatal(err)
	}
	logger, err := New(config.Paths{LogDir: filepath.Join(t.TempDir(), "log")}, clock)
	if err != nil {
		t.Fatal(err)
	}

	base := time.Unix(100, 0)
	callbackRan := false
	monotonicCalls := 0
	logger.monotonicNow = func() time.Time {
		monotonicCalls++
		switch monotonicCalls {
		case 1:
			if callbackRan {
				t.Fatal("duration started after the store callback")
			}
			return base
		case 2:
			if !callbackRan {
				t.Fatal("duration ended before the store callback")
			}
			return base.Add(7250 * time.Microsecond)
		default:
			t.Fatalf("monotonic clock called %d times, want exactly twice", monotonicCalls)
			return time.Time{}
		}
	}
	if err := logger.HookStoreWrite("session-1", func() error {
		callbackRan = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(logger.Path())
	if err != nil {
		t.Fatal(err)
	}
	var record map[string]any
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatalf("decode hook store audit: %v", err)
	}
	if record["event"] != "hook.store_write" || record["session_id"] != "session-1" {
		t.Fatalf("hook store audit envelope = %#v", record)
	}
	if got := record["store_duration_ms"]; got != 7.25 {
		t.Fatalf("store_duration_ms = %v, want callback span 7.25", got)
	}
	if _, exists := record["duration_ms"]; exists {
		t.Fatalf("hook store audit reused process-lifetime duration_ms: %#v", record)
	}
	if record["timestamp"] != "2030-01-02T03:04:05Z" || record["succeeded"] != true {
		t.Fatalf("hook store audit metadata = %#v", record)
	}
}

func TestHookStoreWriteAuditsFailedOrphanWrite(t *testing.T) {
	t.Parallel()
	clock, _ := config.NewClock("", "")
	logger, err := New(config.Paths{LogDir: filepath.Join(t.TempDir(), "log")}, clock)
	if err != nil {
		t.Fatal(err)
	}
	storeErr := errors.New("store rejected hook")
	if err := logger.HookStoreWrite("", func() error { return storeErr }); !errors.Is(err, storeErr) {
		t.Fatalf("HookStoreWrite error = %v, want %v", err, storeErr)
	}
	data, err := os.ReadFile(logger.Path())
	if err != nil {
		t.Fatal(err)
	}
	var record map[string]any
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	if record["succeeded"] != false {
		t.Fatalf("failed hook record = %#v", record)
	}
	if _, exists := record["session_id"]; exists {
		t.Fatalf("orphan hook acquired a session id: %#v", record)
	}
	if _, exists := record["store_duration_ms"]; !exists {
		t.Fatalf("failed hook lacks operation duration: %#v", record)
	}
}

func TestSessionAuditRequiresSessionID(t *testing.T) {
	t.Parallel()
	clock, _ := config.NewClock("", "")
	logger, err := New(config.Paths{LogDir: filepath.Join(t.TempDir(), "log")}, clock)
	if err != nil {
		t.Fatal(err)
	}
	if err := logger.Transition("", "session.stopped"); err == nil {
		t.Error("Transition accepted empty session id")
	}
	if err := logger.Launch("", nil, nil); err == nil {
		t.Error("Launch accepted empty session id")
	}
}

func equalJSONStrings(value any, want []string) bool {
	got, ok := value.([]any)
	if !ok || len(got) != len(want) {
		return false
	}
	for i := range want {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func contains(value, needle string) bool {
	return len(needle) > 0 && len(value) >= len(needle) && (func() bool { return index(value, needle) >= 0 })()
}

func index(value, needle string) int {
	for i := 0; i+len(needle) <= len(value); i++ {
		if value[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}

func splitLines(value string) []string {
	var lines []string
	start := 0
	for i := 0; i < len(value); i++ {
		if value[i] == '\n' {
			if i > start {
				lines = append(lines, value[start:i])
			}
			start = i + 1
		}
	}
	if start < len(value) {
		lines = append(lines, value[start:])
	}
	return lines
}

func TestOutputLinesCarryTheirFieldsAndTheEnvelope(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	clock, err := config.NewClock("2030-01-02T03:04:05Z", "")
	if err != nil {
		t.Fatal(err)
	}
	logger, err := New(config.Paths{Home: home, LogDir: filepath.Join(home, "log")}, clock)
	if err != nil {
		t.Fatal(err)
	}
	if err := logger.OutputRecorded("s1", OutputRecordedRecord{OldLastOutputAt: 1000, NewLastOutputAt: 2000, WindowActivity: 2, Bucket: 0, PaneSize: "80x24", BaselinePaneSize: "60x24", DiscountSpan: true}); err != nil {
		t.Fatal(err)
	}
	if err := logger.OutputRebaselined("s1", "80x24", "60x24"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(logger.Path())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2: %s", len(lines), data)
	}
	for _, want := range []string{`"event":"output.recorded"`, `"session_id":"s1"`, `"old_last_output_at":1000`, `"new_last_output_at":2000`, `"window_activity":2`, `"bucket":0`, `"pane_size":"80x24"`, `"baseline_pane_size":"60x24"`, `"discount_span":true`} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("output.recorded %s lacks %s", lines[0], want)
		}
	}
	for _, want := range []string{`"event":"output.rebaselined"`, `"session_id":"s1"`, `"old_size":"80x24"`, `"new_size":"60x24"`} {
		if !strings.Contains(lines[1], want) {
			t.Errorf("output.rebaselined %s lacks %s", lines[1], want)
		}
	}
}

func TestCtlGroupWritesOneLineNamingTheGroupAndNoSession(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	clock, err := config.NewClock("2030-01-02T03:04:05Z", "")
	if err != nil {
		t.Fatal(err)
	}
	logger, err := New(config.Paths{Home: home, LogDir: filepath.Join(home, "log")}, clock)
	if err != nil {
		t.Fatal(err)
	}
	if err := logger.CtlGroup("move", "crew", 2); err != nil {
		t.Fatal(err)
	}
	if err := logger.CtlGroup("", "crew", 0); err == nil {
		t.Error("an empty subcommand was accepted")
	}
	raw, err := os.ReadFile(logger.Path())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	var line map[string]any
	if len(lines) != 1 || json.Unmarshal([]byte(lines[0]), &line) != nil {
		t.Fatalf("log = %q, want exactly one JSON line", raw)
	}
	if line["event"] != "ctl.group.move" || line["group"] != "crew" || line["sessions"] != float64(2) || line["session_id"] != nil || line["timestamp"] == nil {
		t.Errorf("line = %v", line)
	}
}

func TestDeferredLoggerCreatesTheLogOnItsFirstRecord(t *testing.T) {
	t.Parallel()
	clock, err := config.NewClock("2030-01-02T03:04:05Z", "")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	dir := filepath.Join(root, "state", "log")
	logger := NewDeferred(config.Paths{LogDir: dir}, clock)
	if _, err := os.Stat(filepath.Join(root, "state")); !os.IsNotExist(err) {
		t.Fatalf("a logger without a record created its directory (stat: %v)", err)
	}
	for _, event := range []string{"first", "second"} {
		if err := logger.Event(event); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, "deck.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if lines := splitLines(string(data)); len(lines) != 2 {
		t.Fatalf("log holds %d lines, want 2:\n%s", len(lines), data)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("log directory %v, %v; want mode 0700", info, err)
	}
	if NewDeferred(config.Paths{LogDir: dir}, nil) != nil {
		t.Error("a logger without a clock")
	}
}

func TestDeferredLoggerReportsADirectoryItCannotCreate(t *testing.T) {
	t.Parallel()
	clock, err := config.NewClock("", "")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := NewDeferred(config.Paths{LogDir: filepath.Join(file, "log")}, clock).Event("lost"); err == nil {
		t.Fatal("no error for a directory below a file")
	}
}
