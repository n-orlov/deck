package store

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
)

func namingStore(t *testing.T, conversationID string) (*Store, Session) {
	t.Helper()
	home := t.TempDir()
	st, err := OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	session, err := st.CreateSession(context.Background(), CreateSessionInput{
		ID: "s1", Name: "one", CWD: "/w", Agent: "claude", CapturedPath: "/bin", StatusAt: 1, CreatedAt: 1,
		ConversationID: conversationID, NameSource: "derived",
	})
	if err != nil {
		t.Fatal(err)
	}
	return st, session
}

func namingRead(t *testing.T, st *Store) Session {
	t.Helper()
	session, err := st.GetSession(context.Background(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func chosen(name string) NameObservation {
	return NameObservation{Observed: true, Chosen: name, RowName: "one", Name: name, Source: "harness:claude"}
}

// An observation commits only while the conversation id, the launch
// generation, the rename revision and the baseline are those it was read
// against.
func TestCommitNameObservationIsGuarded(t *testing.T) {
	ctx := context.Background()
	for name, move := range map[string]string{
		"conversation id":   `UPDATE sessions SET conversation_id = 'other'`,
		"launch generation": `UPDATE sessions SET launch_lease_owner = 'me' || '` + launchGenerationSep + `' || 'gen-2'`,
		"rename revision":   `UPDATE sessions SET rename_revision = rename_revision + 1`,
		"baseline":          `UPDATE sessions SET name_baseline = 'x', name_baseline_read = 1`,
		"baseline read":     `UPDATE sessions SET name_baseline_read = 1`,
	} {
		t.Run(name, func(t *testing.T) {
			st, before := namingStore(t, "conv-1")
			if _, err := st.DB().Exec(move); err != nil {
				t.Fatal(err)
			}
			moved := namingRead(t, st)
			if moved.NameGuard() == before.NameGuard() {
				t.Fatalf("%s did not move the guard: %+v", name, moved.NameGuard())
			}
			outcome, err := st.CommitNameObservation(ctx, "s1", before.NameGuard(), chosen("two"), 5)
			if err != nil || !outcome.Dropped || outcome.Renamed {
				t.Fatalf("outcome = %+v, %v; want dropped", outcome, err)
			}
			if got := namingRead(t, st); got.Name != "one" || got.NameBaseline != moved.NameBaseline {
				t.Fatalf("a dropped observation wrote name=%q baseline=%q", got.Name, got.NameBaseline)
			}
			outcome, err = st.CommitNameObservation(ctx, "s1", moved.NameGuard(), chosen("two"), 6)
			if err != nil || outcome.Dropped || !outcome.Renamed {
				t.Fatalf("outcome with current values = %+v, %v", outcome, err)
			}
			if got := namingRead(t, st); got.Name != "two" || got.NameBaseline != "two" || got.RenameRevision != moved.RenameRevision+1 {
				t.Fatalf("name=%q baseline=%q revision=%d", got.Name, got.NameBaseline, got.RenameRevision)
			}
		})
	}
}

// A conversation is given its id and name in one transaction: a name that
// cannot be written takes the id back with it.
func TestSetConversationIDNamedCommitsBothOrNeither(t *testing.T) {
	ctx := context.Background()
	st, before := namingStore(t, "conv-1")
	if _, err := st.CreateSession(ctx, CreateSessionInput{ID: "s2", Name: "taken", CWD: "/w", Agent: "claude", CapturedPath: "/bin", StatusAt: 1, CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetConversationIDNamed(ctx, "s1", "conv-2", "hook", before.NameGuard(), chosen("taken"), 5); err == nil {
		t.Fatal("a name another row holds was accepted")
	}
	if got := namingRead(t, st); got.ConversationID != "conv-1" || got.Name != "one" {
		t.Fatalf("half committed: conversation=%q name=%q", got.ConversationID, got.Name)
	}
	outcome, err := st.SetConversationIDNamed(ctx, "s1", "conv-2", "hook", before.NameGuard(), chosen("two"), 6)
	if err != nil || !outcome.Renamed {
		t.Fatalf("outcome = %+v, %v", outcome, err)
	}
	if got := namingRead(t, st); got.ConversationID != "conv-2" || got.Name != "two" || got.NameBaseline != "two" {
		t.Fatalf("conversation=%q name=%q baseline=%q", got.ConversationID, got.Name, got.NameBaseline)
	}
}

// The first conversation id of a launch that had none keeps the sent names; a
// change clears them.
func TestSentNamesFollowTheConversation(t *testing.T) {
	ctx := context.Background()
	st, _ := namingStore(t, "")
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"} {
		if err := st.AddSentName(ctx, "s1", name); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"b", "c", "d", "e", "f", "g", "h", "i"}
	if got := namingRead(t, st).SentNames; !slices.Equal(got, want) {
		t.Fatalf("sent names = %q, want the last 8", got)
	}
	if err := st.SetConversationID(ctx, "s1", "conv-1", "hook", 2); err != nil {
		t.Fatal(err)
	}
	if got := namingRead(t, st).SentNames; !slices.Equal(got, want) {
		t.Fatalf("the first id cleared the sent names: %q", got)
	}
	if err := st.RemoveSentName(ctx, "s1", "i"); err != nil {
		t.Fatal(err)
	}
	if got := namingRead(t, st).SentNames; !slices.Equal(got, want[:7]) {
		t.Fatalf("after removal = %q", got)
	}
	if err := st.SetConversationID(ctx, "s1", "conv-2", "hook", 3); err != nil {
		t.Fatal(err)
	}
	if got := namingRead(t, st).SentNames; len(got) != 0 {
		t.Fatalf("a new conversation kept %q", got)
	}
}

// Only names no observation has used up count towards the 8 that are kept.
func TestSentNamesKeepEightUnseen(t *testing.T) {
	ctx := context.Background()
	st, _ := namingStore(t, "conv-1")
	add := func(names ...string) {
		t.Helper()
		for _, name := range names {
			if err := st.AddSentName(ctx, "s1", name); err != nil {
				t.Fatal(err)
			}
		}
	}
	observe := func(name string) {
		t.Helper()
		if outcome, err := st.CommitNameObservation(ctx, "s1", namingRead(t, st).NameGuard(), chosen(name), 5); err != nil || outcome.Dropped {
			t.Fatalf("observe %q: %+v, %v", name, outcome, err)
		}
	}
	observe("x")
	add("a", "x")
	observe("x")
	add("b", "c", "d", "e", "f", "g", "h")
	want := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	if got := namingRead(t, st).SentNames; !slices.Equal(got, want) {
		t.Fatalf("sent names = %q, want %q", got, want)
	}
	add("i")
	if got := namingRead(t, st).SentNames; !slices.Equal(got, append(want[1:], "i")) {
		t.Fatalf("sent names = %q, want the last 8", got)
	}
}

// A record is new only past the last one read in its file: one read late, after
// a newer one of the same text, uses up nothing.
func TestCommitNameObservationReadsARecordOnce(t *testing.T) {
	ctx := context.Background()
	st, _ := namingStore(t, "conv-1")
	for range 3 {
		if err := st.AddSentName(ctx, "s1", "x"); err != nil {
			t.Fatal(err)
		}
	}
	for _, step := range []struct {
		record NameRecord
		left   int
	}{
		{NameRecord{File: "a", Offset: 20, Sum: 1}, 2},
		{NameRecord{File: "a", Offset: 20, Sum: 1}, 2},
		{NameRecord{File: "a", Offset: 10, Sum: 1}, 2},
		{NameRecord{File: "b", Offset: 5, Sum: 1}, 1},
		{NameRecord{File: "a", Offset: 20, Sum: 1}, 1},
		{NameRecord{File: "b", Offset: 5, Sum: 2}, 0},
	} {
		obs := chosen("x")
		obs.Record = step.record
		if outcome, err := st.CommitNameObservation(ctx, "s1", namingRead(t, st).NameGuard(), obs, 5); err != nil || outcome.Dropped {
			t.Fatalf("observe %+v: %+v, %v", step.record, outcome, err)
		}
		if got := namingRead(t, st).SentNames; len(got) != step.left {
			t.Fatalf("after %+v: sent names = %q, want %d left", step.record, got, step.left)
		}
	}
}

// The second record of a rename read without its first belongs to that first
// one only when that one ended right before it, it has its title and was cut from it.
func TestCommitNameObservationKnowsTheSecondRecordOfARename(t *testing.T) {
	ctx := context.Background()
	first := NameRecord{File: "a", Offset: 20, Sum: 1, End: 49}
	for name, tc := range map[string]struct {
		record NameRecord
		left   int
	}{
		"its second record":              {NameRecord{File: "a", Offset: 50, Sum: 1, After: 49}, 1},
		"another one right after":        {NameRecord{File: "a", Offset: 50, Sum: 1, End: 79}, 0},
		"a cut one of another title":     {NameRecord{File: "a", Offset: 50, Sum: 2, After: 49}, 0},
		"a cut one further on":           {NameRecord{File: "a", Offset: 60, Sum: 1, After: 59}, 0},
		"a cut one in another file":      {NameRecord{File: "b", Offset: 50, Sum: 1, After: 49}, 0},
		"the first record once more":     {first, 1},
		"a cut one before the first's":   {NameRecord{File: "a", Offset: 10, Sum: 1, After: 9}, 1},
		"its second, more space between": {NameRecord{File: "a", Offset: 53, Sum: 1, After: 49}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			st, _ := namingStore(t, "conv-1")
			for range 2 {
				if err := st.AddSentName(ctx, "s1", "x"); err != nil {
					t.Fatal(err)
				}
			}
			for _, record := range []NameRecord{first, tc.record, tc.record} {
				obs := chosen("x")
				obs.Record = record
				if _, err := st.CommitNameObservation(ctx, "s1", namingRead(t, st).NameGuard(), obs, 5); err != nil {
					t.Fatal(err)
				}
			}
			if got := namingRead(t, st).SentNames; len(got) != tc.left {
				t.Fatalf("sent names = %q, want %d left", got, tc.left)
			}
		})
	}
}
