package skill

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"testing"
)

// deniedStrings are the strings the generic skill must never contain (R454):
// nothing personal, no tracker or host names, no references to anyone's
// instruction files.
var deniedStrings = []string{"wisent-owl", "Village Hall", "vh ", "AGENTS.md", "CLAUDE.md", "bao", "ralph"}

// deniedIn returns the denied strings body contains, compared without regard
// to case.
func deniedIn(body string) []string {
	var found []string
	lower := strings.ToLower(body)
	for _, d := range deniedStrings {
		if strings.Contains(lower, strings.ToLower(d)) {
			found = append(found, d)
		}
	}
	return found
}

// R454: the bundled body names none of the deny-list.
func TestBundledBodyHasNoDeniedString(t *testing.T) {
	if found := deniedIn(Body()); len(found) != 0 {
		t.Fatalf("the bundled skill body contains denied strings %q", found)
	}
	if found := deniedIn(Frontmatter()); len(found) != 0 {
		t.Fatalf("the bundled skill frontmatter contains denied strings %q", found)
	}
}

// R454 negative control: the deny-list check fails on a body that carries each
// denied string, including "vh " with its trailing space and not a bare "vh".
func TestDenyListCatchesEveryDeniedString(t *testing.T) {
	for _, d := range deniedStrings {
		if got := deniedIn("a line that mentions " + d + " in passing"); len(got) != 1 || got[0] != d {
			t.Errorf("deniedIn(%q) = %q, want it to flag it", d, got)
		}
	}
	if got := deniedIn("a vhost and the end vh"); len(got) != 0 {
		t.Errorf(`"vh" without its trailing space was flagged: %q`, got)
	}
}

func TestSplitSeparatesFrontmatterFromBody(t *testing.T) {
	front, body, ok := Split("---\nname: x\n---\n\nbody\n")
	if !ok || front != "name: x\n" || body != "\nbody\n" {
		t.Fatalf("Split = %q, %q, %v", front, body, ok)
	}
	for _, text := range []string{"no frontmatter\n", "---\nname: x\nno closing fence\n"} {
		if _, body, ok := Split(text); ok || body != text {
			t.Errorf("Split(%q) = body %q ok %v, want the text back as the body", text, body, ok)
		}
	}
}

// R454: the stamped skill starts with frontmatter naming deck, carries a
// metadata block with deck_version and deck_hash, and ends with the body whose
// sha256 the stamp names.
func TestStampedCarriesVersionAndHashOfTheBody(t *testing.T) {
	out := Stamped("v9.8.7")
	if !strings.HasPrefix(out, "---\nname: deck\n") {
		t.Fatalf("stamped skill starts %q, want frontmatter naming deck", out[:40])
	}
	front, body, ok := Split(out)
	if !ok {
		t.Fatal("the stamped skill has no frontmatter")
	}
	sum := sha256.Sum256([]byte(body))
	for _, want := range []string{"metadata:\n", "  deck_version: v9.8.7\n", "  deck_hash: sha256:" + hex.EncodeToString(sum[:]) + "\n"} {
		if !strings.Contains(front, want) {
			t.Errorf("frontmatter lacks %q:\n%s", want, front)
		}
	}
	if body != Body() || Hash() != HashOf(Body()) {
		t.Error("the stamped body is not the bundled body")
	}
	if !strings.Contains(front, "description: ") {
		t.Error("frontmatter lacks a description")
	}
}

func TestBundledSkillIsNamedDeckAndHasABody(t *testing.T) {
	if Name != "deck" || !strings.Contains(Frontmatter(), "name: deck\n") {
		t.Fatalf("name = %q, frontmatter %q", Name, Frontmatter())
	}
	if len(strings.TrimSpace(Body())) < 500 {
		t.Fatalf("the bundled body is %d bytes, want the skill", len(Body()))
	}
}

// deck-36: the skill shows the stdin form as the positional `-` and never
// teaches `-m -`, which sends a literal dash.
func TestBodyTeachesPositionalStdinNotDashM(t *testing.T) {
	body := Body()
	for _, want := range []string{"-ctl new --agent claude", "- < brief.md", `-ctl send "docs-audit" - < brief.md`, "Never write `-m -`"} {
		if !strings.Contains(body, want) {
			t.Errorf("skill body lacks %q", want)
		}
	}
}

// R530.2 (#224): the folder-trust paragraph says what trust unlocks and to ask
// first about a repository the user did not write, and the commands after it
// show the refusal beside the acceptance.
func TestBodySaysWhatFolderTrustUnlocks(t *testing.T) {
	_, rest, ok := strings.Cut(Body(), "\nA folder-trust dialog asks ")
	if !ok {
		t.Fatal("skill body has no folder-trust paragraph")
	}
	paragraph, rest, _ := strings.Cut(rest, "\n\n")
	prose := strings.Join(strings.Fields(paragraph), " ")
	for _, want := range []string{
		"Trusting a folder lets the folder's own settings, hooks and MCP servers run",
		"for a repository the user did not write (a fresh clone, a download) ask the user first",
	} {
		if !strings.Contains(prose, want) {
			t.Errorf("folder-trust paragraph lacks %q:\n%s", want, prose)
		}
	}
	commands, _, _ := strings.Cut(strings.TrimPrefix(rest, "```\n"), "\n```")
	for _, want := range []string{
		`deck "$DECK_PROFILE" -ctl answer "docs-audit" --wait --json -- "Yes, I trust this folder"`,
		`deck "$DECK_PROFILE" -ctl answer "docs-audit" --json -- "No, exit"`,
	} {
		if !slices.Contains(strings.Split(commands, "\n"), want) {
			t.Errorf("folder-trust commands lack %q:\n%s", want, commands)
		}
	}
}

// R576: the skill gives the address form with the verbs that take it, says when
// to use it, and shows the move of one session and of a group.
func TestBodyTeachesTheProfileAddressAndMove(t *testing.T) {
	body := Body()
	prose := strings.Join(strings.Fields(body), " ")
	for _, want := range []string{
		"`show`, `read`, `send`, `wait`, `prompt`, `answer`, `resume`, `stop`, `rename` and `delete` also take a `<session>` as `<profile>/<name>` or `<profile>/#<id>`",
		`deck "$DECK_PROFILE" -ctl show "work/docs-audit" --json`,
	} {
		if !strings.Contains(prose, want) {
			t.Errorf("the bundled skill does not give the address form: lacks %q", want)
		}
	}
	if want := "Address a session of another profile only when the user names that session or its profile, and never answer a dialog there unasked."; !strings.Contains(prose, want) {
		t.Errorf("the bundled skill does not say when to address another profile: lacks %q", want)
	}
	lines := strings.Split(body, "\n")
	for _, want := range []string{
		`deck "$DECK_PROFILE" -ctl move "docs-audit" --to-profile work`,
		`deck "$DECK_PROFILE" -ctl move --from-group research --to-profile work`,
	} {
		if !slices.Contains(lines, want) {
			t.Errorf("the bundled skill does not show the move: lacks the line %q", want)
		}
	}
}
