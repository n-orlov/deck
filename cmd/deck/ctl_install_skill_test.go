package main

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/skill"
)

// R454: `install-skill --print` writes the stamped SKILL.md, whose frontmatter
// names deck and carries metadata with deck_version and deck_hash of the bundled
// body, and installs nothing.
func TestCtlInstallSkillPrintStartsWithStampedFrontmatter(t *testing.T) {
	clearDeckProfile(t)
	env := tempDeckEnv(t)
	makeProfile(t, env, "default")
	code, stdout, stderr := runWithEnv(t, env, "-ctl", "install-skill", "--print")
	if code != 0 || stderr != "" {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
	if !strings.HasPrefix(stdout, "---\nname: deck\n") {
		t.Fatalf("output starts %q, want frontmatter naming deck", stdout[:min(60, len(stdout))])
	}
	front, body, ok := skill.Split(stdout)
	if !ok {
		t.Fatal("output has no frontmatter")
	}
	if !regexp.MustCompile(`(?m)^metadata:\n  deck_version: \S+\n  deck_hash: sha256:[0-9a-f]{64}\n`).MatchString(front) {
		t.Errorf("frontmatter lacks the metadata stamp:\n%s", front)
	}
	if want := "deck_hash: " + skill.HashOf(body); !strings.Contains(front, want) {
		t.Errorf("frontmatter lacks %q", want)
	}
	if want := "deck_version: " + buildVersion() + "\n"; !strings.Contains(front, want) {
		t.Errorf("frontmatter lacks %q", want)
	}
	if body != skill.Body() {
		t.Error("the printed body is not the bundled body")
	}
	for _, kv := range env {
		if home, ok := strings.CutPrefix(kv, "HOME="); ok {
			if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
				t.Errorf("HOME holds %d entries (err %v), want it untouched", len(entries), err)
			}
		}
	}
}

func TestCtlInstallSkillRejectsUnknownOptionAndOperand(t *testing.T) {
	clearDeckProfile(t)
	env := tempDeckEnv(t)
	makeProfile(t, env, "default")
	for _, args := range [][]string{{"--print", "--no-such-flag"}, {"--print", "extra"}} {
		code, stdout, _ := runWithEnv(t, env, append([]string{"-ctl", "install-skill"}, args...)...)
		if code != 2 || stdout != "" {
			t.Errorf("install-skill %v: exit=%d stdout=%q, want 2 and nothing on stdout", args, code, stdout)
		}
	}
}

// ctlProbeGroupSubs are the group subcommands, each with its real parser.
var ctlProbeGroupSubs = []string{"list", "new", "rename", "delete", "move"}

// ctlProbe runs the real parser of the verb (and group subcommand) path on args
// and reports the problem it found with an option or the verb itself. Anything
// else a parser says (a missing session operand, say) is not a finding: the
// skill's placeholders stand for operands. known is false when the path names no
// verb this probe table covers.
func ctlProbe(path []string, args []string) (finding string, known bool) {
	var stderr strings.Builder
	inv := ctlInvocation{verb: path[0], args: args, stdout: &strings.Builder{}, stderr: &stderr}
	var err error
	switch path[0] {
	case "help":
		return "", true
	case "list", "show", "prompt":
		ctlParseArgs(inv)
	case "new":
		_, err = parseCtlNewArgs(args)
	case "wait":
		_, err = scanCtlWaitArgs(args)
	case "send":
		_, err = parseCtlSendArgs(args)
	case "answer":
		_, err = parseCtlAnswerArgs(args)
	case "move":
		_, _, _, err = splitCtlMoveArgs(args)
	case "install-skill":
		_, err = parseCtlInstallSkillArgs(args)
	case "read":
		if _, _, rest, ok := parseCtlReadPane(inv); ok {
			ctlParseArgs(rest)
		}
	case "resume", "stop":
		parseCtlLifecycleArgs(inv, false, 0)
	case "rename":
		parseCtlLifecycleArgs(inv, false, 1)
	case "delete":
		parseCtlLifecycleArgs(inv, true, 0)
	case "group":
		return ctlProbeGroup(path, inv, &stderr)
	default:
		return "", false
	}
	if err != nil {
		stderr.WriteString(err.Error())
	}
	return unknownOptionIn(stderr.String()), true
}

func ctlProbeGroup(path []string, inv ctlInvocation, stderr *strings.Builder) (string, bool) {
	if len(path) < 2 {
		return "", true
	}
	switch path[1] {
	case "list", "rename":
		parseCtlGroupArgs(inv, false)
	case "new", "move":
		parseCtlGroupArgs(inv, true)
	case "delete":
		parseCtlGroupDeleteArgs(inv)
	default:
		return "unknown group subcommand " + path[1], true
	}
	return unknownOptionIn(stderr.String()), true
}

func unknownOptionIn(text string) string {
	if i := strings.Index(text, "unknown option"); i >= 0 {
		return strings.TrimSpace(strings.SplitN(text[i:], "\n", 2)[0])
	}
	return ""
}

var (
	ctlInvocationRE = regexp.MustCompile("\\bdeck\\s+(?:(?:\"[^\"]*\"|[^\\s`-][^\\s`]*)\\s+)?-ctl\\s+([^`\\n]*)")
	skillFlagRE     = regexp.MustCompile("(?:^|[\\s(`,])(--[a-z][a-z-]*)")
)

// shellFields splits an invocation's text into words the way a shell would for
// plain and double- or single-quoted words.
func shellFields(text string) []string {
	var words []string
	var cur strings.Builder
	var quote rune
	inWord := false
	for _, r := range text {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			cur.WriteRune(r)
		case r == '"' || r == '\'':
			quote, inWord = r, true
		case r == ' ' || r == '\t':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words
}

// skillCtlFindings checks every `deck -ctl ...` invocation, every option named
// for a verb (ctl_skill_options_test.go) and every --flag in text against the
// real ctl parsers and returns one finding per problem.
func skillCtlFindings(text string) []string {
	findings := skillVerbOptionFindings(text)
	for _, m := range ctlInvocationRE.FindAllStringSubmatch(text, -1) {
		words := shellFields(m[1])
		if len(words) == 0 || strings.HasPrefix(words[0], "<") {
			continue // `deck -ctl <verb> --help` names no particular verb
		}
		if _, ok := ctlVerbs[words[0]]; !ok {
			findings = append(findings, "unknown verb "+words[0]+" in `"+m[0]+"`")
			continue
		}
		path, args := words[:1], words[1:]
		if words[0] == "group" && len(words) > 1 && !strings.HasPrefix(words[1], "<") && !strings.HasPrefix(words[1], "-") {
			path, args = words[:2], words[2:]
		}
		args = withoutHelp(args)
		finding, known := ctlProbe(path, args)
		switch {
		case !known:
			findings = append(findings, "no parser probe for verb "+words[0])
		case finding != "":
			findings = append(findings, finding+" in `"+m[0]+"`")
		}
	}
	for _, m := range skillFlagRE.FindAllStringSubmatch(text, -1) {
		if m[1] != "--help" && !someParserAcceptsFlag(m[1]) {
			findings = append(findings, "no ctl parser accepts "+m[1])
		}
	}
	return findings
}

func withoutHelp(args []string) []string {
	var kept []string
	for _, a := range args {
		if a != "--help" && a != "-h" {
			kept = append(kept, a)
		}
	}
	return kept
}

// someParserAcceptsFlag reports whether any verb's real parser takes flag,
// with or without a value after it.
func someParserAcceptsFlag(flag string) bool {
	for verb := range ctlVerbs {
		if verb == "help" {
			continue // help takes no options of its own
		}
		paths := [][]string{{verb}}
		if verb == "group" {
			paths = nil
			for _, sub := range ctlProbeGroupSubs {
				paths = append(paths, []string{verb, sub})
			}
		}
		for _, path := range paths {
			for _, args := range [][]string{{flag}, {flag, "x"}} {
				if finding, known := ctlProbe(path, args); known && finding == "" {
					return true
				}
			}
		}
	}
	return false
}

// R454: every `deck -ctl` invocation and every --flag the bundled skill names
// exists in the real ctl parsers.
func TestBundledSkillNamesOnlyRealVerbsAndFlags(t *testing.T) {
	text := skill.Body()
	if got := len(ctlInvocationRE.FindAllString(text, -1)); got < 8 {
		t.Fatalf("found only %d deck -ctl invocations in the skill; the pattern is not reading it", got)
	}
	if findings := skillCtlFindings(text); len(findings) != 0 {
		t.Fatalf("the bundled skill is untrue:\n%s", strings.Join(findings, "\n"))
	}
}

// R454 negative control: the same check rejects a fixture naming a flag no
// parser has, as an invocation's option and bare in prose, and a verb that does
// not exist.
func TestSkillTruthfulnessCheckRejectsWhatDoesNotExist(t *testing.T) {
	cases := []struct{ name, text, want string }{
		{"flag on a real verb", "Run `deck \"$DECK_PROFILE\" -ctl new --no-such-flag x` now.", "unknown option --no-such-flag"},
		{"flag on wait", "```\ndeck -ctl wait \"a\" --no-such-flag\n```", "unknown option --no-such-flag"},
		{"flag on a group subcommand", "deck -ctl group move --no-such-flag a b", "unknown option --no-such-flag"},
		{"flag only in prose", "The option --no-such-flag does it.", "no ctl parser accepts --no-such-flag"},
		{"flag on move", "deck -ctl move a --to-profile b --no-such-flag", "unknown option --no-such-flag"},
		{"unknown verb", "deck -ctl frobnicate --json", "unknown verb frobnicate"},
		{"unknown group subcommand", "deck -ctl group frob", "unknown group subcommand frob"},
		{"another verb's flag in the list", "- `send`: `--wait`,\n  `--pane`", "send does not accept --pane"},
		{"another verb's flag in a span", "Use `wait --wait-turn` here.", "wait does not accept --wait-turn"},
		{"unknown short option in the list", "- `wait`: `-m`, `--json`", "wait does not accept -m"},
		{"a group subcommand's list", "- `group list`, `group rename`: `--strict`", "group list does not accept --strict"},
		{"an option for group without a subcommand", "- `group`: `--json`", "group does not accept --json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			found := strings.Join(skillCtlFindings(tc.text), "\n")
			if !strings.Contains(found, tc.want) {
				t.Fatalf("findings %q, want one containing %q", found, tc.want)
			}
		})
	}
	if findings := skillCtlFindings("deck -ctl new --group a --group-strict -m \"x\" --wait --timeout 5m"); len(findings) != 0 {
		t.Fatalf("a true invocation was rejected: %v", findings)
	}
}
