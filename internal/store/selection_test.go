package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
)

// R541: the saved selection round-trips, the last writer wins, and a value that
// cannot be read reads as none.
func TestSavedSelection(t *testing.T) {
	ctx := context.Background()
	home := filepath.Join(t.TempDir(), "deck")
	st, err := OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	want := func(expected *SavedSelection, when string) {
		t.Helper()
		got, err := st.GetSavedSelection(ctx)
		if err != nil || !reflect.DeepEqual(got, expected) {
			t.Fatalf("%s: selection = %+v, %v, want %+v", when, got, err, expected)
		}
	}
	want(nil, "with nothing stored")
	for _, sel := range []SavedSelection{
		{SessionID: "b", GroupID: 3, Rows: []string{"a", "b"}},
		{GroupID: 0},
	} {
		if err := st.SetSavedSelection(ctx, sel); err != nil {
			t.Fatal(err)
		}
		want(&sel, "after a write")
	}
	for _, value := range []string{"not json", "{}", `{"session":"a","group":1,"rows":["b"]}`} {
		if err := st.setUIState(ctx, selectionUIStateKey, value); err != nil {
			t.Fatal(err)
		}
		want(nil, value)
	}
}
