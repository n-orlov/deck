package service

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
)

// R488: the argv of a qwen row's relaunch. Qwen saves a conversation with its
// first prompt, so the relaunch starts the same id again until the transcript
// exists, resumes after, and resumes whenever the transcript's location cannot
// be worked out. A row locked to its conversation follows the same rule.
func TestQwenRelaunchArgv(t *testing.T) {
	cases := []struct {
		name       string
		saved      bool
		locked     bool
		env        map[string]string
		sessionArg string
	}{
		{name: "before the first prompt", sessionArg: "--session-id"},
		{name: "after the first prompt", saved: true, sessionArg: "--resume"},
		{name: "location unknown", env: map[string]string{"QWEN_HOME": "relative/dir"}, sessionArg: "--resume"},
		{name: "locked before the first prompt", locked: true, sessionArg: "--session-id"},
		{name: "locked after the first prompt", locked: true, saved: true, sessionArg: "--resume"},
		{name: "locked, location unknown", locked: true, env: map[string]string{"QWEN_HOME": "relative/dir"}, sessionArg: "--resume"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := isolateAgentHome(t)
			t.Setenv("QWEN_HOME", "")
			t.Setenv("QWEN_RUNTIME_DIR", "")
			session := store.Session{
				Name: "qwen", CWD: "/work/qwen", Agent: "qwen", ConversationID: freshRelaunchConversationID,
				PermissionProfile: "edits", ResumeState: "auto", Env: tc.env,
			}
			if tc.locked {
				session.ResumeState, session.ResumePin = "pinned", session.ConversationID
			}
			if tc.saved {
				recordQwenTranscript(t, filepath.Join(home, ".qwen"), "-work-qwen", session.ConversationID)
			}
			adapter := agent.NewQwen()
			argv, err := Service{}.resumeArgv(session, adapter, adapter.Capabilities(), agent.LaunchInput{
				CWD: session.CWD, ConversationID: session.ConversationID, Profile: session.PermissionProfile,
			}, Service{}.relaunchFresh(session, adapter, session.ConversationID))
			if err != nil {
				t.Fatalf("resumeArgv: %v", err)
			}
			want := []string{"qwen", tc.sessionArg, session.ConversationID, "--approval-mode", "auto-edit"}
			if tc.sessionArg == "--resume" {
				// R518: a resume carries the flag and its id as one element.
				want = []string{"qwen", "--resume=" + session.ConversationID, "--approval-mode", "auto-edit"}
			}
			if !reflect.DeepEqual(argv, want) {
				t.Fatalf("argv = %q, want %q", argv, want)
			}
		})
	}
}

// The transcript of a session whose environment moves Qwen's root is looked
// for there, whichever layer sets it.
func TestQwenRelaunchFindsTheTranscriptUnderTheSessionsRoot(t *testing.T) {
	isolateAgentHome(t)
	t.Setenv("QWEN_HOME", "")
	t.Setenv("QWEN_RUNTIME_DIR", "")
	root := t.TempDir()
	recordQwenTranscript(t, root, "-work-qwen", freshRelaunchConversationID)
	session := store.Session{CWD: "/work/qwen", Agent: "qwen"}
	sessionEnv := session
	sessionEnv.Env = map[string]string{"QWEN_HOME": root}
	for name, tc := range map[string]struct {
		svc     Service
		session store.Session
		fresh   bool
	}{
		"session env": {Service{}, sessionEnv, false},
		"config env":  {Service{ConfigEnv: map[string]string{"QWEN_RUNTIME_DIR": root}}, session, false},
		"no override": {Service{}, session, true},
	} {
		if got := tc.svc.relaunchFresh(tc.session, agent.NewQwen(), freshRelaunchConversationID); got != tc.fresh {
			t.Errorf("%s: relaunchFresh = %v, want %v", name, got, tc.fresh)
		}
	}
}

// Claude declares no locked-row fresh relaunch: a locked claude row is resumed
// even though nothing was ever recorded.
func TestLockedClaudeRowIsStillResumed(t *testing.T) {
	isolateAgentHome(t)
	session := claudeRelaunchSession(t.TempDir())
	session.ResumeState, session.ResumePin = "pinned", session.ConversationID
	if (Service{}).relaunchFresh(session, agent.NewClaude(), session.ConversationID) {
		t.Fatal("relaunchFresh = true for a locked claude row")
	}
}

func recordQwenTranscript(t *testing.T, root, slug, conversationID string) {
	t.Helper()
	dir := filepath.Join(root, "projects", slug, "chats")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, conversationID+".jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}
