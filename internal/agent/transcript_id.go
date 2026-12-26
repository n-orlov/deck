package agent

import (
	"strings"
	"unicode"
)

// safeConversationID reports whether id may be used as one path component of
// a transcript path. A conversation id arrives in a hook payload, so it is
// untrusted: an empty id, "." or "..", an id holding a path separator ("/" or
// "\"), or an id holding a glob metacharacter ("*", "?" or "[") could
// otherwise point the lookup outside the agent's transcript directory or make
// it match another conversation's file. An id ArgvSafeConversationID refuses
// is refused here too. Every adapter that builds a transcript path from an id
// calls it first and declines (ok=false) on false.
func safeConversationID(id string) bool {
	if id == "" || id == "." || id == ".." || !ArgvSafeConversationID(id) {
		return false
	}
	return !strings.ContainsAny(id, `/\*?[`)
}

// SafeConversationID is safeConversationID for a caller outside this package
// (the hook receiver, which stores a hook's session_id as the row's
// conversation id only when it passes).
func SafeConversationID(id string) bool { return safeConversationID(id) }

// ArgvSafeConversationID reports whether id may be put on an agent's command
// line: it does not start with "-", which the agent could read as an option,
// and it holds no control character. An empty id has neither fault.
func ArgvSafeConversationID(id string) bool {
	return !strings.HasPrefix(id, "-") && strings.IndexFunc(id, unicode.IsControl) < 0
}
