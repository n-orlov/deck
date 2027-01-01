package main

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/skill"
)

// The skill names a verb's options in three places: a full `deck -ctl ...`
// invocation (ctl_install_skill_test.go), an inline span such as
// `send --wait-turn`, and an entry of its list of options. This file reads the
// last two.

var (
	skillFenceRE = regexp.MustCompile("(?s)```.*?```")
	skillSpanRE  = regexp.MustCompile("`([^`]+)`")
	// skillEntryRE is a list item headed by code spans and a colon, with its
	// indented continuation lines.
	skillEntryRE = regexp.MustCompile("(?m)^- (`[^`\n]+`(?:, `[^`\n]+`)*):(.*(?:\n  .*)*)")
)

// skillOptionWords are the words of a span that name an option: -x or --xyz,
// without an =value, up to a `--` argument.
func skillOptionWords(words []string) []string {
	var options []string
	for _, w := range words {
		if w == "--" {
			break
		}
		name, _, _ := strings.Cut(w, "=")
		if len(name) < 2 || name == ctlFlag || name == "--help" || name == "-h" {
			continue
		}
		if name[0] == '-' && strings.Trim(name[1:2], "-abcdefghijklmnopqrstuvwxyz") == "" {
			options = append(options, name)
		}
	}
	return options
}

// skillVerbPath splits words that start with a verb (and, for group, a
// subcommand) from the rest; ok is false when they start with no verb.
func skillVerbPath(words []string) (path string, rest []string, ok bool) {
	if len(words) > 0 && words[0] == ctlFlag {
		words = words[1:]
	}
	if len(words) == 0 {
		return "", nil, false
	}
	if _, ok := ctlVerbs[words[0]]; !ok {
		return "", nil, false
	}
	if words[0] == "group" && len(words) > 1 && slices.Contains(ctlProbeGroupSubs, words[1]) {
		return words[0] + " " + words[1], words[2:], true
	}
	return words[0], words[1:], true
}

// skillListedOptions maps each verb of the skill's list of options to the
// options its entry names.
func skillListedOptions(text string) map[string][]string {
	listed := map[string][]string{}
	for _, entry := range skillEntryRE.FindAllStringSubmatch(text, -1) {
		var options []string
		for _, span := range skillSpanRE.FindAllStringSubmatch(entry[2], -1) {
			options = append(options, skillOptionWords(strings.Fields(span[1]))...)
		}
		for _, head := range skillSpanRE.FindAllStringSubmatch(entry[1], -1) {
			if path, _, ok := skillVerbPath(strings.Fields(head[1])); ok {
				listed[path] = append(listed[path], options...)
			}
		}
	}
	return listed
}

// skillSpanOptions maps each verb an inline span starts with to the options
// that span names.
func skillSpanOptions(text string) map[string][]string {
	named := map[string][]string{}
	for _, span := range skillSpanRE.FindAllStringSubmatch(skillFenceRE.ReplaceAllString(text, ""), -1) {
		if path, rest, ok := skillVerbPath(strings.Fields(span[1])); ok {
			named[path] = append(named[path], skillOptionWords(rest)...)
		}
	}
	return named
}

// skillVerbAccepts asks the verb's real parser whether it takes option. `help`
// and a bare `group` take none.
func skillVerbAccepts(path, option string) bool {
	if path == "help" || path == "group" {
		return false
	}
	finding, known := ctlProbe(strings.Fields(path), []string{option})
	return known && finding == ""
}

// skillVerbOptionFindings reports every option the list or a span names for a
// verb that does not accept it.
func skillVerbOptionFindings(text string) []string {
	var findings []string
	for _, named := range []map[string][]string{skillListedOptions(text), skillSpanOptions(text)} {
		for path, options := range named {
			for _, option := range options {
				if !skillVerbAccepts(path, option) {
					findings = append(findings, path+" does not accept "+option)
				}
			}
		}
	}
	slices.Sort(findings)
	return slices.Compact(findings)
}

// R559: the options the bundled skill lists, verb by verb, are the ones the
// check above reads, the new ones of send and read among them.
func TestBundledSkillListsTheCurrentOptions(t *testing.T) {
	listed := skillListedOptions(skill.Body())
	for path, want := range map[string][]string{
		"new": {"--wait"}, "wait": {"--timeout"}, "read": {"--pane", "--ansi"},
		"send": {"--wait-turn", "--ignore-input"}, "group delete": {"--yes"},
	} {
		for _, option := range want {
			if !slices.Contains(listed[path], option) {
				t.Errorf("the skill's list names %q for %s, want %s among them", listed[path], path, option)
			}
		}
	}
	if named := skillSpanOptions(skill.Body()); !slices.Contains(named["send"], "--wait-turn") {
		t.Errorf("no inline `send --wait-turn` was read: %v", named)
	}
}

// R559: what the skill tells an agent about a follow-up and the input line.
func TestBodyTeachesWaitTurnAndTheInputLine(t *testing.T) {
	body := strings.Join(strings.Fields(skill.Body()), " ")
	for _, want := range []string{
		"Follow up with `send --wait-turn`, started as a background job",
		"Do not run `send` and then `wait` instead",
		"end too early",
		"`idle` does not mean the input line is empty",
		"Text after the prompt sign on a pane may be the agent's own suggestion",
		"`input` in `show --json` tells which it is",
		"After exit 1, or when the command was killed, the message may have been sent",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the bundled skill does not say %q", want)
		}
	}
}
