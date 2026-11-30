package skill

import "testing"

// R456: Unmodified is true for the stamped bundled copy and for any copy whose
// body hashes to its own deck_hash, and false for an edit, an unstamped file and
// a file with no frontmatter.
func TestUnmodifiedFollowsTheCopysOwnStamp(t *testing.T) {
	older := "---\n" + Frontmatter() + "metadata:\n  deck_hash: " + HashOf("\nold\n") + "\n---\n\nold\n"
	cases := map[string]struct {
		text string
		want bool
	}{
		"bundled":    {Stamped("v1"), true},
		"older body": {older, true},
		"edited":     {older + "more\n", false},
		"no stamp":   {"---\nname: deck\n---\nbody\n", false},
		"no front":   {"body only\n", false},
		"empty hash": {"---\nmetadata:\n  deck_hash:\n---\nbody\n", false},
	}
	for name, c := range cases {
		if got := Unmodified(c.text); got != c.want {
			t.Errorf("%s: Unmodified = %v, want %v", name, got, c.want)
		}
	}
	if h, ok := StampedHash(Stamped("v1")); !ok || h != Hash() {
		t.Errorf("StampedHash = %q, %v, want %q", h, ok, Hash())
	}
}

// R456: the stamp is the deck_hash deck writes as a direct child of the
// frontmatter's top-level `metadata:` block (SPEC §3.4). A deck_hash that
// matches the body but sits anywhere else is no stamp, so the copy is modified.
func TestStampCountsOnlyAsADirectChildOfMetadata(t *testing.T) {
	body := "\nold\n"
	hash := HashOf(body)
	copyWith := func(front string) string { return "---\n" + front + "---\n" + body }
	cases := map[string]struct {
		front string
		want  bool
	}{
		"metadata child":         {"name: deck\nmetadata:\n  deck_version: v1\n  deck_hash: " + hash + "\n", true},
		"blank and comment kept": {"metadata:\n  deck_version: v1\n\n  # stamp\n  deck_hash: " + hash + "\n", true},
		"top level":              {"name: deck\ndeck_hash: " + hash + "\n", false},
		"top level after block":  {"metadata:\n  deck_version: v1\ndeck_hash: " + hash + "\n", false},
		"nested deeper":          {"metadata:\n  deck_version: v1\n  inner:\n    deck_hash: " + hash + "\n", false},
		"under another key":      {"other:\n  deck_hash: " + hash + "\nmetadata:\n  deck_version: v1\n", false},
		"two metadata keys":      {"metadata:\n  deck_hash: " + hash + "\nmetadata:\n  deck_version: v1\n", false},
		"two deck_hash children": {"metadata:\n  deck_hash: " + hash + "\n  deck_hash: " + hash + "\n", false},
		"flow metadata":          {"metadata: {deck_hash: " + hash + "}\n", false},
		"empty metadata":         {"metadata:\nname: deck\n", false},
	}
	for name, c := range cases {
		if got := Unmodified(copyWith(c.front)); got != c.want {
			t.Errorf("%s: Unmodified = %v, want %v", name, got, c.want)
		}
	}
}
