package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// R558: `<name>: sent` is printed when the message is sent, not once deck has
// recorded it. The audit write has not begun while ctlSendBeforeRecord runs.
func TestSendWaitTurnPrintsSentBeforeTheAuditRecord(t *testing.T) {
	cases := map[string]struct {
		status  string
		options []string
	}{
		"an idle row":  {status: "idle"},
		"after --wait": {status: "running", options: []string{"--wait"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r := newTurnRig(t, "claude", c.status, sendEmpty)
			r.script()
			if c.status == "running" {
				timer := time.AfterFunc(500*time.Millisecond, func() { r.hook("idle", "stop") })
				defer timer.Stop()
			}
			during := "unset"
			ctlSendBeforeRecord = func() {
				r.pane.awaitTyped()
				during = r.stdout.String()
				r.hook("running", "user_prompt_submitted")
				r.hook("idle", "stop")
			}
			r.ends(r.send(append(c.options, "--timeout", "30s")...), 0, "")
			if during != "one: sent\n" {
				t.Errorf("stdout before the audit write = %q, want the sent line", during)
			}
		})
	}
}

// R558: a message that was typed is reported as sent also when its record
// then fails.
func TestSendWaitTurnKeepsTheSentLineWhenTheAuditRecordFails(t *testing.T) {
	r := newTurnRig(t, "claude", "idle", sendEmpty)
	ctlSendBeforeRecord = func() { breakEvents(t) }
	code := r.send("--timeout", "30s")
	if code != 1 || r.stdout.String() != "one: sent\n" || !strings.Contains(r.stderr.String(), "was sent but its audit record failed") {
		t.Errorf("exit %d stdout %q stderr %q, want 1, the sent line and the record's failure", code, r.stdout.String(), r.stderr.String())
	}
}

// R558: --json has no sent line: one object, at the end.
func TestSendWaitTurnJSONPrintsNothingBeforeTheAuditRecord(t *testing.T) {
	r := newTurnRig(t, "claude", "idle", sendEmpty)
	r.script()
	during := "unset"
	ctlSendBeforeRecord = func() {
		during = r.stdout.String()
		r.hook("running", "user_prompt_submitted")
		r.hook("idle", "stop")
	}
	code := r.send("--json", "--timeout", "30s")
	var view map[string]any
	if err := json.Unmarshal(r.stdout.Bytes(), &view); err != nil {
		t.Fatalf("stdout %q is not one JSON object: %v", r.stdout.String(), err)
	}
	if code != 0 || during != "" || view["outcome"] != "idle" || strings.Contains(r.stdout.String(), ": sent") {
		t.Errorf("exit %d during %q stdout %q stderr %q", code, during, r.stdout.String(), r.stderr.String())
	}
}

// R558: a message that was not delivered prints no sent line.
func TestSendWaitTurnPrintsNoSentLineForAnUndeliveredMessage(t *testing.T) {
	cases := map[string]struct {
		screen string
		code   int
		cause  string
	}{
		"typed text": {screen: sendDraft, code: 4, cause: "input line"},
		"a dialog":   {screen: composerGolden(t, "claude", "dialog"), code: 4, cause: "waiting for an answer"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r := newTurnRig(t, "claude", "idle", c.screen)
			code := r.send("--timeout", "30s")
			wantRefused(t, r.pane, code, r.stdout.String(), r.stderr.String(), c.code, c.cause)
		})
	}
}
