package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
)

const turnConversation = "11111111-2222-4333-8444-555555555555"

// Made-up Claude screens of a turn.
var (
	turnErrorScreen = "❯ an earlier made-up prompt\n  ⎿  API Error: a made-up failure\n\n" + sendRule +
		"\n❯ \n" + sendRule + "\n  ⏸ manual mode on"
)

const (
	turnReply  = `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Done."}]}}` + "\n"
	turnPrompt = `{"type":"user","message":{"role":"user","content":"made-up message"}}` + "\n"
	turnTitle  = `{"type":"ai-title","aiTitle":"A made-up title"}` + "\n"
)

// turnRig is a session with a live pane, a conversation whose transcript holds
// one earlier reply, and a pane sample every second.
type turnRig struct {
	t          *testing.T
	env        []string
	pane       *sendPane
	db         *store.Store
	transcript string
	// samples holds the status of every sample the wait for the turn took.
	samples []string
	stdout  bytes.Buffer
	stderr  bytes.Buffer
}

func newTurnRig(t *testing.T, kind, status, screen string) *turnRig {
	t.Helper()
	env, pane := sendSession(t, kind, status, screen)
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "default")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(settings.Paths.ConfigFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings.Paths.ConfigFile, []byte("capture_min_interval = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &turnRig{t: t, env: env, pane: pane, db: sendStore(t),
		transcript: filepath.Join(os.Getenv("HOME"), ".claude", "projects", "-work", turnConversation+".jsonl")}
	if err := r.db.SetConversationID(context.Background(), "id-one", turnConversation, "hook", time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(r.transcript), 0o700); err != nil { //nolint:gosec // G703: under the test's temporary HOME
		t.Fatal(err)
	}
	r.write(turnReply)
	wasLooked, wasAfter, wasBefore := ctlTurnLooked, ctlSendAfterWait, ctlSendBeforeRecord
	t.Cleanup(func() { ctlTurnLooked, ctlSendAfterWait, ctlSendBeforeRecord = wasLooked, wasAfter, wasBefore })
	return r
}

// write appends records to the transcript.
func (r *turnRig) write(records string) {
	r.t.Helper()
	f, err := os.OpenFile(r.transcript, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString(records); err != nil {
		r.t.Fatal(err)
	}
}

// hook writes the status and the event of kind, as the agent's hook does.
func (r *turnRig) hook(status, kind string) {
	r.t.Helper()
	if err := r.db.UpdateSessionStatus(context.Background(), store.StatusUpdateInput{
		SessionID: "id-one", Status: status, Reason: "made up", Source: "hook",
		At: time.Now().UnixMilli(), EventKind: kind,
	}); err != nil {
		r.t.Error(err)
	}
}

// step is what happens once a sample has read as after says.
type step struct {
	after string
	do    func()
}

// script runs the steps in order, each after the first sample that reads as it
// asks, once the one before has run.
func (r *turnRig) script(steps ...step) {
	ctlTurnLooked = func(sample *service.PaneSample) {
		if sample == nil {
			return
		}
		r.samples = append(r.samples, sample.Status)
		if len(steps) > 0 && steps[0].after == sample.Status {
			do := steps[0].do
			steps = steps[1:]
			do()
		}
	}
}

func (r *turnRig) show(screen string) func() { return func() { r.redraw(screen) } }

// redraw shows screen as an agent redraws it, in place: what was there before
// does not stay in the scrollback.
func (r *turnRig) redraw(screen string) {
	r.t.Helper()
	r.pane.show(screen)
	if out, err := exec.Command("tmux", "-L", os.Getenv("DECK_TMUX_SOCKET"), "clear-history", "-t", r.pane.target).CombinedOutput(); err != nil { //nolint:gosec // a test's own private tmux socket
		r.t.Errorf("clear-history: %v: %s", err, out)
	}
}

// send runs `send one --wait-turn` with options and returns its exit code.
func (r *turnRig) send(options ...string) int {
	r.t.Helper()
	for _, kv := range r.env {
		key, value, _ := strings.Cut(kv, "=")
		r.t.Setenv(key, value)
	}
	r.stdout.Reset()
	r.stderr.Reset()
	args := append(append([]string{"deck", "-ctl", "send", "one", "--wait-turn"}, options...), "-m", "made-up message")
	return run(args, strings.NewReader(""), &r.stdout, &r.stderr)
}

// ends checks the exit code and the cause of a send whose message was typed.
func (r *turnRig) ends(code, want int, cause string) {
	r.t.Helper()
	if code != want || r.stdout.String() != "one: sent\n" || !strings.Contains(r.stderr.String(), cause) {
		r.t.Errorf("exit %d stdout %q stderr %q (samples %q), want %d, the sent line and %q",
			code, r.stdout.String(), r.stderr.String(), r.samples, want, cause)
	}
	if want != 0 && !strings.Contains(r.stderr.String(), "the message was sent") {
		r.t.Errorf("stderr %q does not say that the message was sent", r.stderr.String())
	}
	if want == 0 && r.stderr.Len() > 0 {
		r.t.Errorf("stderr %q on exit 0", r.stderr.String())
	}
}

// goesOn checks a send whose wait ran to its --timeout, having sampled the pane
// more than once.
func (r *turnRig) goesOn(code int) {
	r.t.Helper()
	r.ends(code, 5, "timed out waiting for the turn")
	if len(r.samples) < 2 {
		r.t.Errorf("samples %q, want the pane sampled again and again", r.samples)
	}
}

// R558: the stop of the turn that --wait waited for is not the sent message's.
func TestSendWaitTurnIsNotEndedByTheStopItWaitedFor(t *testing.T) {
	r := newTurnRig(t, "claude", "running", sendEmpty)
	r.script()
	timer := time.AfterFunc(500*time.Millisecond, func() { r.hook("idle", "stop") })
	defer timer.Stop()
	r.goesOn(r.send("--wait", "--timeout", "6s"))
}

// R558: nor are a stop and a reply that land after that wait ended and before
// the boundary is read.
func TestSendWaitTurnCountsNothingFromBeforeTheSubmission(t *testing.T) {
	r := newTurnRig(t, "claude", "idle", sendEmpty)
	r.script()
	ctlSendAfterWait = func() {
		r.hook("running", "user_prompt_submitted")
		r.hook("idle", "stop")
		r.write(turnReply)
	}
	r.goesOn(r.send("--wait", "--timeout", "4s"))
}

// forget makes the session one whose conversation deck does not know, with no
// transcript, and learn gives it that conversation.
func (r *turnRig) forget() {
	r.t.Helper()
	if err := r.db.ForgetConversationID(context.Background(), "id-one", turnConversation, "hook", time.Now().UnixMilli()); err != nil {
		r.t.Fatal(err)
	}
	if err := os.Remove(r.transcript); err != nil {
		r.t.Fatal(err)
	}
}

func (r *turnRig) learn() {
	if err := r.db.SetConversationID(context.Background(), "id-one", turnConversation, "hook", time.Now().UnixMilli()); err != nil {
		r.t.Error(err)
	}
}

// R558: a reply from before the submission counts for nothing also when deck
// learns only after it which conversation the session has; a reply that comes
// after it does.
func TestSendWaitTurnWithAConversationLearnedAfterTheSubmission(t *testing.T) {
	datedReply := func() string {
		return strings.Replace(turnReply, "{", `{"timestamp":"`+time.Now().UTC().Format("2006-01-02T15:04:05.000Z")+`",`, 1)
	}
	start := func(t *testing.T) *turnRig {
		r := newTurnRig(t, "claude", "running", sendEmpty)
		r.forget()
		timer := time.AfterFunc(500*time.Millisecond, func() { r.hook("idle", "stop") })
		t.Cleanup(func() { timer.Stop() })
		ctlSendAfterWait = func() {
			r.hook("idle", "stop")
			r.write(turnReply + datedReply())
		}
		return r
	}
	t.Run("the old replies alone", func(t *testing.T) {
		r := start(t)
		r.script(step{"idle", r.learn})
		r.goesOn(r.send("--wait", "--timeout", "6s"))
	})
	t.Run("a new reply once it is known", func(t *testing.T) {
		r := start(t)
		r.script(step{"idle", r.learn}, step{"idle", func() { r.write(turnReply) }})
		r.ends(r.send("--wait", "--timeout", "30s"), 0, "")
	})
	for name, reply := range map[string]func() string{"dated": datedReply, "undated": func() string { return turnReply }} {
		t.Run("a new reply before it is known/"+name, func(t *testing.T) {
			r := start(t)
			r.script(step{"idle", func() { r.write(reply()); r.learn() }})
			r.ends(r.send("--wait", "--timeout", "30s"), 0, "")
		})
		t.Run("a new reply before it is known, on a fresh running row/"+name, func(t *testing.T) {
			r := start(t)
			ctlSendBeforeRecord = func() { r.hook("running", "user_prompt_submitted") }
			r.script(step{"idle", func() { r.write(reply()); r.learn() }})
			r.ends(r.send("--wait", "--timeout", "30s"), 0, "")
		})
	}
	t.Run("the first reply of its transcript", func(t *testing.T) {
		r := start(t)
		ctlSendAfterWait = func() {}
		r.script(step{"idle", func() { r.write(turnPrompt + turnReply); r.learn() }})
		r.ends(r.send("--wait", "--timeout", "30s"), 0, "")
	})
}

// R558: the first reply of a conversation whose transcript the agent had not
// begun at the submission is new.
func TestSendWaitTurnSeesTheFirstReplyOfAConversation(t *testing.T) {
	r := newTurnRig(t, "claude", "idle", sendEmpty)
	if err := os.Remove(r.transcript); err != nil {
		t.Fatal(err)
	}
	r.script(step{"idle", func() { r.write(turnPrompt + turnReply) }})
	r.ends(r.send("--timeout", "30s"), 0, "")
}

// R558: an idle row and pane right after the send end nothing; the turn that
// begins late does.
func TestSendWaitTurnWaitsForATurnThatBeginsLate(t *testing.T) {
	r := newTurnRig(t, "claude", "idle", sendEmpty)
	quiet := 0
	working := func() { quiet = len(r.samples); r.redraw(sendWorking) }
	r.script(step{"idle", func() {}}, step{"idle", working}, step{"running", r.show(sendEmpty)})
	r.ends(r.send("--timeout", "30s"), 0, "")
	if quiet < 2 {
		t.Errorf("samples %q: want two idle samples before the turn began", r.samples)
	}
}

// R558: a turn that ends before the send's audit record is written ends the
// wait.
func TestSendWaitTurnSeesATurnThatEndsBeforeTheAuditRecord(t *testing.T) {
	r := newTurnRig(t, "claude", "idle", sendEmpty)
	r.script()
	ctlSendBeforeRecord = func() {
		r.hook("running", "user_prompt_submitted")
		r.hook("idle", "stop")
	}
	r.ends(r.send("--timeout", "30s"), 0, "")
	row, err := r.db.GetSession(context.Background(), "id-one")
	if err != nil || row.Status != "idle" {
		t.Errorf("row %q %v", row.Status, err)
	}
}

// R558: with the stop hook missed, on a row that says running and on one that
// said error, the samples and the transcript end the wait.
func TestSendWaitTurnWithAMissedStopHook(t *testing.T) {
	rows := map[string]string{"running with a fresh status": "idle", "error": "error"}
	for name, status := range rows {
		newRig := func(t *testing.T) *turnRig {
			r := newTurnRig(t, "claude", status, sendEmpty)
			if status == "idle" {
				ctlSendBeforeRecord = func() { r.hook("running", "user_prompt_submitted") }
			}
			return r
		}
		t.Run(name+"/working then idle", func(t *testing.T) {
			r := newRig(t)
			r.script(step{"idle", r.show(sendWorking)}, step{"running", r.show(sendEmpty)})
			r.ends(r.send("--timeout", "30s"), 0, "")
		})
		t.Run(name+"/a new reply with the same text, then idle", func(t *testing.T) {
			r := newRig(t)
			r.script(step{"idle", func() { r.write(turnReply) }})
			r.ends(r.send("--timeout", "30s"), 0, "")
		})
		t.Run(name+"/an idle sample alone", func(t *testing.T) {
			r := newRig(t)
			r.script()
			r.goesOn(r.send("--timeout", "3500ms"))
		})
		t.Run(name+"/a prompt and a title record", func(t *testing.T) {
			r := newRig(t)
			r.script(step{"idle", func() { r.write(turnPrompt + turnTitle) }})
			r.goesOn(r.send("--timeout", "3500ms"))
		})
	}
}

// R558: a question, by its event or from the pane alone, is exit 6.
func TestSendWaitTurnWaitingIsExit6(t *testing.T) {
	t.Run("by an event", func(t *testing.T) {
		r := newTurnRig(t, "claude", "idle", sendEmpty)
		r.script(step{"idle", func() { r.hook("waiting", "permission_request") }})
		r.ends(r.send("--timeout", "30s"), 6, "waiting for an answer")
	})
	t.Run("from the pane alone", func(t *testing.T) {
		r := newTurnRig(t, "claude", "idle", sendEmpty)
		r.script(step{"idle", r.show(composerGolden(t, "claude", "dialog"))})
		r.ends(r.send("--timeout", "30s"), 6, "waiting for an answer")
	})
	t.Run("a Pi dialog", func(t *testing.T) {
		dialog := "Pick one\n  a made-up choice\n↑↓ navigate  enter select  escape/ctrl+c cancel"
		pi, _ := newAgentRegistry().Lookup("pi")
		if status, _ := pi.Probe(dialog); status == "waiting" || !agent.DialogFocused(pi, dialog) {
			t.Fatalf("the made-up dialog must be found by DialogFocused, not by the probe (%q)", status)
		}
		r := newTurnRig(t, "pi", "idle", "a made-up screen")
		r.script(step{"", r.show(dialog)})
		r.ends(r.send("--timeout", "30s"), 6, "waiting for an answer")
	})
}

// R558: an error, and a session that is stopped, gone or launched again after
// the submission, are exit 7.
func TestSendWaitTurnExit7(t *testing.T) {
	cases := map[string]struct {
		cause string
		do    func(r *turnRig)
	}{
		"an error on the pane": {"errored", func(r *turnRig) { r.redraw(turnErrorScreen) }},
		"a failure hook":       {"errored", func(r *turnRig) { r.hook("error", "stop_failure") }},
		"stopped":              {"stopped", func(r *turnRig) { r.hook("stopped", "session_end") }},
		"gone": {"stopped", func(r *turnRig) {
			socket := os.Getenv("DECK_TMUX_SOCKET")
			for _, args := range [][]string{{"new-session", "-d", "-s", "other", "sleep 60"}, {"kill-session", "-t", r.pane.target}} {
				if out, err := exec.Command("tmux", append([]string{"-L", socket}, args...)...).CombinedOutput(); err != nil { //nolint:gosec // a test's own private tmux socket
					r.t.Errorf("tmux %v: %v: %s", args, err, out)
				}
			}
		}},
		"launched again": {"was launched again", func(r *turnRig) {
			r.hook("stopped", "session_end")
			got, err := r.db.AcquireLaunchLease(context.Background(), "id-one", "1@boot", time.Minute, time.Now().UnixMilli())
			if err != nil || got.LaunchGeneration == "" {
				r.t.Errorf("relaunch: %+v %v", got, err)
			}
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := newTurnRig(t, "claude", "idle", sendEmpty)
			r.script(step{"idle", func() { tc.do(r) }})
			r.ends(r.send("--timeout", "30s"), 7, tc.cause)
		})
	}
}

// R558: an error the pane already showed at the submission counts only after a
// sign of the new turn, or after a sample without it; a failure hook counts at
// once.
func TestSendWaitTurnAndAnOldErrorOnThePane(t *testing.T) {
	t.Run("does not end the wait by itself", func(t *testing.T) {
		r := newTurnRig(t, "claude", "error", turnErrorScreen)
		r.script()
		r.goesOn(r.send("--timeout", "3500ms"))
		if r.samples[0] != "error" {
			t.Errorf("samples %q, want the old error sampled", r.samples)
		}
	})
	t.Run("counts after a sign of the new turn", func(t *testing.T) {
		r := newTurnRig(t, "claude", "idle", turnErrorScreen)
		r.script(step{"error", func() { r.hook("running", "user_prompt_submitted") }})
		r.ends(r.send("--timeout", "30s"), 7, "errored")
	})
	t.Run("counts after a sample without it", func(t *testing.T) {
		r := newTurnRig(t, "claude", "idle", turnErrorScreen)
		r.script(step{"error", r.show(sendEmpty)}, step{"idle", r.show(turnErrorScreen)})
		r.ends(r.send("--timeout", "30s"), 7, "errored")
		if want := "error idle"; !strings.HasPrefix(strings.Join(r.samples, " "), want) {
			t.Errorf("samples %q, want %q first", r.samples, want)
		}
	})
	t.Run("a failure hook counts at once", func(t *testing.T) {
		r := newTurnRig(t, "claude", "idle", turnErrorScreen)
		r.script()
		ctlSendBeforeRecord = func() { r.hook("error", "stop_failure") }
		r.ends(r.send("--timeout", "30s"), 7, "errored")
		if len(r.samples) != 0 {
			t.Errorf("samples %q, want the wait ended at once", r.samples)
		}
	})
}

// R558: one --timeout covers the wait before the message and the wait for the
// turn, and exit 5 says whether the message was sent.
func TestSendWaitTurnOneTimeout(t *testing.T) {
	t.Run("the turn gets the rest", func(t *testing.T) {
		r := newTurnRig(t, "claude", "running", sendEmpty)
		r.script()
		timer := time.AfterFunc(4*time.Second, func() { r.hook("idle", "stop") })
		defer timer.Stop()
		began := time.Now()
		r.goesOn(r.send("--wait", "--timeout", "8s"))
		// A second budget would end no sooner than 12s.
		if took := time.Since(began); took < 8*time.Second || took > 11500*time.Millisecond {
			t.Errorf("the send took %s, want the one 8s", took)
		}
	})
	t.Run("before the send", func(t *testing.T) {
		r := newTurnRig(t, "claude", "running", sendEmpty)
		code := r.send("--wait", "--timeout", "1s")
		wantRefused(t, r.pane, code, r.stdout.String(), r.stderr.String(), 5, "nothing was sent")
	})
	t.Run("does not imply --wait", func(t *testing.T) {
		r := newTurnRig(t, "claude", "running", sendEmpty)
		code := r.send("--timeout", "1s")
		wantRefused(t, r.pane, code, r.stdout.String(), r.stderr.String(), 4, "is running")
	})
}

// R558: the sent line is printed when the message is sent; --json prints one
// object at the end, with outcome.
func TestSendWaitTurnOutput(t *testing.T) {
	t.Run("the sent line comes first", func(t *testing.T) {
		r := newTurnRig(t, "claude", "idle", sendEmpty)
		during := ""
		r.script(step{"idle", func() { during = r.stdout.String(); r.hook("idle", "stop") }})
		r.ends(r.send("--timeout", "30s"), 0, "")
		if during != "one: sent\n" {
			t.Errorf("stdout during the wait %q", during)
		}
	})
	for outcome, code := range map[string]int{"idle": 0, "waiting": 6, "error": 7, "stopped": 7, "timeout": 5} {
		t.Run("json "+outcome, func(t *testing.T) {
			r := newTurnRig(t, "claude", "idle", sendEmpty)
			during := "unset"
			r.script(step{"idle", func() {
				during = r.stdout.String()
				switch outcome {
				case "idle":
					r.hook("idle", "stop")
				case "waiting":
					r.hook("waiting", "permission_request")
				case "error":
					r.hook("error", "stop_failure")
				case "stopped":
					r.hook("stopped", "session_end")
				}
			}})
			timeout := "30s"
			if outcome == "timeout" {
				timeout = "3500ms"
			}
			got := r.send("--json", "--timeout", timeout)
			var view map[string]any
			if err := json.Unmarshal(r.stdout.Bytes(), &view); err != nil {
				t.Fatalf("stdout %q is not one JSON object: %v", r.stdout.String(), err)
			}
			want := map[string]any{"session": "one", "id": "id-one", "status": "idle", "bytes": float64(15), "outcome": outcome}
			if got != code || len(view) != len(want) || during != "" {
				t.Errorf("exit %d stderr %q view %v, stdout during the wait %q", got, r.stderr.String(), view, during)
			}
			for key, value := range want {
				if view[key] != value {
					t.Errorf("%s = %v, want %v", key, view[key], value)
				}
			}
		})
	}
}

// R558: a shell has no turns.
func TestSendWaitTurnRefusesAShell(t *testing.T) {
	env, pane := sendSession(t, "shell", "running", "$ ")
	for _, options := range [][]string{{"--wait-turn"}, {"--wait-turn", "--wait", "--ignore-input"}} {
		code, stdout, stderr := sendOne(t, env, options...)
		wantRefused(t, pane, code, stdout, stderr, 4, "no turns")
	}
}
