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
