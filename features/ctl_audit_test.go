package features

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/cucumber/godog"
)

func registerCtlAuditSteps(sc *godog.ScenarioContext) {
	sc.Step(`^the state database session "([^"]+)" is set to the status "([^"]+)" the way its hook does$`, func(ctx context.Context, name, status string) error {
		h, err := assertionHarness(ctx)
		if err != nil {
			return err
		}
		return ctlSetStatus(ctx, h, name, status)
	})
	sc.Step(`^the state database holds (\d+) events? of kind "([^"]+)" for session "([^"]+)"$`, ctlEventsOfKind)
	sc.Step(`^the audit log holds (\d+) lines? of event "([^"]+)" for session "([^"]+)"$`, ctlAuditLinesOfEvent)
	sc.Step(`^the "([^"]+)" event of session "([^"]+)" records the message "((?:[^"\\]|\\.)+)" as its byte length and the first 12 hex digits of its SHA-256$`, ctlEventRecordsDigest)
	sc.Step(`^the "([^"]+)" audit line of session "([^"]+)" records the message "((?:[^"\\]|\\.)+)" as its byte length and the first 12 hex digits of its SHA-256$`, ctlAuditRecordsDigest)
	sc.Step(`^the "([^"]+)" event and audit line of session "([^"]+)" carry no message$`, ctlRecordsCarryNoMessage)
	sc.Step(`^the audit log line count is recorded$`, ctlRecordAuditLineCount)
	sc.Step(`^the audit log line count is unchanged$`, ctlAuditLineCountUnchanged)
	sc.Step(`^the state database holds (\d+) events whose kind starts with "([^"]+)"$`, ctlEventKindPrefixCount)
	sc.Step(`^the audit log holds (\d+) lines whose event starts with "([^"]+)"$`, ctlAuditEventPrefixCount)
}

// ctlDigestOf is what a message is recorded as: its byte length and the first
// 12 hex digits of its SHA-256.
func ctlDigestOf(written string) (int, string) {
	text := ctlMessageText(written)
	sum := sha256.Sum256([]byte(text))
	return len(text), hex.EncodeToString(sum[:])[:12]
}

// ctlSessionIDByName is the id of the row named name, tombstoned or not.
func ctlSessionIDByName(h *ScenarioHarness, name string) (string, error) {
	db, err := ctlOpenStore(h)
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close() }()
	var id string
	if err := db.DB().QueryRow(`SELECT id FROM sessions WHERE name = ?`, name).Scan(&id); err != nil {
		return "", fmt.Errorf("no session row named %q: %w", name, err)
	}
	return id, nil
}

// ctlEventRows is the (reason, payload) of every events row of kind for the session.
func ctlEventRows(h *ScenarioHarness, name, kind string) ([][2]string, error) {
	id, err := ctlSessionIDByName(h, name)
	if err != nil {
		return nil, err
	}
	db, err := ctlOpenStore(h)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	rows, err := db.DB().Query(`SELECT coalesce(reason, ''), coalesce(payload, '') FROM events WHERE session_id = ? AND kind = ? ORDER BY seq`, id, kind)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out [][2]string
	for rows.Next() {
		var row [2]string
		if err := rows.Scan(&row[0], &row[1]); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func ctlEventsOfKind(ctx context.Context, want int, kind, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	rows, err := ctlEventRows(h, name, kind)
	if err != nil {
		return err
	}
	if len(rows) != want {
		return fmt.Errorf("the events table holds %d rows of kind %q for session %q, want %d", len(rows), kind, name, want)
	}
	return nil
}

// ctlAuditLines is every line of the profile's audit log, decoded.
func ctlAuditLines(h *ScenarioHarness) ([]map[string]any, error) {
	file, err := os.Open(filepath.Join(h.Home, "log", "deck.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	var lines []map[string]any
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1<<20), 1<<20)
	for scanner.Scan() {
		var line map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &line); err != nil {
			return nil, fmt.Errorf("audit line %q is not JSON: %w", scanner.Text(), err)
		}
		lines = append(lines, line)
	}
	return lines, scanner.Err()
}

func ctlAuditLinesFor(h *ScenarioHarness, event, name string) ([]map[string]any, error) {
	id, err := ctlSessionIDByName(h, name)
	if err != nil {
		return nil, err
	}
	all, err := ctlAuditLines(h)
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for _, line := range all {
		if line["event"] == event && line["session_id"] == id {
			out = append(out, line)
		}
	}
	return out, nil
}

func ctlAuditLinesOfEvent(ctx context.Context, want int, event, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	lines, err := ctlAuditLinesFor(h, event, name)
	if err != nil {
		return err
	}
	if len(lines) != want {
		return fmt.Errorf("the audit log holds %d %q lines for session %q, want %d", len(lines), event, name, want)
	}
	return nil
}

// ctlOneDigest decodes the {"bytes","sha256"} object a record holds and
// compares it with the digest of the message.
func ctlOneDigest(where string, digest any, written string) error {
	object, ok := digest.(map[string]any)
	if !ok {
		return fmt.Errorf("%s holds no message digest object: %v", where, digest)
	}
	wantBytes, wantHash := ctlDigestOf(written)
	if got, _ := object["bytes"].(float64); int(got) != wantBytes {
		return fmt.Errorf("%s records %v bytes, want %d", where, object["bytes"], wantBytes)
	}
	if object["sha256"] != wantHash {
		return fmt.Errorf("%s records the hash %v, want %s", where, object["sha256"], wantHash)
	}
	if len(object) != 2 {
		return fmt.Errorf("%s records more than a length and a hash: %v", where, object)
	}
	return nil
}

func ctlEventRecordsDigest(ctx context.Context, kind, name, written string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	rows, err := ctlEventRows(h, name, kind)
	if err != nil {
		return err
	}
	if len(rows) != 1 {
		return fmt.Errorf("the events table holds %d rows of kind %q for %q, want 1", len(rows), kind, name)
	}
	var payload any
	if err := json.Unmarshal([]byte(rows[0][1]), &payload); err != nil {
		return fmt.Errorf("the payload of the %q event is not JSON: %q", kind, rows[0][1])
	}
	return ctlOneDigest("the payload of the "+kind+" event", payload, written)
}

func ctlAuditRecordsDigest(ctx context.Context, event, name, written string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	lines, err := ctlAuditLinesFor(h, event, name)
	if err != nil {
		return err
	}
	if len(lines) != 1 {
		return fmt.Errorf("the audit log holds %d %q lines for %q, want 1", len(lines), event, name)
	}
	return ctlOneDigest("the "+event+" audit line", lines[0]["message"], written)
}

func ctlRecordsCarryNoMessage(ctx context.Context, kind, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	rows, err := ctlEventRows(h, name, kind)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row[1] != "" {
			return fmt.Errorf("the %q event carries a payload %q, want none", kind, row[1])
		}
	}
	lines, err := ctlAuditLinesFor(h, kind, name)
	if err != nil {
		return err
	}
	for _, line := range lines {
		if _, has := line["message"]; has {
			return fmt.Errorf("the %q audit line carries a message: %v", kind, line)
		}
	}
	return nil
}

// ctlAuditLineCounts remembers, per scenario, the audit log's line count.
var (
	ctlAuditLineCounts   = map[*ScenarioHarness]int{}
	ctlAuditLineCountsMu sync.Mutex
)

func ctlRecordAuditLineCount(ctx context.Context) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	lines, err := ctlAuditLines(h)
	if err != nil {
		return err
	}
	ctlAuditLineCountsMu.Lock()
	ctlAuditLineCounts[h] = len(lines)
	ctlAuditLineCountsMu.Unlock()
	return nil
}

func ctlAuditLineCountUnchanged(ctx context.Context) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	ctlAuditLineCountsMu.Lock()
	want, ok := ctlAuditLineCounts[h]
	ctlAuditLineCountsMu.Unlock()
	if !ok {
		return errors.New("no audit line count was recorded in this scenario")
	}
	lines, err := ctlAuditLines(h)
	if err != nil {
		return err
	}
	if len(lines) != want {
		added := lines[want:]
		return fmt.Errorf("the audit log grew from %d to %d lines: %v", want, len(lines), added)
	}
	return nil
}

func ctlEventKindPrefixCount(ctx context.Context, want int, prefix string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := ctlOpenStore(h)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	var got int
	if err := db.DB().QueryRow(`SELECT count(*) FROM events WHERE substr(kind, 1, ?) = ?`, len(prefix), prefix).Scan(&got); err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("the events table holds %d rows whose kind starts with %q, want %d", got, prefix, want)
	}
	return nil
}

func ctlAuditEventPrefixCount(ctx context.Context, want int, prefix string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	lines, err := ctlAuditLines(h)
	if err != nil {
		return err
	}
	got := 0
	for _, line := range lines {
		if event, _ := line["event"].(string); strings.HasPrefix(event, prefix) {
			got++
		}
	}
	if got != want {
		return fmt.Errorf("the audit log holds %d lines whose event starts with %q, want %d", got, prefix, want)
	}
	return nil
}
