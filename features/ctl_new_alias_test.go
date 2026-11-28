package features

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/cucumber/godog"
)

func registerCtlNewAliasSteps(sc *godog.ScenarioContext) {
	sc.Step(`^I run deck new for a "([a-z]+)" session named "([^"]+)"$`, func(ctx context.Context, kind, name string) error {
		return ctlRunNewAlias(ctx, "new", kind, name, "", false, "")
	})
	sc.Step(`^I run deck -ctl new for a "([a-z]+)" session named "([^"]+)" under DECK_PROFILE "([^"]+)"$`, func(ctx context.Context, kind, name, profile string) error {
		return ctlRunNewAlias(ctx, "-ctl", kind, name, profile, false, "")
	})
	sc.Step(`^I run deck new for a "([a-z]+)" session named "([^"]+)" under DECK_PROFILE "([^"]+)" on a terminal answering "([^"]*)"$`, func(ctx context.Context, kind, name, profile, answer string) error {
		return ctlRunNewAlias(ctx, "new", kind, name, profile, true, answer+"\n")
	})
	sc.Step(`^I run deck -ctl new for a "([a-z]+)" session named "([^"]+)" under DECK_PROFILE "([^"]+)" on a terminal answering "([^"]*)"$`, func(ctx context.Context, kind, name, profile, answer string) error {
		return ctlRunNewAlias(ctx, "-ctl", kind, name, profile, true, answer+"\n")
	})
	sc.Step(`^the session "([^"]+)" of the default profile and of profile "([^"]+)" differ only in the columns "([^"]+)"$`, ctlSessionRowsDifferOnlyIn)
}

// ctlRunNewAlias runs `deck new --agent K --name N --cwd D` (form "new") or
// `deck -ctl new ...` (form "-ctl"). A profile other than "" is chosen with
// DECK_PROFILE and, because a named profile derives a socket in the
// operator's own tmux namespace, gets a private socket of its own that the
// scenario's teardown kills.
func ctlRunNewAlias(ctx context.Context, form, kind, name, profile string, onTerminal bool, typed string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	cwd, err := ctlNewCWD(h)
	if err != nil {
		return err
	}
	if profile != "" {
		socket := h.Socket + "-" + profile
		h.extraSockets = append(h.extraSockets, socket)
		h.ctlEnv = append(h.ctlEnv, "DECK_PROFILE="+profile, "DECK_TMUX_SOCKET="+socket)
	}
	argv := []string{form, "--agent", kind, "--name", name, "--cwd", cwd}
	if form == "-ctl" {
		argv = []string{"-ctl", "new", "--agent", kind, "--name", name, "--cwd", cwd}
	}
	return ctlRunDeckInput(ctx, argv, onTerminal, typed)
}

// ctlSessionRow reads every column of the named session's row from the state
// database at path, as text keyed by column name.
func ctlSessionRow(path, name string) (map[string]string, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	rows, err := db.Query(`SELECT * FROM sessions WHERE name = ?`, name)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	if !rows.Next() {
		return nil, fmt.Errorf("%s holds no session %q", path, name)
	}
	values := make([]any, len(columns))
	for i := range values {
		values[i] = new(sql.NullString)
	}
	if err := rows.Scan(values...); err != nil {
		return nil, err
	}
	row := map[string]string{}
	for i, column := range columns {
		v := values[i].(*sql.NullString)
		row[column] = "<null>"
		if v.Valid {
			row[column] = v.String
		}
	}
	if rows.Next() {
		return nil, fmt.Errorf("%s holds more than one session %q", path, name)
	}
	return row, nil
}

// ctlSessionRowsDifferOnlyIn compares the row of one session name in the
// default profile's database and in profile's: every column but the named ones
// must be equal, and every named one must be a column of the row.
func ctlSessionRowsDifferOnlyIn(ctx context.Context, name, profile, columnList string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	base, err := ctlSessionRow(filepath.Join(h.Home, "state.db"), name)
	if err != nil {
		return err
	}
	other, err := ctlSessionRow(filepath.Join(h.Home, "profiles", profile, "state.db"), name)
	if err != nil {
		return err
	}
	ignored := map[string]bool{}
	for _, column := range strings.Split(columnList, ",") {
		column = strings.TrimSpace(column)
		if _, ok := base[column]; !ok {
			return fmt.Errorf("column %q named by the scenario is not a column of the sessions table", column)
		}
		ignored[column] = true
	}
	var differing []string
	for column, want := range base {
		if !ignored[column] && other[column] != want {
			differing = append(differing, fmt.Sprintf("%s (default %q, %s %q)", column, want, profile, other[column]))
		}
	}
	sort.Strings(differing)
	if len(differing) > 0 {
		return fmt.Errorf("rows of %q differ in columns not named by the scenario: %s", name, strings.Join(differing, "; "))
	}
	return nil
}
