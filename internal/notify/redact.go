package notify

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"
)

// Redact applies SPEC §6.4 to free text: every value of a secret-shaped
// KEY=VALUE pair in the text is masked, and every session env value is
// removed wherever it appears. The result never contains a session env
// value that the rules above cover.
//
// Both kinds of span are found in text itself, so that neither mask changes
// what the other can see: masking the pairs first left the rest of a value
// that held one (the body of a multi-line key, a connection string around its
// password). The values are looked for a second time in the text as the pair
// masking leaves it, and what is found there is carried back to text. All
// spans are then merged and each merged span is masked once.
func Redact(text string, sessionEnvs ...map[string]string) string {
	return redact(text, scrubValues(sessionEnvs...), 0)
}

// redact is Redact over a list of values, and it also masks the first head
// bytes of text, merged with whatever span starts inside them.
func redact(text string, values []string, head int) string {
	if len(values) == 0 {
		return maskSecretAssignments(text)
	}
	shapes := collectSpans(text, secretShapes().find)
	after := valueSpansAfterMasking(text, shapes, values)
	finders := append(valueFinders(values), listFinder(shapes), listFinder(after))
	if head > 0 {
		finders = append(finders, listFinder([]span{{0, head}}))
	}
	return maskSpans(text, mergeFinders(finders).find)
}

// span is the part [start, end) of a text.
type span struct{ start, end int }

// collectSpans lists every span find reports in text.
func collectSpans(text string, find spanFinder) []span {
	var spans []span
	for pos := 0; pos < len(text); {
		start, end, next, ok := find(text, pos)
		if !ok {
			break
		}
		spans = append(spans, span{start, end})
		pos = next
	}
	return spans
}

// listFinder is a spanFinder over spans already found, which are in order and
// do not overlap.
func listFinder(spans []span) spanFinder {
	at := 0
	return func(_ string, from int) (int, int, int, bool) {
		for at < len(spans) && spans[at].start < from {
			at++
		}
		if at == len(spans) {
			return 0, 0, 0, false
		}
		return spans[at].start, spans[at].end, spans[at].end, true
	}
}

// valueFinders has one spanFinder for each env value. A span it reports is an
// occurrence of the value together with every occurrence that overlaps it.
func valueFinders(values []string) []spanFinder {
	finders := make([]spanFinder, 0, len(values))
	for _, value := range values {
		finders = append(finders, func(text string, from int) (int, int, int, bool) {
			at := strings.Index(text[from:], value)
			if at < 0 {
				return 0, 0, 0, false
			}
			start := from + at
			end := overlapEnd(text, start, value)
			return start, end, end, true
		})
	}
	return finders
}

// overlapEnd returns where the run of overlapping occurrences of value that
// begins at at ends. Each step jumps to the last occurrence that overlaps the
// one in hand, never to the nearest: the occurrence after that one starts
// beyond the first, so two steps cover more than len(value) bytes and the work
// stays linear in the run, also for a value that repeats itself (SPEC §10.3).
func overlapEnd(text string, at int, value string) int {
	for {
		// An occurrence that overlaps the one in hand starts before
		// at+len(value), so it ends before at+2*len(value): a window that
		// stops one byte short of that holds no occurrence that only touches.
		window := text[at+1 : min(len(text), at+2*len(value)-1)]
		next := strings.LastIndex(window, value)
		if next < 0 {
			return at + len(value)
		}
		at += 1 + next
	}
}

// valueSpansAfterMasking finds the env values in text as it reads once the
// shape spans are masked, and returns what they cover in text itself: a value
// that reaches into a placeholder covers everything the placeholder stands
// for. The spans are in order and do not overlap.
//
// Only a value holding a byte of the placeholder is looked for: an occurrence
// that reaches into no placeholder is an occurrence in text too, where every
// value is looked for anyway.
func valueSpansAfterMasking(text string, shapes []span, values []string) []span {
	values = slices.DeleteFunc(slices.Clone(values), func(value string) bool {
		return !strings.ContainsAny(value, MaskedPlaceholder)
	})
	if len(shapes) == 0 || len(values) == 0 {
		return nil
	}
	masked := maskSpans(text, listFinder(shapes))
	origin := maskedOrigin(shapes)
	var spans []span
	for _, found := range collectSpans(masked, mergeFinders(valueFinders(values)).find) {
		start, end := origin(found.start).start, origin(found.end-1).end
		if last := len(spans) - 1; last >= 0 && start < spans[last].end {
			spans[last].end = max(spans[last].end, end)
			continue
		}
		spans = append(spans, span{start, end})
	}
	return spans
}

// maskedOrigin tells which part of the original text a byte of the masked text
// stands for: itself, or for a byte of a placeholder the whole span the
// placeholder replaced. It is asked for offsets in increasing order.
func maskedOrigin(shapes []span) func(int) span {
	next, grown := 0, 0 // grown: how much longer the masked text is so far
	return func(at int) span {
		for next < len(shapes) && at >= shapes[next].start+grown+len(MaskedPlaceholder) {
			grown += len(MaskedPlaceholder) - (shapes[next].end - shapes[next].start)
			next++
		}
		if next < len(shapes) && at >= shapes[next].start+grown {
			return shapes[next]
		}
		return span{at - grown, at - grown + 1}
	}
}

// The character classes of the free-text scan. asciiSpace is the regexp `\s`
// class (ASCII whitespace only); keyBytes is a KEY's character class. They
// are consumed by strings functions, never by a per-byte Go loop: under the
// nightly lane's -race -covermode=atomic every counted block is a
// race-detector atomic, and a loop step per byte of a megabyte reason ran
// the detached handoff past its bound (SPEC §10.3).
const (
	asciiSpace = " \t\n\f\r"
	keyBytes   = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.-"
)

// maskKeyValuePairs masks the value of every secret-shaped KEY=VALUE or
// KEY: VALUE pair in text, where KEY is a run of [A-Za-z0-9_.-], VALUE is a
// quoted string or a run of non-space characters, and whitespace may surround
// the separator. It is a single linear scan over the separators, so a very
// long reason costs little more than reading it: a regular expression over the
// same text was ~50 ns a byte, which put the detached hook's session-end
// handoff past its bound under load (SPEC §10.3). The scan steps from
// separator to separator with strings functions rather than Go loops: see
// asciiSpace. findKeyValuePair is its key=value shape in maskSecretAssignments.
// It is held to the regular expression it replaced, walked so that a
// non-secret pair's value is searched too (redact_scan_test.go).
func maskKeyValuePairs(text string) string { return maskSpans(text, findKeyValuePair) }

// findKeyValuePair finds the value of the next secret-shaped KEY=VALUE or
// KEY: VALUE pair at or after from (see maskKeyValuePairs). The value of a
// pair whose key is not a secret is searched for pairs too, so the secret in
// "error: GITHUB_TOKEN=abc" is masked: the regular expression this scan
// replaced took GITHUB_TOKEN=abc for the value of error and left it whole.
func findKeyValuePair(text string, from int) (int, int, int, bool) {
	pos := from
	for pos < len(text) {
		sepAt := strings.IndexAny(text[pos:], sepBytes)
		if sepAt < 0 {
			return 0, 0, 0, false
		}
		sep := pos + sepAt
		// The pair around the separator: the key run before it (not reaching
		// back past pos, where the previous pair ended) and the offset where
		// its value starts. No key before it or no value after it: no pair.
		beforeSep := strings.TrimRight(text[pos:sep], asciiSpace)
		keyStart, keyEnd := pos+len(strings.TrimRight(beforeSep, keyBytes)), pos+len(beforeSep)
		valStart := len(text) - len(strings.TrimLeft(text[sep+1:], asciiSpace))
		if keyStart == keyEnd || valStart == len(text) {
			pos = sep + 1
			continue
		}
		if IsSecretShapedKey(text[keyStart:keyEnd]) {
			valEnd := assignmentValueEnd(text, valStart)
			return valStart, valEnd, valEnd, true
		}
		pos = valStart
	}
	return 0, 0, 0, false
}

// The other secret shapes maskSecretAssignments finds (SPEC §10.1). Every one
// is a span finder over strings functions, like the key=value scan: it
// returns the next span to mask and where to resume, and
// maskSecretAssignments merges the spans of every shape in one walk.
const (
	// tokenBytes is the body of a key, token or JWT segment.
	tokenBytes = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-"
	// minPrefixedBody is the shortest body after a well-known prefix that is
	// taken for a key: shorter is an ordinary word such as "sk-learn".
	minPrefixedBody = 8
)

// wellKnownPrefixes are the prefixes whose following body is a credential by
// itself: an API key (sk-), a GitHub token (ghp_/gho_/ghu_/ghs_/ghr_,
// github_pat_) and an AWS access key id (AKIA).
var wellKnownPrefixes = []string{"sk-", "ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_", "AKIA"}

// secretFlagWords are the last words of a flag name (--token, --api-key,
// --client_secret) that carry a secret as the flag's value. The whole last
// word must match, so --tokens-per-minute and --max-tokens are not secrets.
var secretFlagWords = map[string]bool{
	"token": true, "secret": true, "key": true, "password": true, "passwd": true, "credential": true,
}

// spanFinder returns the next span [start, end) of text at or after from that
// holds a secret, and where the search resumes. ok is false when there is no
// further span.
type spanFinder func(text string, from int) (start, end, next int, ok bool)

// maskSpans replaces every span find reports with the placeholder.
func maskSpans(text string, find spanFinder) string {
	var out strings.Builder
	copied, pos := 0, 0
	for pos < len(text) {
		start, end, next, ok := find(text, pos)
		if !ok {
			break
		}
		if out.Cap() == 0 {
			out.Grow(len(text))
		}
		out.WriteString(text[copied:start])
		out.WriteString(MaskedPlaceholder)
		copied = end
		pos = next
	}
	if copied == 0 {
		return text
	}
	out.WriteString(text[copied:])
	return out.String()
}

// maskSecretAssignments masks every secret shape in text (SPEC §10.1): the
// value of a KEY=VALUE or KEY: VALUE pair whose key is secret-shaped, also
// when the key is quoted ("api_key": "v"); the token after Bearer; the value
// of a secret-shaped flag (--token abc, --password=abc); a body behind a
// well-known prefix (sk-, ghp_, github_pat_, AKIA); and a JWT. None uses a
// regular expression (see maskKeyValuePairs).
//
// Every shape is found in the original text, and the spans are merged in one
// left-to-right walk: the earliest span wins and absorbs every span that
// overlaps it. Masking shape by shape instead let a later shape inside a
// quoted value (the Bearer in --password "a\" Bearer b") be masked first,
// taking the value's closing quote with it, so the quoted value's own mask
// stopped at a space and left its suffix in the clear.
func maskSecretAssignments(text string) string {
	return maskSpans(text, secretShapes().find)
}

// secretShapes is one merged walk over every secret shape, for one text.
func secretShapes() *spanMerger {
	finders := []spanFinder{findQuotedKeyValue, findBearerToken, findSecretFlagValue}
	for _, prefix := range wellKnownPrefixes {
		finders = append(finders, func(text string, from int) (int, int, int, bool) {
			return findPrefixedBody(text, from, prefix)
		})
	}
	return mergeFinders(append(finders, findJWT, findKeyValuePair))
}

// mergeFinders is one merged walk over the spans of every finder.
func mergeFinders(finders []spanFinder) *spanMerger {
	merger := &spanMerger{cursors: make([]spanCursor, len(finders))}
	for i, find := range finders {
		merger.cursors[i].find = find
	}
	return merger
}

// spanCursor holds one shape's next span, so the merged walk asks each shape
// again only once the walk has passed that span: every shape's search stays
// one forward scan, and the merge stays linear.
type spanCursor struct {
	find              spanFinder
	start, end        int
	queried, ok, done bool
}

// advance finds the shape's next span at or after from, unless the one it
// holds already starts there or later.
func (c *spanCursor) advance(text string, from int) {
	if c.done || (c.queried && c.start >= from) {
		return
	}
	c.start, c.end, _, c.ok = c.find(text, from)
	c.queried, c.done = true, !c.ok
}

// spanMerger merges the spans of every shape into non-overlapping spans.
type spanMerger struct{ cursors []spanCursor }

// find is a spanFinder over every shape at once: the earliest span at or
// after from, grown by every span that starts inside it.
func (m *spanMerger) find(text string, from int) (int, int, int, bool) {
	start, ok := m.earliest(text, from)
	if !ok {
		return 0, 0, 0, false
	}
	if len(m.cursors) == 1 {
		// One shape left: its spans never overlap each other, so there is
		// nothing to merge and the span is its own.
		end := m.cursors[0].end
		return start, end, end, true
	}
	end := m.absorb(text, start, start)
	return start, end, end, true
}

// earliest is where the first span at or after from starts. A shape with no
// further span is dropped from the walk, so a text that holds only one or two
// shapes pays for those and not for all of them at every span.
func (m *spanMerger) earliest(text string, from int) (int, bool) {
	start, ok := 0, false
	live := m.cursors[:0]
	for _, c := range m.cursors {
		c.advance(text, from)
		if c.done {
			continue
		}
		live = append(live, c)
		if c.ok && (!ok || c.start < start) {
			start, ok = c.start, true
		}
	}
	m.cursors = live
	return start, ok
}

// absorb grows the span [start, end) by every span that starts at start or
// inside it, until none does, and moves each absorbed shape past it.
func (m *spanMerger) absorb(text string, start, end int) int {
	for grown := true; grown; {
		grown = false
		for i := range m.cursors {
			c := &m.cursors[i]
			for c.ok && (c.start < end || c.start == start) {
				if c.end > end {
					end, grown = c.end, true
				}
				c.advance(text, c.end)
			}
		}
	}
	return end
}

// startsWord reports whether index i begins a word: it is not preceded by a
// key character, so "task-x" is not an "sk-" and "a.eyJ" is not a JWT.
func startsWord(text string, i int) bool {
	return i == 0 || strings.IndexByte(keyBytes, text[i-1]) < 0
}

// The character classes are applied straight through the strings package. Its
// functions are not instrumented by -coverpkg, so they cost the same under the
// nightly lane's -race -covermode=atomic as anywhere else, whereas a Go loop of
// our own over the same bytes pays a race-detector atomic per iteration and a
// wrapper function pays one per call: either alone ran the detached handoff of
// a megabyte reason past its bound (SPEC §10.3). The classes are short ASCII
// strings, so each call builds only a tiny set before one fast scan.
const sepBytes = "=:"

// runLen is the length of the leading run of text made of bytes in chars.
func runLen(text, chars string) int { return len(text) - len(strings.TrimLeft(text, chars)) }

// findQuotedKeyValue finds the value of a secret-shaped KEY whose key is
// quoted, "api_key": "v" or 'password'='v', which maskKeyValuePairs does not
// see because the quote sits between the key and the separator.
func findQuotedKeyValue(text string, from int) (int, int, int, bool) {
	if indexQuote(text[from:]) < 0 {
		return 0, 0, 0, false // no quote anywhere ahead: one assembly scan, not a per-separator walk
	}
	for from < len(text) {
		sepAt := strings.IndexAny(text[from:], sepBytes)
		if sepAt < 0 {
			return 0, 0, 0, false
		}
		sep := from + sepAt
		if start, end, ok := quotedKeyValueAt(text, from, sep); ok {
			return start, end, end, true
		}
		from = sep + 1
	}
	return 0, 0, 0, false
}

// quotedKeyValueAt reports the value span behind the separator at sep when
// the text between from and sep ends in a quoted secret-shaped key. The key's
// quotes may be backslash-escaped, as in JSON serialised into a JSON string,
// {\"api_key\":\"v\"}: both quotes then carry the same run of backslashes,
// and a value that opens with that run and a quote ends at the next such run
// and quote (escapedValueEnd).
func quotedKeyValueAt(text string, from, sep int) (int, int, bool) {
	before := strings.TrimRight(text[from:sep], asciiSpace)
	quoteAt := from + len(before) - 1
	valStart := len(text) - len(strings.TrimLeft(text[sep+1:], asciiSpace))
	if len(before) == 0 || valStart == len(text) || !isQuote(text[quoteAt]) {
		return 0, 0, false
	}
	slashes, ok := quotedKeySlashes(text, from, before)
	if !ok {
		return 0, 0, false
	}
	if slashes > 0 {
		if end, ok := escapedValueEnd(text, valStart, text[quoteAt-slashes:quoteAt+1]); ok {
			return valStart, end, true
		}
	}
	return valStart, assignmentValueEnd(text, valStart), true
}

// quotedKeySlashes checks that before (the text from from up to the
// separator, trailing space trimmed) ends in a quoted secret-shaped key and
// returns the run of backslashes that escapes each of its two quotes.
func quotedKeySlashes(text string, from int, before string) (int, bool) {
	quoteAt := from + len(before) - 1
	// The backslashes in front of the closing quote, then the key itself.
	body := before[:len(before)-1]
	slashes := len(body) - len(strings.TrimRight(body, `\`))
	keyStart := from + len(strings.TrimRight(body[:len(body)-slashes], keyBytes))
	openAt := keyStart - 1 - slashes
	if keyStart == quoteAt-slashes || openAt < 0 || text[keyStart-1] != text[quoteAt] ||
		strings.TrimLeft(text[openAt:keyStart-1], `\`) != "" ||
		!IsSecretShapedKey(text[keyStart:quoteAt-slashes]) {
		return 0, false
	}
	return slashes, true
}

// escapedValueEnd reports where a value ends that opens with the escaped
// quote opener (s backslashes and a quote) and closes at the next opener that
// is the real closing quote at the same level of escaping. At level L the
// opener carries s = 2^(L-1)-1 backslashes and each backslash of the original
// text is s+1 of them (len(opener)), so the backslashes in front of an opener
// come in groups of len(opener): a closing quote is preceded by an even
// number of groups (an original run of backslashes that escapes nothing,
// however long, as in a value ending in a backslash), an escaped quote inside
// the value by an odd number.
func escapedValueEnd(text string, valStart int, opener string) (int, bool) {
	if !strings.HasPrefix(text[valStart:], opener) {
		return 0, false
	}
	from := valStart + len(opener)
	for from < len(text) {
		at := strings.Index(text[from:], opener)
		if at < 0 {
			return 0, false
		}
		at += from
		between := text[from:at]
		if run := len(between) - len(strings.TrimRight(between, `\`)); run%(2*len(opener)) == 0 {
			return at + len(opener), true
		}
		from = at + 1
	}
	return 0, false
}

// isQuote reports whether b opens or closes a quoted string.
func isQuote(b byte) bool { return b == '"' || b == '\'' }

// findBearerToken finds the token after the word Bearer (any case), as in an
// Authorization header or a curl argument: up to the next whitespace, or a
// quoted token through its closing quote.
func findBearerToken(text string, from int) (int, int, int, bool) {
	for from < len(text) {
		at := indexByteFold(text[from:], 'b')
		if at < 0 {
			return 0, 0, 0, false
		}
		i := from + at
		from = i + 1
		afterWord := i + len("bearer")
		if afterWord >= len(text) || !strings.EqualFold(text[i:afterWord], "bearer") || !startsWord(text, i) {
			continue
		}
		start := len(text) - len(strings.TrimLeft(text[afterWord:], asciiSpace))
		if start == afterWord || start == len(text) {
			continue
		}
		end := assignmentValueEnd(text, start)
		return start, end, end, true
	}
	return 0, 0, 0, false
}

// findSecretFlagValue finds the value of a secret-shaped command-line flag,
// --token abc, --api-key=abc, --client_secret "a b". The flag's last word
// decides (secretFlagWords); a following flag is not a value.
func findSecretFlagValue(text string, from int) (int, int, int, bool) {
	for from < len(text) {
		at := strings.Index(text[from:], "--")
		if at < 0 {
			return 0, 0, 0, false
		}
		start, end, next, ok := secretFlagValueAt(text, from+at)
		if ok {
			return start, end, end, true
		}
		from = next
	}
	return 0, 0, 0, false
}

// secretFlagValueAt reports the value span of the flag whose "--" sits at i,
// when the flag is secret-shaped and has a value, and where the search
// resumes either way.
func secretFlagValueAt(text string, i int) (start, end, next int, ok bool) {
	nameStart := i + 2
	nameLen := runLen(text[nameStart:], keyBytes)
	if nameLen == 0 || !startsWord(text, i) {
		return 0, 0, nameStart, false
	}
	next = nameStart + nameLen
	name := text[nameStart:next]
	if next >= len(text) || !secretFlagWords[strings.ToLower(name[strings.LastIndexAny(name, "-_.")+1:])] {
		return 0, 0, next, false
	}
	start, ok = flagValueStart(text, next)
	if !ok {
		return 0, 0, next, false
	}
	return start, assignmentValueEnd(text, start), next, true
}

// flagValueStart reports where a flag's value begins, given the index just
// past the flag's name: after an "=", else after the separating whitespace.
// A following flag is not a value.
func flagValueStart(text string, at int) (int, bool) {
	start := at + 1
	if text[at] != '=' {
		start = len(text) - len(strings.TrimLeft(text[at:], asciiSpace))
		if start == at {
			return 0, false
		}
	}
	if start >= len(text) || strings.HasPrefix(text[start:], "--") {
		return 0, false
	}
	return start, true
}

// findPrefixedBody finds a credential that announces itself by prefix: the
// prefix and the body after it, when the body is long enough to be a key.
func findPrefixedBody(text string, from int, prefix string) (int, int, int, bool) {
	for from < len(text) {
		at := strings.Index(text[from:], prefix)
		if at < 0 {
			return 0, 0, 0, false
		}
		i := from + at
		bodyStart := i + len(prefix)
		from = bodyStart
		if !startsWord(text, i) {
			continue
		}
		if body := runLen(text[bodyStart:], tokenBytes); body >= minPrefixedBody {
			return i, bodyStart + body, bodyStart + body, true
		}
	}
	return 0, 0, 0, false
}

// findJWT finds a three-segment JSON web token: a base64url JOSE header, a
// payload and a signature, joined by dots. The header is recognised by what it
// decodes to (a JSON object), not by its spelling: the encoding of {" begins
// eyJ, but JSON allows whitespace between the brace and the first key
// ({ "alg"... encodes to eyAi..., a newline to ewo...), and such a token is as
// much a credential. The search walks from dot to dot with strings functions,
// so it stays linear (see asciiSpace): each dot looks back over the one
// segment before it, and a segment is looked over once.
func findJWT(text string, from int) (int, int, int, bool) {
	for from < len(text) {
		dot := strings.IndexByte(text[from:], '.')
		if dot < 0 {
			return 0, 0, 0, false
		}
		dot += from
		start := from + len(strings.TrimRight(text[from:dot], tokenBytes))
		from = dot + 1
		if start == dot || !startsWord(text, start) {
			continue
		}
		if end := jwtEnd(text, start); end > 0 && isJOSEHeader(text[start:dot]) {
			return start, end, end, true
		}
	}
	return 0, 0, 0, false
}

// isJOSEHeader reports whether segment is the base64url encoding of a
// non-empty JSON object, however the JSON is spaced. A segment that begins
// eyJ (the encoding of {") is one even when it is cut short.
func isJOSEHeader(segment string) bool {
	if strings.HasPrefix(segment, "eyJ") {
		return true
	}
	raw, err := base64.RawURLEncoding.DecodeString(segment)
	if err != nil || !json.Valid(raw) {
		return false
	}
	object := bytes.Trim(raw, " \t\r\n")
	return len(object) > 2 && object[0] == '{' && object[len(object)-1] == '}'
}

// jwtEnd returns where the token whose header starts at i ends, or -1 when
// the header is not followed by two dot-joined, non-empty segments.
func jwtEnd(text string, i int) int {
	end := i + runLen(text[i:], tokenBytes)
	for segment := 0; segment < 2; segment++ {
		if end >= len(text) || text[end] != '.' {
			return -1
		}
		n := runLen(text[end+1:], tokenBytes)
		if n == 0 {
			return -1
		}
		end += 1 + n
	}
	return end
}

// assignmentValueEnd returns where the value starting at start ends: after
// the closing quote of a quoted string, else at the next whitespace. A
// backslash escapes the byte after it inside a quoted string, so "a\"b" is one
// value and the secret is masked through its real closing quote, never to an
// escaped one that leaves a suffix in the clear. A quote that never closes
// falls back to the next whitespace, as the regular expression this scan
// replaced did.
func assignmentValueEnd(text string, start int) int {
	if quote := text[start]; isQuote(quote) {
		if closing := closingQuote(text, start+1, quote); closing >= 0 {
			return closing + 1
		}
	}
	if i := strings.IndexAny(text[start+1:], asciiSpace); i >= 0 {
		return start + 1 + i
	}
	return len(text)
}

// closingQuote returns the index of the first quote at or after from that is
// not escaped by a backslash, or -1. It jumps from quote or backslash to the
// next with indexQuoteOrBackslash, so it stays linear (see asciiSpace).
func closingQuote(text string, from int, quote byte) int {
	for from < len(text) {
		at := indexQuoteOrBackslash(text[from:], quote)
		if at < 0 {
			return -1
		}
		from += at
		if text[from] == quote {
			return from
		}
		from += 2 // a backslash and the byte it escapes
	}
	return -1
}

// indexByteFold is the index of the first b or its upper-case form in text
// (b is a lower-case ASCII letter), or -1. Each IndexByte is an assembly scan
// that the race detector does not instrument per byte. The scan looks at a
// window that doubles until either case turns up, so a text holding only one
// case ("Bearer x Bearer y ..." has no lower-case b) costs the distance to
// its first hit and not the rest of the text: a scan of the whole remainder
// for the other case at every hit made a megabyte of Bearer tokens quadratic.
func indexByteFold(text string, b byte) int {
	for window := 64; ; window *= 2 {
		head := text
		if window < len(text) {
			head = text[:window]
		}
		lower, upper := strings.IndexByte(head, b), strings.IndexByte(head, b-'a'+'A')
		switch {
		case lower >= 0 && (upper < 0 || lower < upper):
			return lower
		case upper >= 0:
			return upper
		case len(head) == len(text):
			return -1
		}
	}
}

// indexQuote is the index of the first single or double quote in text, or -1.
func indexQuote(text string) int {
	double := strings.IndexByte(text, '"')
	if double < 0 {
		return strings.IndexByte(text, '\'')
	}
	if single := strings.IndexByte(text[:double], '\''); single >= 0 {
		return single
	}
	return double
}

// indexQuoteOrBackslash is the index of the first quote or backslash in text.
func indexQuoteOrBackslash(text string, quote byte) int {
	for i := 0; i < len(text); i++ {
		if c := text[i]; c == quote || c == '\\' {
			return i
		}
	}
	return -1
}

// scrubValues lists the session env values to remove by value. There is no length
// floor (SPEC §6.4: env values never appear): only the empty value, which
// has nothing to remove, is skipped.
func scrubValues(sessionEnvs ...map[string]string) []string {
	var values []string
	for _, sessionEnv := range sessionEnvs {
		for _, value := range sessionEnv {
			if value == "" {
				continue
			}
			values = append(values, value)
		}
	}
	return values
}

// truncate caps text at limit bytes on a rune boundary and marks the cut.
func truncate(text string, limit int) string {
	if limit <= 0 || len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}

// scrub removes every session env value from text by value, without the
// KEY=VALUE masking: it is for identity fields (a name, a path) where only
// the env values themselves must not survive. Values that overlap are masked
// as one span.
func scrub(text string, sessionEnvs ...map[string]string) string {
	return maskSpans(text, mergeFinders(valueFinders(scrubValues(sessionEnvs...))).find)
}

// redactedError is an error whose text went through Redact, keeping the
// original in the chain for errors.Is/As.
type redactedError struct {
	text string
	err  error
}

func (e *redactedError) Error() string { return e.text }
func (e *redactedError) Unwrap() error { return e.err }

// redactError scrubs a recordable error so its text carries no session env
// value either (SPEC §10.1: none in the captured record).
func redactError(err error, sessionEnvs ...map[string]string) error {
	return &redactedError{text: Redact(err.Error(), sessionEnvs...), err: err}
}

// stripNUL removes every NUL byte. A NUL cannot be carried in a process
// environment: exec refuses the whole spawn with "environment variable
// contains NUL", which would lose the event after its pair was claimed.
func stripNUL(text string) string {
	if !strings.ContainsRune(text, 0) {
		return text
	}
	return strings.ReplaceAll(text, "\x00", "")
}

// stripRequestNUL returns the request with NUL removed from every string that
// is exported in the environment or the payload: the session fields, the
// event's kind, reason and message, and the deck host and version (SPEC
// §10.1). It runs first, before the offered-kind check and the by-value
// scrub, so a value split by a NUL is still recognised. The configured
// command is left as written.
func stripRequestNUL(req Request) Request {
	s := &req.Session
	for _, field := range []*string{
		&s.ID, &s.Name, &s.Slug, &s.CWD, &s.Agent, &s.Group, &s.PermissionProfile,
		&s.ConversationID, &s.LaunchKind, &s.Status, &s.Reason,
		&req.Event.Kind, &req.Event.Reason, &req.Event.Message,
		&req.Deck.Host, &req.Deck.Version,
	} {
		*field = stripNUL(*field)
	}
	return req
}

// sanitize returns the request with every string that reaches the script's
// environment or payload scrubbed of session env values (SPEC §10.1: "Env
// values never appear" there). Free-text reasons also get the §6.4 masking;
// the message is handled by safeMessage, the kind is from the offered set.
func sanitize(req Request) Request {
	envs := req.sessionEnvs()
	s := &req.Session
	for _, field := range []*string{
		&s.ID, &s.Name, &s.Slug, &s.CWD, &s.Agent, &s.Group, &s.PermissionProfile,
		&s.ConversationID, &s.LaunchKind, &s.Status, &req.Deck.Host, &req.Deck.Version,
	} {
		*field = scrub(*field, envs...)
	}
	s.Reason = Redact(s.Reason, envs...)
	req.Event.Reason = Redact(req.Event.Reason, envs...)
	return req
}
