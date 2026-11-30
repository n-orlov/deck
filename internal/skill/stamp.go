package skill

import "strings"

// StampedHash is the deck_hash of an installed SKILL.md's stamp, and false when
// text has no stamp. The stamp counts only where deck writes it: a `deck_hash:`
// key that is a direct child of the frontmatter's one top-level `metadata:`
// block. A deck_hash anywhere else (at the top level, nested deeper, under
// another key), an empty one, a second `metadata:` key or a second deck_hash in
// the block is no stamp, so such a copy is modified, never unmodified.
func StampedHash(text string) (string, bool) {
	front, _, ok := Split(text)
	if !ok {
		return "", false
	}
	block, ok := metadataBlock(front)
	if !ok {
		return "", false
	}
	return deckHashChild(block)
}

// metadataBlock is the lines of the frontmatter's top-level `metadata:` block,
// and false when there is no such key, more than one, or it is not a block.
func metadataBlock(front string) ([]string, bool) {
	var block []string
	found, inside := 0, false
	for _, line := range strings.Split(front, "\n") {
		if skippableYAMLLine(line) {
			continue
		}
		if indentOf(line) > 0 {
			if inside {
				block = append(block, line)
			}
			continue
		}
		inside = strings.TrimRight(line, " ") == "metadata:"
		if inside {
			found++
		}
	}
	return block, found == 1
}

// deckHashChild is the value of the one `deck_hash:` key at the block's own
// child indentation (that of its first line), and false when there is none,
// more than one, or it is empty.
func deckHashChild(block []string) (string, bool) {
	if len(block) == 0 {
		return "", false
	}
	child := indentOf(block[0])
	var hashes []string
	for _, line := range block {
		if indentOf(line) != child {
			continue
		}
		if hash, found := strings.CutPrefix(line[child:], "deck_hash:"); found {
			hashes = append(hashes, strings.TrimSpace(hash))
		}
	}
	if len(hashes) != 1 || hashes[0] == "" {
		return "", false
	}
	return hashes[0], true
}

// skippableYAMLLine is a blank or comment-only line, which neither opens nor
// closes a block.
func skippableYAMLLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	return trimmed == "" || strings.HasPrefix(trimmed, "#")
}

// indentOf is the number of leading spaces of line.
func indentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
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
