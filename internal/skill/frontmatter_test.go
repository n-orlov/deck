package skill

import (
	"os"
	"strings"
	"testing"
)

// installedByV0231 is the SKILL.md `install-skill` of v0.2.31 wrote: its stamp
// has no deck_front_hash.
func installedByV0231(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/installed-v0.2.31.md")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// editedFrontmatter is an installed copy with one key added and, separately,
// with its description changed. The body is untouched in both.
func editedFrontmatter(t *testing.T, installed string) map[string]string {
	t.Helper()
	copies := map[string]string{
		"added key":           strings.Replace(installed, "name: deck\n", "name: deck\nallowed-tools: Bash\n", 1),
		"changed description": strings.Replace(installed, "description: Start,", "description: Never start,", 1),
	}
	for name, text := range copies {
		if text == installed {
			t.Fatalf("%s: the edit did not apply to\n%s", name, installed)
		}
	}
	// A key after the metadata block is outside it too.
	copies["key after metadata"] = strings.Replace(installed, "\n---\n", "\nlicense: mine\n---\n", 1)
	return copies
}

// R502.3: a copy whose frontmatter differs from what deck wrote is modified,
// whether this deck or an earlier release stamped it.
func TestEditedFrontmatterIsModified(t *testing.T) {
	for release, installed := range map[string]string{"this deck": Stamped("v1"), "v0.2.31": installedByV0231(t)} {
		if !Unmodified(installed) {
			t.Fatalf("%s: the unedited copy counts as modified", release)
		}
		for name, text := range editedFrontmatter(t, installed) {
			if Unmodified(text) {
				t.Errorf("%s, %s: Unmodified = true, want false", release, name)
			}
		}
	}
}

// R502.3: a difference inside the `metadata:` block alone is no modification.
func TestDifferenceInsideMetadataIsNotModified(t *testing.T) {
	for release, installed := range map[string]string{"this deck": Stamped("v1"), "v0.2.31": installedByV0231(t)} {
		at := "  deck_hash: "
		cases := map[string]string{
			"added key":       strings.Replace(installed, at, "  owner: me\n"+at, 1),
			"nested and note": strings.Replace(installed, at, "  extra:\n    a: 1\n\n  # mine\n"+at, 1),
			"other version":   strings.Replace(installed, "deck_version: ", "deck_version: x", 1),
		}
		for name, text := range cases {
			if text == installed {
				t.Fatalf("%s, %s: the edit did not apply", release, name)
			}
			if !Unmodified(text) {
				t.Errorf("%s, %s: Unmodified = false, want true", release, name)
			}
		}
	}
	damaged := strings.Replace(Stamped("v1"), "deck_front_hash: sha256:", "deck_front_hash: x", 1)
	if !Unmodified(damaged) {
		t.Error("a change to deck_front_hash alone over the shipped frontmatter counts as modified")
	}
}

// The rule follows each copy's own stamp: a copy whose writer had other
// frontmatter is unmodified until that frontmatter is edited.
func TestFrontmatterIsComparedWithTheCopysOwnStamp(t *testing.T) {
	front := "name: deck\ndescription: A later release's words.\n"
	body := "\nlater\n"
	installed := "---\n" + front + "metadata:\n  deck_version: v9\n  deck_hash: " + HashOf(body) +
		"\n  deck_front_hash: " + HashOf(front) + "\n---\n" + body
	if !Unmodified(installed) {
		t.Error("the copy as its writer stamped it counts as modified")
	}
	if Unmodified(strings.Replace(installed, "words", "other words", 1)) {
		t.Error("its edited description does not count as modified")
	}
}

// R502.3: auto-update leaves a copy with edited frontmatter alone even when its
// body is stale, and still updates an unedited one an earlier release wrote.
func TestAutoUpdateLeavesEditedFrontmatterAndUpdatesEarlierReleases(t *testing.T) {
	old := "An older body.\n"
	released := installedByV0231(t)
	_, body, _ := Split(released)
	// An earlier release's shape of stamp over a body that is now stale.
	legacy := strings.Replace(strings.Replace(released, body, old, 1), HashOf(body), HashOf(old), 1)

	for release, installed := range map[string]string{"this deck": staleCopy(), "earlier release": legacy} {
		for name, text := range editedFrontmatter(t, installed) {
			user := t.TempDir()
			path := GlobalPath(Home("claude", user, noEnv))
			put(t, path, text)
			got := AutoUpdate(AutoUpdateOptions{Version: "v2", User: user, Getenv: noEnv})
			if b, _ := os.ReadFile(path); !got.Empty() || string(b) != text {
				t.Errorf("%s, %s: rewritten, result %+v", release, name, got)
			}
		}
	}

	user := t.TempDir()
	path := GlobalPath(Home("claude", user, noEnv))
	put(t, path, legacy)
	got := AutoUpdate(AutoUpdateOptions{Version: "v2", User: user, Getenv: noEnv})
	if b, _ := os.ReadFile(path); len(got.Updated) != 1 || string(b) != Stamped("v2") {
		t.Errorf("the unedited earlier copy was not updated: result %+v\n%s", got, b)
	}
}
