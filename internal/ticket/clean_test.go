package ticket

import (
	"strings"
	"testing"
	"time"
)

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"plain":                "plain",
		"a\x1b[31mred":         "a[31mred",
		"title\x1b]0;x\x07":    "title]0;x",
		"c1 \u009b31m":         "c1 31m",
		"tab\tand\nnewline":    "tab and newline",
		"über ✓ unicode stays": "über ✓ unicode stays",
	} {
		if got := Clean(in, false); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
	if got := Clean("keeps\nlines\tand tabs\x1b", true); got != "keeps\nlines\tand tabs" {
		t.Errorf("multiline: %q", got)
	}
}

func TestPercentilesUseTheNearestRank(t *testing.T) {
	s := Summarize([]time.Duration{time.Hour, 100 * time.Hour})
	if s.P50 != time.Hour || s.P95 != 100*time.Hour {
		t.Fatalf("p50 %v p95 %v", s.P50, s.P95)
	}
	if one := Summarize([]time.Duration{time.Minute}); one.P50 != time.Minute || one.P95 != time.Minute {
		t.Fatalf("one value: %+v", one)
	}
}

// An open ticket under a closed epic was left behind: it comes last, and its epic is warned about.
func TestTicketsUnderAClosedEpicAreNotReady(t *testing.T) {
	now := time.Now()
	mk := func(id, parent string, st Status, typ string) *Ticket {
		return &Ticket{ID: id, Parent: parent, Status: st, Type: typ, Priority: 1, Created: now}
	}
	ts := []*Ticket{
		mk("old", "", Closed, "epic"),
		mk("mid", "old", Open, "epic"),
		mk("left", "mid", Open, "task"), // closed epic two levels up
		mk("live", "", Open, "epic"),
		mk("pick", "live", Open, "task"),
	}
	a := Analyze(ts, nil, 0, now)
	if n := a.Next(); n == nil || n.ID != "pick" || len(a.Ready) != 2 || a.Ready[1].ID != "left" {
		t.Fatalf("the stray must stay ready but come last: %v", a.Ready)
	}
	if len(a.Strays) != 2 || !strings.Contains(strings.Join(a.Warnings, "\n"), "old (epic) is closed with 1 unfinished ticket(s) directly under it (1 more below those)") {
		t.Fatalf("strays %v warnings %v", a.Strays, a.Warnings)
	}
}
