package features

import (
	"strings"
	"testing"
	"time"
)

func TestWaitForGeometryWaitsForTmuxToReportTheRequestedSize(t *testing.T) {
	reads := []string{"61x27", "61x27", "100x27"}
	n := 0
	err := waitForGeometry(5*time.Second, "100x27", func() (string, error) {
		g := reads[min(n, len(reads)-1)]
		n++
		return g, nil
	})
	if err != nil {
		t.Fatalf("want success once tmux reports 100x27, got %v", err)
	}
	if n != len(reads) {
		t.Fatalf("returned after %d reads, want it to wait for the third (the one reporting 100x27)", n)
	}
}

func TestWaitForGeometryFailsWhenTheWindowNeverReachesTheRequestedSize(t *testing.T) {
	err := waitForGeometry(300*time.Millisecond, "100x27", func() (string, error) { return "61x27", nil })
	if err == nil || !strings.Contains(err.Error(), "is 61x27, want 100x27") {
		t.Fatalf("want a failure naming 61x27 and 100x27, got %v", err)
	}
}

func TestNewestSessionFittedIsSetByTheHighestSessionID(t *testing.T) {
	cases := []struct {
		name, listing string
		wantErr       bool
	}{
		{"newest fitted, older not", "$0 80x24\n$1 61x27\n", false},
		{"newest still at creation size", "$0 61x27\n$1 80x24\n", true},
		{"ids compare numerically", "$9 61x27\n$10 80x24\n", true},
		{"no session", "\n", true},
	}
	for _, tc := range cases {
		if err := newestSessionFitted(tc.listing); (err != nil) != tc.wantErr {
			t.Errorf("%s: got %v, want error=%v", tc.name, err, tc.wantErr)
		}
	}
}

func TestStartsEarlyInBucketAllowsOnlyTheHeadOfTheBucket(t *testing.T) {
	cases := []struct {
		name          string
		unixMS        int64
		bucketSeconds int
		want          bool
	}{
		{"first millisecond of a 2s bucket", 1796820334000, 2, true},
		{"last millisecond of the headroom", 1796820334499, 2, true},
		{"first millisecond past the headroom", 1796820334500, 2, false},
		{"the odd second ending a 2s bucket", 1796820335999, 2, false},
		{"first millisecond of the next 2s bucket", 1796820336000, 2, true},
		{"1s bucket head", 1796820333200, 1, true},
		{"1s bucket tail", 1796820333800, 1, false},
		{"5s bucket middle", 1796820337000, 5, false},
	}
	for _, c := range cases {
		if got := startsEarlyInBucket(time.UnixMilli(c.unixMS), c.bucketSeconds); got != c.want {
			t.Errorf("%s: startsEarlyInBucket(%d ms, %ds) = %v, want %v", c.name, c.unixMS, c.bucketSeconds, got, c.want)
		}
	}
}
