package skill

import "strings"

// preFrontStampHash is the hash of the frontmatter v0.2.29 to v0.2.31 wrote.
// Their stamp carries no deck_front_hash, so this is what their copies are
// compared with.
const preFrontStampHash = "sha256:54059ab025dd001848a6ceeca84fbe826466958b75fd857c860a87be35f9dab3"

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
	block, _, found := splitMetadata(front)
	if found != 1 {
		return "", false
	}
	return blockChild(block, "deck_hash:")
}

// splitMetadata takes the top-level `metadata:` keys out of the frontmatter.
// block is the lines indented under them, rest every other line of front, byte
// for byte, and found the number of those keys.
func splitMetadata(front string) (block []string, rest string, found int) {
	var kept strings.Builder
	inside := false
	for _, raw := range strings.SplitAfter(front, "\n") {
		line := strings.TrimSuffix(raw, "\n")
		indented := indentOf(line) > 0
		switch {
		case skippableYAMLLine(line):
			// A blank or indented comment line stays with the block around it.
			if inside && (indented || line == "") {
				continue
			}
		case indented:
			if inside {
				block = append(block, line)
				continue
			}
		default:
			inside = strings.TrimRight(line, " ") == "metadata:"
			if inside {
				found++
				continue
			}
		}
		kept.WriteString(raw)
	}
	return block, kept.String(), found
}

// blockChild is the value of the one `key` at the block's own child indentation
// (that of its first line), and false when there is none, more than one, or it
// is empty.
func blockChild(block []string, key string) (string, bool) {
	if len(block) == 0 {
		return "", false
	}
	child := indentOf(block[0])
	var values []string
	for _, line := range block {
		if indentOf(line) != child {
			continue
		}
		if value, found := strings.CutPrefix(line[child:], key); found {
			values = append(values, strings.TrimSpace(value))
		}
	}
	if len(values) != 1 || values[0] == "" {
		return "", false
	}
	return values[0], true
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
// of its own stamp, and its frontmatter without the `metadata:` block is the one
// that deck wrote. A copy with no stamp, or edited since in either, is not.
func Unmodified(text string) bool {
	hash, ok := StampedHash(text)
	if !ok {
		return false
	}
	front, body, _ := Split(text)
	return HashOf(body) == hash && wroteFrontmatter(front)
}

// wroteFrontmatter reports whether front, apart from its `metadata:` block, is
// what the deck that stamped it wrote: it hashes to the stamp's
// deck_front_hash, or is the frontmatter of the releases that stamped none.
func wroteFrontmatter(front string) bool {
	block, rest, _ := splitMetadata(front)
	own := HashOf(rest)
	if own == preFrontStampHash {
		return true
	}
	wrote, ok := blockChild(block, "deck_front_hash:")
	return ok && own == wrote
}
