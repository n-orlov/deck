package features

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/cucumber/godog"
)

// replayScenarioFiles are the scenarios that send synthetic first prompts and
// whose every step must therefore withhold them from its failure message.
var replayScenarioFiles = []string{"durable_identity.feature", "same_directory.feature"}

// stepRegistration is one sc.Step call found in this package's source: its
// expression and the body of the handler it registers.
type stepRegistration struct {
	expr    *regexp.Regexp
	where   string
	handler string // function name, or "" for a function literal
	body    *ast.BlockStmt
}

// packageStepRegistrations parses every Go file of this package and returns
// each sc.Step registration whose expression is a string literal, with its
// handler's body (a named function's declaration or the literal itself).
func packageStepRegistrations(t *testing.T) []stepRegistration {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	decls := map[string]*ast.FuncDecl{}
	var parsed []*ast.File
	for _, name := range files {
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		parsed = append(parsed, file)
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil {
				decls[fn.Name.Name] = fn
			}
		}
	}
	var regs []stepRegistration
	for _, file := range parsed {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Step" {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			text, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			expr, err := regexp.Compile(text)
			if err != nil {
				return true
			}
			reg := stepRegistration{expr: expr, where: fset.Position(call.Pos()).String()}
			switch handler := call.Args[1].(type) {
			case *ast.Ident:
				reg.handler = handler.Name
				if fn := decls[handler.Name]; fn != nil {
					reg.body = fn.Body
				}
			case *ast.FuncLit:
				reg.body = handler.Body
			}
			regs = append(regs, reg)
			return true
		})
	}
	return regs
}

// withholdsPrompts reports whether body's first statement is
// `defer withholdPromptsFrom(ctx, &err)`.
func withholdsPrompts(body *ast.BlockStmt) bool {
	if body == nil || len(body.List) == 0 {
		return false
	}
	deferred, ok := body.List[0].(*ast.DeferStmt)
	if !ok {
		return false
	}
	fn, ok := deferred.Call.Fun.(*ast.Ident)
	return ok && fn.Name == "withholdPromptsFrom"
}

// scenarioStepTexts returns each step line of a feature file without its
// Gherkin keyword.
func scenarioStepTexts(t *testing.T, name string) []string {
	t.Helper()
	keyword := regexp.MustCompile(`^\s*(Given|When|Then|And|But) (.+?)\s*$`)
	var steps []string
	for _, line := range strings.Split(readFeatureFile(t, name), "\n") {
		if m := keyword.FindStringSubmatch(line); m != nil {
			steps = append(steps, m[2])
		}
	}
	return steps
}

// Every step a replay scenario uses defers withholdPromptsFrom as its first
// statement, so whatever it quotes in a failure (an audit argv, a state row,
// a frame, deck's output) reaches no formatter with a prompt in it. A step
// added to either scenario, or a handler that loses the defer, fails here
// before any scenario has to fail in CI to show the leak.
func TestEveryReplayScenarioStepWithholdsPrompts(t *testing.T) {
	regs := packageStepRegistrations(t)
	for _, feature := range replayScenarioFiles {
		steps := scenarioStepTexts(t, feature)
		if len(steps) < 10 {
			t.Fatalf("%s: found only %d steps", feature, len(steps))
		}
		for _, step := range steps {
			var matched []stepRegistration
			for _, reg := range regs {
				if reg.expr.MatchString(step) {
					matched = append(matched, reg)
				}
			}
			if len(matched) != 1 {
				t.Errorf("%s: step %q matches %d registrations", feature, step, len(matched))
				continue
			}
			if !withholdsPrompts(matched[0].body) {
				t.Errorf("%s: step %q (handler %q, %s) does not defer withholdPromptsFrom first", feature, step, matched[0].handler, matched[0].where)
			}
		}
	}
}

// The guard above is a real check: a handler without the defer, or with it
// anywhere but first, is caught.
func TestWithholdsPromptsRejectsAHandlerWithoutTheDefer(t *testing.T) {
	parse := func(src string) *ast.BlockStmt {
		file, err := parser.ParseFile(token.NewFileSet(), "x.go", "package x\n"+src, 0)
		if err != nil {
			t.Fatal(err)
		}
		return file.Decls[0].(*ast.FuncDecl).Body
	}
	if !withholdsPrompts(parse("func f(ctx C) (err error) { defer withholdPromptsFrom(ctx, &err); return nil }")) {
		t.Error("a handler with the defer was rejected")
	}
	for _, src := range []string{
		"func f(ctx C) error { return nil }",
		"func f(ctx C) (err error) { x := 1; defer withholdPromptsFrom(ctx, &err); return nil }",
		"func f(ctx C) (err error) { defer other(ctx, &err); return nil }",
	} {
		if withholdsPrompts(parse(src)) {
			t.Errorf("accepted %q", src)
		}
	}
}

// withholdPromptsFrom rewrites only a message that quotes a prompt the
// scenario resolved, keeps the original reachable, and leaves a clean error
// alone.
func TestWithholdPromptsFromScrubsOnlyAMessageThatQuotesAPrompt(t *testing.T) {
	h := &ScenarioHarness{Home: "/tmp/withhold"}
	ctx := context.WithValue(context.Background(), scenarioHarnessKey{}, h)
	prompt := h.promptValue("beta")
	original := fmt.Errorf("most recent launch argv for session %q = %q, unexpectedly contains %q", "beta", []string{"claude", "--continue", prompt}, "--continue")
	err := original
	withholdPromptsFrom(ctx, &err)
	if strings.Contains(err.Error(), prompt) || strings.Contains(err.Error(), syntheticPromptPrefix) || !strings.Contains(err.Error(), "bytes withheld") {
		t.Fatalf("the prompt survived: %q", err.Error())
	}
	if !strings.Contains(err.Error(), "--continue") || !errors.Is(err, original) {
		t.Fatalf("the rest of the message, or the original error, was lost: %q", err.Error())
	}
	clean := fmt.Errorf("session %q has no conversation id", "beta")
	err = clean
	withholdPromptsFrom(ctx, &err)
	var scrubbed scrubbedError
	if errors.As(err, &scrubbed) || err.Error() != clean.Error() {
		t.Fatalf("a message quoting no prompt was rewritten")
	}
	var none error
	withholdPromptsFrom(ctx, &none)
	if none != nil {
		t.Fatal("a nil error became non-nil")
	}
}

// registerAuditInjectionSteps adds, for the leak test's runs only, steps that
// append audit lines carrying a scenario's own prompt, so a step after them
// fails on audit content that holds a prompt.
func registerAuditInjectionSteps(sc *godog.ScenarioContext) {
	appendAudit := func(h *ScenarioHarness, record map[string]any) error {
		line, err := json.Marshal(record)
		if err != nil {
			return err
		}
		f, err := os.OpenFile(filepath.Join(h.Home, "log", "deck.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = f.Write(append(line, '\n'))
		return err
	}
	sc.Step(`^the audit log gains a launch line for session "([^"]+)" with argv "([^"]*)" and the first prompt of alias "([^"]+)"$`, func(ctx context.Context, name, argv, alias string) error {
		h, err := assertionHarness(ctx)
		if err != nil {
			return err
		}
		id, err := sessionIDByName(h, name)
		if err != nil {
			return err
		}
		value, ok := h.promptAliases[alias]
		if !ok {
			return fmt.Errorf("alias %q was never sent", alias)
		}
		return appendAudit(h, map[string]any{"event": "launch", "session_id": id, "argv": append(strings.Fields(argv), value)})
	})
	sc.Step(`^the audit log gains a line holding the first prompt of alias "([^"]+)"$`, func(ctx context.Context, alias string) error {
		h, err := assertionHarness(ctx)
		if err != nil {
			return err
		}
		value, ok := h.promptAliases[alias]
		if !ok {
			return fmt.Errorf("alias %q was never sent", alias)
		}
		return appendAudit(h, map[string]any{"event": "note", "text": value})
	})
}
