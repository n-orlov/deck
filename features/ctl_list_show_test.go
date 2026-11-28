package features

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/n-orlov/deck/internal/store"
)

func registerCtlListShowSteps(sc *godog.ScenarioContext) {
	sc.Step(`^the state database holds these sessions:$`, ctlSeedSessions)
	sc.Step(`^the state database session "([^"]+)" is deleted$`, ctlDeleteSeededSession)
	sc.Step(`^deck stdout is one JSON array of (\d+) objects$`, ctlStdoutIsArray)
	sc.Step(`^deck stdout is one JSON object$`, ctlStdoutIsObject)
	sc.Step(`^every JSON object in deck stdout has exactly the keys "([^"]+)"$`, ctlJSONHasExactKeys)
	sc.Step(`^the JSON object for session "([^"]+)" has "([^"]+)" equal to "([^"]*)"$`, ctlJSONObjectField)
	sc.Step(`^the JSON object for session "([^"]+)" has "([^"]+)" equal to null$`, ctlJSONObjectNull)
	sc.Step(`^deck stdout has (\d+) lines?$`, ctlStdoutLineCount)
	sc.Step(`^a deck stdout line has the fields "([^"]+)"$`, ctlStdoutLineFields)
}

// ctlSeedSessions inserts the table's rows through the store, as a TUI that had
// created them (and later seen their hooks and probes) would have left them.
// Columns: id, name, agent, status, source, cwd, permission, conversation,
// name_source, created (seconds after the epoch).
func ctlSeedSessions(ctx context.Context, table *godog.Table) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := store.OpenPath(h.Home, filepath.Join(h.Home, "state.db"))
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	head := table.Rows[0].Cells
	for _, row := range table.Rows[1:] {
		cell := map[string]string{}
		for i, c := range row.Cells {
			cell[head[i].Value] = c.Value
		}
		created, err := strconv.ParseInt(cell["created"], 10, 64)
		if err != nil {
			return fmt.Errorf("session %q created %q: %w", cell["name"], cell["created"], err)
		}
		conversation := cell["conversation"]
		if conversation == "-" {
			conversation = ""
		}
		at := time.Unix(created, 0).UnixMilli()
		if _, err := db.CreateSession(ctx, store.CreateSessionInput{
			ID: cell["id"], Name: cell["name"], CWD: cell["cwd"], Agent: cell["agent"], CapturedPath: "/usr/bin/" + cell["agent"],
			Status: cell["status"], StatusSource: cell["source"], StatusAt: at, CreatedAt: at,
			NameSource: cell["name_source"], PermissionProfile: cell["permission"], ConversationID: conversation,
		}); err != nil {
			return fmt.Errorf("seed session %q: %w", cell["name"], err)
		}
	}
	return nil
}

func ctlDeleteSeededSession(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := store.OpenPath(h.Home, filepath.Join(h.Home, "state.db"))
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	sessions, err := db.ListSessions(ctx)
	if err != nil {
		return err
	}
	for _, s := range sessions {
		if s.Name == name {
			return db.SoftDeleteSession(ctx, s.ID, time.Now().UnixMilli())
		}
	}
	return fmt.Errorf("no session %q to delete", name)
}

// ctlStdoutDocument decodes the whole of stdout as exactly one JSON document:
// any trailing byte after it, or an empty stdout, is an error.
func ctlStdoutDocument(ctx context.Context) (*ctlRun, any, error) {
	_, run, err := ctlLastRun(ctx)
	if err != nil {
		return nil, nil, err
	}
	dec := json.NewDecoder(strings.NewReader(run.stdout))
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return run, nil, fmt.Errorf("deck %v stdout is not a JSON document: %w (stdout %q)", run.args, err, run.stdout)
	}
	if dec.More() {
		return run, nil, fmt.Errorf("deck %v stdout holds more than one JSON document: %q", run.args, run.stdout)
	}
	return run, doc, nil
}

func ctlStdoutObjects(ctx context.Context) ([]map[string]any, error) {
	run, doc, err := ctlStdoutDocument(ctx)
	if err != nil {
		return nil, err
	}
	switch v := doc.(type) {
	case []any:
		objects := make([]map[string]any, 0, len(v))
		for _, item := range v {
			object, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("deck %v stdout array holds a non-object: %v", run.args, item)
			}
			objects = append(objects, object)
		}
		return objects, nil
	case map[string]any:
		return []map[string]any{v}, nil
	}
	return nil, fmt.Errorf("deck %v stdout is neither an array nor an object: %q", run.args, run.stdout)
}

func ctlStdoutIsArray(ctx context.Context, want int) error {
	run, doc, err := ctlStdoutDocument(ctx)
	if err != nil {
		return err
	}
	array, ok := doc.([]any)
	if !ok {
		return fmt.Errorf("deck %v stdout is not a JSON array: %q", run.args, run.stdout)
	}
	if len(array) != want {
		return fmt.Errorf("deck %v stdout array has %d objects, want %d: %q", run.args, len(array), want, run.stdout)
	}
	return nil
}

func ctlStdoutIsObject(ctx context.Context) error {
	run, doc, err := ctlStdoutDocument(ctx)
	if err != nil {
		return err
	}
	if _, ok := doc.(map[string]any); !ok {
		return fmt.Errorf("deck %v stdout is not a JSON object: %q", run.args, run.stdout)
	}
	return nil
}

func ctlJSONHasExactKeys(ctx context.Context, keys string) error {
	objects, err := ctlStdoutObjects(ctx)
	if err != nil {
		return err
	}
	want := strings.Split(keys, ",")
	sort.Strings(want)
	for _, object := range objects {
		var got []string
		for k := range object {
			got = append(got, k)
		}
		sort.Strings(got)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			return fmt.Errorf("JSON object has keys %v, want exactly %v", got, want)
		}
	}
	return nil
}

func ctlObjectFor(ctx context.Context, name string) (map[string]any, error) {
	objects, err := ctlStdoutObjects(ctx)
	if err != nil {
		return nil, err
	}
	for _, object := range objects {
		if object["name"] == name {
			return object, nil
		}
	}
	return nil, fmt.Errorf("no JSON object for session %q in %v", name, objects)
}

func ctlJSONObjectField(ctx context.Context, name, key, want string) error {
	object, err := ctlObjectFor(ctx, name)
	if err != nil {
		return err
	}
	if got, ok := object[key].(string); !ok || got != want {
		return fmt.Errorf("session %q JSON %q = %v, want %q", name, key, object[key], want)
	}
	return nil
}

func ctlJSONObjectNull(ctx context.Context, name, key string) error {
	object, err := ctlObjectFor(ctx, name)
	if err != nil {
		return err
	}
	if value, present := object[key]; !present || value != nil {
		return fmt.Errorf("session %q JSON %q = %v (present %v), want null", name, key, value, present)
	}
	return nil
}

func ctlStdoutLineCount(ctx context.Context, want int) error {
	_, run, err := ctlLastRun(ctx)
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimRight(run.stdout, "\n"), "\n")
	if run.stdout == "" {
		lines = nil
	}
	if len(lines) != want {
		return fmt.Errorf("deck %v stdout has %d lines, want %d: %q", run.args, len(lines), want, run.stdout)
	}
	return nil
}

// ctlStdoutLineFields passes when one stdout line, split on white space, is
// exactly the comma-separated fields.
func ctlStdoutLineFields(ctx context.Context, fields string) error {
	_, run, err := ctlLastRun(ctx)
	if err != nil {
		return err
	}
	want := strings.Join(strings.Split(fields, ","), " ")
	for _, line := range strings.Split(run.stdout, "\n") {
		if strings.Join(strings.Fields(line), " ") == want {
			return nil
		}
	}
	return fmt.Errorf("deck %v stdout has no line with the fields %q: %q", run.args, want, run.stdout)
}
