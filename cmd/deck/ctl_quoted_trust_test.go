package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// quotedTrustCapture is the real trust capture as other text carries it: its
// lines indented two cells, with its rule or without.
func quotedTrustCapture(t *testing.T, rule bool) string {
	t.Helper()
	var quoted []string
	for _, line := range strings.Split(strings.Trim(ctlPromptCapture(t, "claude", "waiting-trust-folder.txt"), "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "─") && !rule:
		case line == "":
			quoted = append(quoted, "")
		default:
			quoted = append(quoted, "  "+line)
		}
	}
	return strings.Join(quoted, "\n")
}

// TestCtlPromptAndAnswerOnAQuotedTrustDialog (R522, R514): a real dialog of
// another kind that carries the trust dialog as quoted text is that dialog:
// `prompt` gives its reason and no options, and `answer` exits 4 with no key.
func TestCtlPromptAndAnswerOnAQuotedTrustDialog(t *testing.T) {
	// A question in the permission prompt's words, with no `Yes` of its own.
	proceed := strings.NewReplacer("Red or blue?\n  ❯ 1. Red\n", "Do you want to proceed?\n  ❯ 1. Continue\n", "2. Blue", "2. Stop")
	asIs := strings.NewReplacer()
	for name, tc := range map[string]struct {
		capture, before, reason string
		edit                    *strings.Replacer
	}{
		"above the question":     {"waiting-question.txt", "  Ask · Color\n", "question", asIs},
		"in the question text":   {"waiting-question.txt", "  ❯ 1. Red\n", "question", asIs},
		"in a Continue question": {"waiting-question.txt", "  Do you want to proceed?\n", "question", proceed},
		"in the plan body":       {"waiting-plan.txt", "   Verification\n", "plan approval", asIs},
		"in the permission":      {"waiting-permission.txt", " Do you want to proceed?\n", "permission prompt", asIs},
		"in a permission option": {"waiting-permission.txt", "   3. Yes, and switch", "permission prompt", asIs},
	} {
		for quoting, rule := range map[string]bool{"with rule": true, "without rule": false} {
			t.Run(name+", "+quoting, func(t *testing.T) {
				capture := tc.edit.Replace(strings.TrimRight(ctlPromptCapture(t, "claude", tc.capture), "\n "))
				if !strings.Contains(capture, tc.before) {
					t.Fatalf("capture %s lacks %q", tc.capture, tc.before)
				}
				screens := map[string]string{
					"quoted":       strings.Replace(capture, tc.before, quotedTrustCapture(t, rule)+"\n\n"+tc.before, 1),
					"quoted.Enter": "idle",
					"idle":         ctlPromptCapture(t, "claude", "idle-no-shell.txt"),
				}
				s := startCtlDialog(t, "claude", "quoted", screens)
				assertCtlPromptWithoutOptions(t, s, tc.reason)
				for _, option := range []string{answerNo, answerYes} {
					code, stdout, stderr := runWithEnv(t, s.env, "-ctl", "answer", "asking", option)
					if code != 4 || stdout != "" {
						t.Fatalf("answer %q: exit=%d stdout=%q stderr=%q, want 4 and no output", option, code, stdout, stderr)
					}
				}
				events, lines, _ := s.answered(t)
				if keys := s.keys(t); len(keys) != 0 || len(events) != 0 || len(lines) != 0 {
					t.Fatalf("keys=%v events=%d audit lines=%d, want none", keys, len(events), len(lines))
				}
			})
		}
	}
}

// assertCtlPromptWithoutOptions checks that `prompt --json` reports reason and
// offers nothing to answer.
func assertCtlPromptWithoutOptions(t *testing.T, s ctlDialogSession, reason string) {
	t.Helper()
	code, stdout, stderr := runWithEnv(t, s.env, "-ctl", "prompt", "asking", "--json")
	var got struct {
		Reason   string    `json:"reason"`
		Options  *[]string `json:"options"`
		Selected *string   `json:"selected"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); code != 0 || err != nil {
		t.Fatalf("prompt: exit=%d stdout=%q stderr=%q: %v", code, stdout, stderr, err)
	}
	if got.Reason != reason || got.Options == nil || len(*got.Options) != 0 || got.Selected == nil || *got.Selected != "" {
		t.Fatalf("prompt: %s, want reason %q with options [] and selected \"\"", stdout, reason)
	}
}
