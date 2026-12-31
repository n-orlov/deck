package features

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/n-orlov/deck/internal/agent"
)

// ctlNewObserveDeadline bounds how long a step waits for a fake agent, started
// by a finished `-ctl new`, to have written what it received.
const ctlNewObserveDeadline = 10 * time.Second

func registerCtlNewSteps(sc *godog.ScenarioContext) {
	sc.Step(`^the fake "([a-z]+)" agent is on PATH for deck runs$`, func(ctx context.Context, kind string) (err error) {
		defer withholdPromptsFrom(ctx, &err)
		return ctlFakeAgentOnPATH(ctx, kind, false)
	})
	sc.Step(`^the long-running fake "([a-z]+)" agent is on PATH for deck runs$`, func(ctx context.Context, kind string) error {
		return ctlFakeAgentOnPATH(ctx, kind, true)
	})
	sc.Step(`^I run deck -ctl new for a "([a-z]+)" session named "([^"]+)" with the message "((?:[^"\\]|\\.)+)"$`, ctlRunNewWithMessage)
	sc.Step(`^the fake "([a-z]+)" agent received "((?:[^"\\]|\\.)+)" as the first prompt of session "([^"]+)"$`, ctlFakeReceivedFirstPrompt)
	sc.Step(`^the fake "([a-z]+)" agent received exactly one prompt in session "([^"]+)"$`, ctlFakeReceivedOnePrompt)
	sc.Step(`^the pane of session "([^"]+)" shows the line "([^"]+)"$`, ctlPaneShowsLine)
	sc.Step(`^no session "([^"]+)" was created$`, ctlNoSessionCreated)
	sc.Step(`^the private tmux session of "([^"]+)" has ended$`, ctlPrivateSessionEnded)
	sc.Step(`^the state database session "([^"]+)" has launch_args "([^"]*)"$`, ctlSessionLaunchArgs)
	sc.Step(`^the state database and the audit log never contain "((?:[^"\\]|\\.)+)"$`, ctlStateAndAuditLack)
	sc.Step(`^the audit log holds one launch record for session "([^"]+)" that names the message length$`, ctlAuditLaunchNamesLength)
}

// ctlFakeAgentOnPATH puts the repository's fake agent of kind on PATH, with its
// fixture HOME, for the `deck -ctl` runs of the scenario.
func ctlFakeAgentOnPATH(ctx context.Context, kind string, longRunning bool) error {
	var err error
	switch kind {
	case "claude":
		err = installFakeClaudeOnPATH(ctx, longRunning)
	case "codex":
		err = installFakeCodexOnPATH(ctx, longRunning)
	case "pi":
		err = installFakePiOnPATH(ctx, longRunning)
	case "copilot":
		err = installFakeCopilotOnPATH(ctx, false)
	// The qwen and agy fakes stay up in every case: a real one waits for input
	// after its first prompt.
	case "qwen":
		err = longRunningFakeQwenOnPATHForFutureClients(ctx)
	case "agy":
		err = longRunningFakeAgyOnPATHForFutureClients(ctx)
	default:
		err = fmt.Errorf("no fake agent for kind %q", kind)
	}
	if err != nil {
		return err
	}
	return ctlUseFakeAgentPATH(ctx)
}

// ctlUseFakeAgentPATH gives the scenario's `deck -ctl` runs the fake agent
// PATH directory and fixture HOME already installed.
func ctlUseFakeAgentPATH(ctx context.Context) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	h.ctlEnv = append(h.ctlEnv,
		"PATH="+h.agentPATHDir+string(os.PathListSeparator)+os.Getenv("PATH"), "HOME="+h.agentHOMEDir)
	return nil
}

// ctlNewCWD is the working directory a scenario's `-ctl new` sessions use.
func ctlNewCWD(h *ScenarioHarness) (string, error) {
	cwd := filepath.Join(h.Home, "ctl-new-cwd")
	return cwd, os.MkdirAll(cwd, 0o700)
}

func ctlRunNewWithMessage(ctx context.Context, kind, name, message string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	cwd, err := ctlNewCWD(h)
	if err != nil {
		return err
	}
	argv := []string{"-ctl", "new", "--agent", kind, "--name", name, "--cwd", cwd, "--", ctlMessageText(message)}
	return ctlRunDeckArgv(ctx, argv, false)
}

// ctlMessageText reads a message written in a feature file: \" is a quote and
// \n a newline.
func ctlMessageText(written string) string {
	return strings.NewReplacer(`\"`, `"`, `\n`, "\n").Replace(written)
}

// ctlFakePrompts is every prompt the fake agent of kind has recorded for the
// session, in order, read from the transcript the fake writes in the real
// agent's own format.
func ctlFakePrompts(h *ScenarioHarness, kind, name string) ([]string, error) {
	conversation, err := sessionConversationID(h, name)
	if err != nil {
		return nil, err
	}
	var pattern string
	switch kind {
	case "claude":
		cwd, _ := ctlNewCWD(h)
		pattern = filepath.Join(h.agentHOMEDir, ".claude", "projects", agent.ClaudeProjectDir(cwd), conversation+".jsonl")
	case "codex":
		pattern = filepath.Join(h.agentHOMEDir, ".codex", "sessions", "*", "*", "*", "rollout-*.jsonl")
	case "copilot":
		pattern = filepath.Join(h.agentHOMEDir, ".copilot", "session-state", conversation, "events.jsonl")
	case "pi":
		pattern = filepath.Join(h.agentHOMEDir, ".pi", "agent", "sessions", "*", "*_"+conversation+".jsonl")
	case "qwen", "agy":
		pattern = fakeTranscriptPattern(h, kind, conversation)
	default:
		return nil, fmt.Errorf("no transcript format for kind %q", kind)
	}
	files, err := filepath.Glob(pattern)
	if err != nil || len(files) != 1 {
		return nil, fmt.Errorf("want one %s transcript at %s, found %v (err %w)", kind, pattern, files, err)
	}
	return readCtlTranscriptPrompts(kind, files[0])
}

func readCtlTranscriptPrompts(kind, path string) ([]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	var prompts []string
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1<<20), 1<<24)
	for scanner.Scan() {
		if prompt, ok := ctlTranscriptPrompt(kind, scanner.Bytes()); ok {
			prompts = append(prompts, prompt)
		}
	}
	return prompts, scanner.Err()
}

// ctlTranscriptPrompt is the prompt one transcript line records, if it is a
// line that records one.
func ctlTranscriptPrompt(kind string, line []byte) (string, bool) {
	switch kind {
	case "qwen":
		return qwenTranscriptPrompt(line)
	case "agy":
		return agyTranscriptPrompt(line)
	}
	var entry struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Data    struct {
			Content string `json:"content"`
		} `json:"data"`
		Payload struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &entry) != nil {
		return "", false
	}
	switch kind {
	case "copilot":
		return entry.Data.Content, entry.Type == "user.message"
	case "codex":
		return entry.Payload.Message, entry.Type == "event_msg" && entry.Payload.Type == "user_message"
	default:
		return entry.Message, entry.Message != ""
	}
}

// ctlWaitForPrompts polls for the fake's transcript to satisfy done.
func ctlWaitForPrompts(h *ScenarioHarness, kind, name string, done func([]string) bool) ([]string, error) {
	deadline := time.Now().Add(ctlNewObserveDeadline)
	for {
		prompts, err := ctlFakePrompts(h, kind, name)
		if err == nil && done(prompts) {
			return prompts, nil
		}
		if time.Now().After(deadline) {
			return prompts, errors.Join(fmt.Errorf("the fake %s agent's transcript never reached the wanted state (prompts %q)", kind, prompts), err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func ctlFakeReceivedFirstPrompt(ctx context.Context, kind, message, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	want := ctlMessageText(message)
	prompts, err := ctlWaitForPrompts(h, kind, name, func(p []string) bool { return len(p) > 0 })
	if err != nil {
		return err
	}
	if prompts[0] != want {
		return fmt.Errorf("the fake %s agent's first prompt = %q, want %q", kind, prompts[0], want)
	}
	return nil
}

func ctlFakeReceivedOnePrompt(ctx context.Context, kind, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	prompts, err := ctlWaitForPrompts(h, kind, name, func(p []string) bool { return len(p) > 0 })
	if err != nil {
		return err
	}
	if len(prompts) != 1 {
		return fmt.Errorf("the fake %s agent recorded %d prompts %q, want exactly one", kind, len(prompts), prompts)
	}
	return nil
}

// ctlPaneShowsLine waits for a line of the session's pane (scrollback included)
// that is exactly line.
func ctlPaneShowsLine(ctx context.Context, name, line string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(ctlNewObserveDeadline)
	for {
		out, captureErr := tmuxOutput(ctx, h, "capture-pane", "-p", "-S", "-", "-t", "deck_"+slug)
		for _, got := range strings.Split(string(out), "\n") {
			if strings.TrimRight(got, " ") == line {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the pane of session %q never showed the line %q (err %w); last capture:\n%s", name, line, captureErr, out)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func ctlSessionLaunchArgs(ctx context.Context, name, want string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	var got string
	where, args := h.sessionRowFilter(name)
	if err := db.QueryRowContext(ctx, `SELECT launch_args FROM sessions WHERE `+where, args...).Scan(&got); err != nil {
		return fmt.Errorf("read launch_args of %q: %w", name, err)
	}
	if got != want {
		return fmt.Errorf("launch_args of %q = %q, want %q", name, got, want)
	}
	return nil
}

// ctlStateAndAuditLack searches the profile's state.db (and its WAL) and its
// audit log for the message text, as raw bytes: it is in none of them.
func ctlStateAndAuditLack(ctx context.Context, message string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	needle := []byte(ctlMessageText(message))
	files := []string{"state.db", "state.db-wal", filepath.Join("log", "deck.jsonl")}
	searched := 0
	for _, rel := range files {
		data, err := os.ReadFile(filepath.Join(h.Home, rel))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		searched++
		// The message is pane-bound text: name where it was found, never it
		// or the bytes around it.
		if form, at := textFormIndex(data, needle); at >= 0 {
			return fmt.Errorf("%s holds the message text (%d bytes) %s at byte offset %d", rel, len(needle), form, at)
		}
	}
	if searched < 2 {
		return fmt.Errorf("only %d of state.db, its WAL and the audit log exist: the search proves nothing", searched)
	}
	return nil
}

// jsonEscaped is text as a JSON string body, the form an audit line would hold.
func jsonEscaped(text []byte) []byte {
	quoted, _ := json.Marshal(string(text))
	return quoted[1 : len(quoted)-1]
}

func ctlAuditLaunchNamesLength(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	argv, err := mostRecentLaunchArgvForSession(h, name)
	if err != nil {
		return err
	}
	if !argvContains(argv, "<initial message: ") {
		return fmt.Errorf("the launch argv %q does not record that a message was redacted", argv)
	}
	return nil
}

// ctlPrivateSessionEnded waits for the session's tmux session to be gone: the
// agent in its pane has run to its end.
func ctlPrivateSessionEnded(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(ctlNewObserveDeadline)
	for {
		out, _ := tmuxOutput(ctx, h, "list-sessions", "-F", "#{session_name}")
		if !strings.Contains(string(out), "deck_"+slug) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the tmux session of %q is still alive after %s", name, ctlNewObserveDeadline)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// ctlNoSessionCreated passes when the profile holds no row of that name, which
// includes a profile whose state database was never opened.
func ctlNoSessionCreated(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(h.Home, "state.db")); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE name = ?`, name).Scan(&count); err != nil {
		return fmt.Errorf("count sessions named %q: %w", name, err)
	}
	if count != 0 {
		return fmt.Errorf("%d sessions named %q exist, want none", count, name)
	}
	return nil
}
