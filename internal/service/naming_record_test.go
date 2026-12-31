package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/agent"
)

func agentName(name string) string {
	return strings.Replace(strings.Replace(custom(name), "custom-title", "agent-name", 1), "customTitle", "agentName", 1)
}

// echo appends Claude's record of one rename and lets a pass read it.
func (r nameRig) echo(name string) {
	r.t.Helper()
	r.write(custom(name), agentName(name))
	r.pass()
}

func (r nameRig) wantSent(sent ...string) {
	r.t.Helper()
	if got := r.get().SentNames; !slices.Equal(got, sent) {
		r.t.Fatalf("sent names = %q, want %q", got, sent)
	}
}

// onTitle is a user row whose transcript already reads title.
func onTitle(t *testing.T, title string) nameRig {
	t.Helper()
	r := newNameRig(t)
	r.row("swift-otter", "user")
	r.echo(title)
	return r
}

// R536: reading again the title record from before a send uses up nothing, so
// the latest deck name stays however late the echoes arrive: two quick renames
// with either of them the present title, in both echo orders, and three renames
// that go through it.
func TestNamingRereadOfThePreSendTitleUsesUpNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		start         string
		renames, echo []string
	}{
		"two, in order":                     {"x", []string{"x", "z"}, []string{"x", "z"}},
		"two, reversed":                     {"x", []string{"x", "z"}, []string{"z", "x"}},
		"two back to the title, in order":   {"x", []string{"y", "x"}, []string{"y", "x"}},
		"two back to the title, reversed":   {"x", []string{"y", "x"}, []string{"x", "y"}},
		"two other names, in order":         {"x", []string{"one", "two"}, []string{"one", "two"}},
		"two other names, reversed":         {"x", []string{"one", "two"}, []string{"two", "one"}},
		"three through the title":           {"x", []string{"y", "x", "z"}, []string{"y", "x", "z"}},
		"three, the title sent first":       {"x", []string{"x", "y", "z"}, []string{"x", "y", "z"}},
		"three, delivered as a latest last": {"x", []string{"y", "x", "z"}, []string{"z", "y", "x"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := onTitle(t, tc.start)
			for _, rename := range tc.renames {
				r.deckRename(rename)
			}
			latest := tc.renames[len(tc.renames)-1]
			r.pass()
			r.write(userTurn)
			r.pass()
			r.wantSent(tc.renames...)
			for _, echo := range tc.echo {
				r.echo(echo)
				r.pass()
				if got := r.get().Name; got != latest {
					t.Fatalf("after echo %q the name is %q, want %q", echo, got, latest)
				}
			}
			r.wantSent()
			if n := r.events("renamed", "harness:claude"); n != 0 {
				t.Fatalf("harness renames = %d", n)
			}
		})
	}
}

// R536: a fresh record of a sent name uses up one send, also when its text is
// the baseline's, and reading that record again uses up no other.
func TestNamingFreshRecordOfTheSameTextUsesUpOneSend(t *testing.T) {
	r := onTitle(t, "x")
	for _, name := range []string{"x", "y", "x"} {
		r.deckRename(name)
	}
	r.write(custom("x"))
	r.pass()
	r.wantSent("y", "x")
	r.pass()
	r.pass()
	r.wantSent("y", "x")
	r.write(custom("x"))
	r.pass()
	r.wantSent("y")
}

// R536: Claude writes a custom-title and its agent-name for one rename; a pass
// that reads between the two uses up one send, not two.
func TestNamingReadBetweenTheTwoRecordsOfARenameUsesUpOneSend(t *testing.T) {
	r := onTitle(t, "start")
	for _, name := range []string{"x", "y", "x"} {
		r.deckRename(name)
	}
	r.write(custom("x"))
	r.pass()
	r.wantSent("y", "x")
	r.write(agentName("x"))
	r.pass()
	r.wantSent("y", "x")
}

// R536 and R537: a rename in Claude away from a consumed echo and back shows
// both, and an ai-title written later displaces neither.
func TestNamingAwayAndBackAfterTheEchoShowsBoth(t *testing.T) {
	r := onTitle(t, "start")
	r.deckRename("start")
	r.deckRename("from deck")
	r.pass()
	r.echo("start")
	r.echo("from deck")
	r.want("from deck", "user", "from deck", true)
	for _, name := range []string{"elsewhere", "from deck", "start"} {
		r.echo(name)
		r.want(name, "user", name, true)
		r.write(aiTitle("generated after " + name))
		r.pass()
		r.want(name, "user", name, true)
	}
}

// R536: a hook's title says nothing about when Claude wrote it. It does not
// stand in for the transcript's record, so a hook that still carries the title
// from before the sends uses up nothing and renames nothing.
func TestNamingLateHookTitleIsNoNewRecord(t *testing.T) {
	ctx := context.Background()
	r := onTitle(t, "x")
	for _, name := range []string{"y", "x", "z"} {
		r.deckRename(name)
	}
	hook := func(title string) {
		t.Helper()
		if _, err := r.svc.AdoptNameWith(ctx, "row-a", NameHint{SessionTitle: title}); err != nil {
			t.Fatal(err)
		}
	}
	hook("x")
	r.wantSent("y", "x", "z")
	r.echo("y")
	// Once the echoes move on, a hook as old as the first read changes nothing.
	hook("x")
	r.want("z", "user", "y", true)
	r.echo("x")
	r.echo("z")
	hook("x")
	r.want("z", "user", "z", true)
	r.wantSent()
}

// R536: with no title record to read, a hook's title is all there is. A sent
// name is an echo there but stays sent until a record of it is read.
func TestNamingHookTitleWithoutARecordUsesUpNothing(t *testing.T) {
	ctx := context.Background()
	r := newNameRig(t)
	r.row("swift-otter", "user")
	r.write(userTurn)
	r.pass()
	r.deckRename("from deck")
	if _, err := r.svc.AdoptNameWith(ctx, "row-a", NameHint{SessionTitle: "from deck"}); err != nil {
		t.Fatal(err)
	}
	r.want("from deck", "user", "from deck", true)
	r.wantSent("from deck")
	r.echo("from deck")
	r.wantSent()
}

// R536: after a deck rename whose read failed, the record read before it is
// still an old one: it sets the baseline and uses up no send of its text.
func TestNamingRereadAfterAFailedReadUsesUpNothing(t *testing.T) {
	r := onTitle(t, "x")
	root := r.home + "/.claude"
	if err := os.Rename(root, root+".away"); err != nil {
		t.Fatal(err)
	}
	r.deckRename("x")
	r.deckRename("z")
	if err := os.Rename(root+".away", root); err != nil {
		t.Fatal(err)
	}
	r.pass()
	r.want("z", "user", "x", true)
	r.wantSent("x", "z")
	r.echo("x")
	r.echo("z")
	r.want("z", "user", "z", true)
	r.wantSent()
}

// A transcript removed and written anew is new records, though it is shorter.
func TestNamingANewTranscriptFileHasNewRecords(t *testing.T) {
	r := newNameRig(t)
	r.row("swift-otter", "user")
	r.write(userTurn, userTurn, userTurn)
	r.echo("before")
	r.deckRename("before")
	r.pass()
	r.wantSent("before")
	if err := os.RemoveAll(r.home + "/.claude"); err != nil {
		t.Fatal(err)
	}
	r.echo("in the new file")
	r.want("in the new file", "user", "in the new file", true)
}

// The record that was read survives a change of the sent names, and goes with
// the conversation.
func TestNamingReadRecordFollowsTheConversation(t *testing.T) {
	ctx := context.Background()
	r := onTitle(t, "x")
	column := func() string {
		t.Helper()
		var raw string
		if err := r.db.DB().QueryRow(`SELECT sent_names FROM sessions WHERE id = 'row-a'`).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if err := r.db.AddSentName(ctx, "row-a", "y"); err != nil {
		t.Fatal(err)
	}
	if err := r.db.RemoveSentName(ctx, "row-a", "y"); err != nil {
		t.Fatal(err)
	}
	if got := column(); !strings.Contains(got, `"read":[`) {
		t.Fatalf("sent_names = %s, want the record read", got)
	}
	if err := r.db.SetConversationID(ctx, "row-a", "conv-2", "hook", 5); err != nil {
		t.Fatal(err)
	}
	if got := column(); got != "[]" {
		t.Fatalf("sent_names = %s after a new conversation", got)
	}
}

// R536: the read window can start between the two records of a rename read
// before. The agent-name left in it is no new record.
func TestNamingAgentNameAtTheCutOfTheWindowIsNoNewRecord(t *testing.T) {
	const window = 512*1024 - 512
	r := newNameRig(t)
	r.row("swift-otter", "user")
	r.write(userTurn)
	r.echo("x")
	r.deckRename("x")
	// The window starts at the newline before x's agent-name, the last byte of
	// its custom-title line.
	start := len(userTurn+"\n"+custom("x")+"\n") - 1
	size := len(userTurn + "\n" + custom("x") + "\n" + agentName("x") + "\n")
	empty := `{"type":"user","pad":""}`
	r.write(strings.Replace(empty, `""`, `"`+strings.Repeat("p", start+window-size-len(empty)-1)+`"`, 1))
	r.pass()
	r.wantSent("x")
}

// cutBefore pads the transcript, whose last record is record, so that record is
// the first whole line of what a read of Claude's title sees.
func (r nameRig) cutBefore(record string) {
	r.t.Helper()
	const window = 512*1024 - 512
	empty := `{"type":"user","pad":""}`
	// The window starts one byte earlier, at the newline that ends the line before.
	pad := window - 1 - len(record+"\n") - len(empty+"\n")
	r.write(strings.Replace(empty, `""`, `"`+strings.Repeat("p", pad)+`"`, 1))
}

// R536: an agent-name of its own that opens the read window is a fresh record
// also when its text is the baseline's: it uses up one send, once.
func TestNamingFreshAgentNameAtTheCutOfTheWindowUsesUpOneSend(t *testing.T) {
	for name, before := range map[string][]string{
		"after a turn":                     {userTurn},
		"after the rename's own pair":      {},
		"after a custom-title never read":  {custom("another")},
		"after an unread one of its title": {userTurn, custom("x")},
	} {
		t.Run(name, func(t *testing.T) {
			r := newNameRig(t)
			r.row("swift-otter", "user")
			r.write(userTurn)
			r.echo("x")
			for _, name := range []string{"x", "y", "x"} {
				r.deckRename(name)
			}
			r.write(append(before, agentName("x"))...)
			r.cutBefore(agentName("x"))
			r.pass()
			r.want("x", "user", "x", true)
			r.wantSent("y", "x")
			r.pass()
			r.wantSent("y", "x")
			// Out of the window and gone from the read, it still is an old one.
			r.write(agentName("x"))
			r.pass()
			r.wantSent("y")
		})
	}
}

// R536: a person's rename that is only an agent-name shows, at the cut of the
// window too, also right after a custom-title of another title.
func TestNamingAgentNameOfAPersonAtTheCutOfTheWindowRenames(t *testing.T) {
	r := newNameRig(t)
	r.row("swift-otter", "user")
	r.write(userTurn, custom("x"))
	r.pass()
	r.write(agentName("typed in claude"))
	r.cutBefore(agentName("typed in claude"))
	r.pass()
	r.want("typed in claude", "user", "typed in claude", true)
}

// R536: a pass can read the custom-title of a rename and the next one only its
// agent-name, the first line of a window that has moved on.
func TestNamingSecondHalfOfAReadRenameAtTheCutUsesUpNothing(t *testing.T) {
	r := onTitle(t, "start")
	for _, name := range []string{"x", "y", "x"} {
		r.deckRename(name)
	}
	r.write(userTurn, custom("x"))
	r.pass()
	r.wantSent("y", "x")
	r.write(agentName("x"))
	r.cutBefore(agentName("x"))
	r.pass()
	r.wantSent("y", "x")
}

// R536: the title from before a send stays an old one however many other
// transcripts the hooks named since, and so does each of theirs.
func TestNamingRereadAfterManyOtherTranscriptsUsesUpNothing(t *testing.T) {
	ctx := context.Background()
	r := onTitle(t, "x")
	dir := filepath.Join(r.home, ".claude", "projects", "elsewhere")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var paths []string
	for i := range 40 {
		path := filepath.Join(dir, fmt.Sprintf("other-%d.jsonl", i))
		if err := os.WriteFile(path, []byte(userTurn+"\n"+custom(fmt.Sprintf("other %d", i))+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	read := func() {
		t.Helper()
		for _, path := range paths {
			if _, err := r.svc.AdoptNameWith(ctx, "row-a", NameHint{TranscriptPath: path}); err != nil {
				t.Fatal(err)
			}
		}
	}
	read()
	r.want("other 39", "user", "other 39", true)
	for _, name := range []string{"x", "other 0", "z"} {
		r.deckRename(name)
	}
	r.pass()
	read()
	r.pass()
	r.wantSent("x", "other 0", "z")
	r.echo("x")
	r.want("z", "user", "x", true)
	r.wantSent("other 0", "z")
}

// append adds raw text to the row's present transcript, no line end after it.
func (r nameRig) append(text string) {
	r.t.Helper()
	r.write()
	row := r.get()
	path := filepath.Join(r.home, ".claude", "projects", agent.ClaudeProjectDir(row.CWD), row.ConversationID+".jsonl")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString(text); err != nil {
		r.t.Fatal(err)
	}
}

// R536: a title record read before its line was ended is the same record
// after, whatever ends the line, however much of the ending each pass sees and
// wherever in the file the record is. The deck name stays when the echoes come.
func TestNamingRecordReadBeforeItsLineEndIsTheSameRecord(t *testing.T) {
	for at, before := range map[string]string{
		"the first line": "", "a later line": userTurn + "\n", "after a CRLF line": userTurn + "\r\n",
	} {
		for name, ending := range map[string][]string{
			"LF": {"\n"}, "CRLF": {"\r\n"}, "CR, then LF": {"\r", "\n"}, "blanks, then CRLF": {" ", "\t ", "\r\n"},
			"LF, then a blank line": {"\n", "\r\n"},
		} {
			for order, echoes := range map[string][]string{
				"in order": {"orchid", "last deck name"}, "reversed": {"last deck name", "orchid"},
			} {
				t.Run(at+"/"+name+"/"+order, func(t *testing.T) {
					r := newNameRig(t)
					r.row("swift-otter", "user")
					r.append(before + custom("orchid"))
					r.pass()
					r.deckRename("orchid")
					r.deckRename("last deck name")
					for _, part := range ending {
						r.append(part)
						r.pass()
						r.wantSent("orchid", "last deck name")
					}
					for i, echo := range echoes {
						r.append(custom(echo) + "\r\n" + agentName(echo) + "\r\n")
						r.pass()
						r.pass()
						r.want("last deck name", "user", echo, true)
						r.wantSent(echoes[i+1:]...)
					}
					// A rename in Claude away and back after that still shows.
					for _, name := range []string{"elsewhere", "last deck name", "orchid"} {
						r.append(custom(name))
						r.pass()
						r.want(name, "user", name, true)
						r.append("\r\n")
					}
				})
			}
		}
	}
}

// R536: the agent-name of a rename whose custom-title was read with its line
// open belongs to it, in the read window and at its cut.
func TestNamingAgentNameAfterATitleReadBeforeItsLineEnd(t *testing.T) {
	for name, tc := range map[string]struct {
		ending string
		cut    bool
	}{
		"LF": {"\n", false}, "CRLF": {"\r\n", false}, "a blank line": {"\n\r\n", false},
		"LF at the cut": {"\n", true}, "CRLF at the cut": {"\r\n", true}, "a blank line at the cut": {"\n\r\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			r := onTitle(t, "start")
			for _, name := range []string{"x", "y", "x"} {
				r.deckRename(name)
			}
			r.append(userTurn + "\n" + custom("x"))
			r.pass()
			r.wantSent("y", "x")
			r.append(tc.ending + agentName("x") + "\n")
			if tc.cut {
				r.cutBefore(agentName("x"))
			}
			r.pass()
			r.wantSent("y", "x")
			r.echo("x")
			r.wantSent("y")
		})
	}
}

// R536: the title of the hook that brings a launch's first conversation id is
// no title record. It uses up no sent name, so the echo that comes later, even
// after a newer one, renames nothing.
func TestNamingTitleOfTheFirstConversationHookUsesUpNothing(t *testing.T) {
	ctx := context.Background()
	r := newNameRig(t)
	r.row("swift-otter", "user")
	if _, err := r.db.DB().Exec(`UPDATE sessions SET conversation_id = NULL WHERE id = 'row-a'`); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"one", "two"} {
		if err := r.db.AddSentName(ctx, "row-a", name); err != nil {
			t.Fatal(err)
		}
	}
	if named, err := r.svc.FollowConversationNamed(ctx, "row-a", "conv-1", NameHint{SessionTitle: "one"}); err != nil || !named {
		t.Fatalf("FollowConversationNamed = %v, %v", named, err)
	}
	r.want("swift-otter", "user", "one", true)
	r.wantSent("one", "two")
	r.echo("two")
	r.echo("one")
	r.want("swift-otter", "user", "one", true)
	r.wantSent()
}

// R536: a title from before a send that is only an agent-name is read once too,
// and echoes that are only agent-names keep the latest deck name in both orders.
func TestNamingRereadOfAnAgentNameOnlyTitleUsesUpNothing(t *testing.T) {
	for order, echoes := range map[string][]string{"in order": {"x", "z"}, "reversed": {"z", "x"}} {
		t.Run(order, func(t *testing.T) {
			r := newNameRig(t)
			r.row("swift-otter", "user")
			r.write(userTurn, agentName("x"))
			r.pass()
			r.deckRename("x")
			r.deckRename("z")
			r.pass()
			r.write(userTurn)
			r.pass()
			r.wantSent("x", "z")
			for i, echo := range echoes {
				r.write(agentName(echo))
				r.pass()
				r.pass()
				r.want("z", "user", echo, true)
				r.wantSent(echoes[i+1:]...)
			}
		})
	}
}

// R536 and R537: the title from before a send stays an old one while turns and
// generated titles move the read window over it, its place in the window
// different on every pass.
func TestNamingRereadWhileTheWindowMovesUsesUpNothing(t *testing.T) {
	r := newNameRig(t)
	r.row("swift-otter", "user")
	turn := func(size int) string { return `{"type":"user","pad":"` + strings.Repeat("p", size) + `"}` }
	r.write(turn(600 * 1024))
	r.echo("x")
	r.deckRename("x")
	r.deckRename("z")
	for i := range 4 {
		r.write(turn(100*1024), aiTitle(fmt.Sprintf("generated %d", i)))
		r.pass()
		r.want("z", "user", "x", true)
		r.wantSent("x", "z")
	}
	r.echo("z")
	r.echo("x")
	r.want("z", "user", "x", true)
	r.wantSent()
}
