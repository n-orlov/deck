// Package skill holds the generic agent skill deck bundles (SPEC §3.4): one
// SKILL.md, embedded in the binary, that teaches an agent running inside deck
// to drive sibling sessions through `deck -ctl`.
//
// The embedded file carries the skill's own frontmatter (name, description).
// Stamped adds the deck-owned `metadata:` block: the binary's version, the
// sha256 of the body, which is everything after the frontmatter, and the sha256
// of the frontmatter without that block.
package skill

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"strings"
)

// Name is the skill's name, also its directory under an agent's skills
// directory.
const Name = "deck"

const fence = "---\n"

//go:embed deck/SKILL.md
var bundled string

// Split separates a SKILL.md into its frontmatter (without the two `---`
// lines) and its body (everything after the closing `---` line). ok is false
// when text does not start with a frontmatter block.
func Split(text string) (front, body string, ok bool) {
	rest, found := strings.CutPrefix(text, fence)
	if !found {
		return "", text, false
	}
	front, body, found = cutFence(rest)
	if !found {
		return "", text, false
	}
	return front, body, true
}

// cutFence cuts rest at its first line that is exactly `---`.
func cutFence(rest string) (before, after string, ok bool) {
	if after, found := strings.CutPrefix(rest, fence); found {
		return "", after, true
	}
	if before, after, found := strings.Cut(rest, "\n"+fence); found {
		return before + "\n", after, true
	}
	return "", "", false
}

// Body is the bundled skill's body: everything after its frontmatter.
func Body() string {
	_, body, _ := Split(bundled)
	return body
}

// Frontmatter is the bundled skill's own frontmatter, without the stamp.
func Frontmatter() string {
	front, _, _ := Split(bundled)
	return front
}

// HashOf is the stamp value for a body: `sha256:` and the hex digest.
func HashOf(body string) string {
	sum := sha256.Sum256([]byte(body))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Hash is the stamp value of the bundled body.
func Hash() string { return HashOf(Body()) }

// Stamped is the bundled SKILL.md as deck installs it: the frontmatter, then a
// `metadata:` block with deck_version, deck_hash and deck_front_hash, then the
// body.
func Stamped(version string) string {
	var b strings.Builder
	b.WriteString(fence)
	b.WriteString(Frontmatter())
	b.WriteString("metadata:\n")
	b.WriteString("  deck_version: " + version + "\n")
	b.WriteString("  deck_hash: " + Hash() + "\n")
	b.WriteString("  deck_front_hash: " + HashOf(Frontmatter()) + "\n")
	b.WriteString(fence)
	b.WriteString(Body())
	return b.String()
}
