package skill

import "strings"

// StampedHash is the deck_hash in the `metadata:` block of an installed
// SKILL.md's frontmatter, and false when text has no frontmatter or no stamp.
func StampedHash(text string) (string, bool) {
	front, _, ok := Split(text)
	if !ok {
		return "", false
	}
	for _, line := range strings.Split(front, "\n") {
		if hash, found := strings.CutPrefix(strings.TrimSpace(line), "deck_hash:"); found {
			hash = strings.TrimSpace(hash)
			return hash, hash != ""
		}
	}
	return "", false
}

// Unmodified reports whether an installed SKILL.md is still the copy deck
// wrote, whichever version of deck wrote it: its body hashes to the deck_hash
// of its own stamp. A copy with no stamp, or whose body was edited since, is not.
func Unmodified(text string) bool {
	hash, ok := StampedHash(text)
	if !ok {
		return false
	}
	_, body, _ := Split(text)
	return HashOf(body) == hash
}
