package ticket

import (
	"testing"
)

// HasLabel matches a label exactly, case included; IsLater is the case-insensitive test
// for the "not now" labels.
func TestHasLabelIsExact(t *testing.T) {
	x := tk("a", Open, 2)
	x.Labels = []string{"Later", "ui"}
	if !x.HasLabel("ui") || !x.HasLabel("Later") || x.HasLabel("later") || x.HasLabel("u") {
		t.Fatalf("HasLabel on %v", x.Labels)
	}
	if tk("b", Open, 2).HasLabel("") {
		t.Fatal("a ticket without labels has none")
	}
}

// Every put-off label, in any case, and any label ending in -later puts a ticket off;
// labels that only contain the words do not.
func TestIsLaterLabels(t *testing.T) {
	for _, l := range []string{"deferred", "optional", "later", "someday", "icebox", "parked", "wontfix", "search-later", "SOMEDAY", "Perf-Later"} {
		x := tk("a", Open, 2)
		x.Labels = []string{"ui", l}
		if !IsLater(x) {
			t.Errorf("%q does not put a ticket off", l)
		}
	}
	for _, l := range []string{"latest", "later-m1", "optionality", "deferred2", ""} {
		x := tk("a", Open, 2)
		x.Labels = []string{l}
		if IsLater(x) {
			t.Errorf("%q puts a ticket off", l)
		}
	}
}

// waitsOnLater is the fix to take up put-off work that p waits on.
func waitsOnLater(t *testing.T, ts []*Ticket) Issue {
	t.Helper()
	a := Analyze(ts, nil, 0, t0)
	for _, is := range a.Issues {
		if is.Kind == IssueWaitsOnLater {
			return is
		}
	}
	t.Fatalf("no %s issue: %v", IssueWaitsOnLater, a.Warnings)
	return Issue{}
}

// Wanted work that waits on put-off work gets a fix that undefers where the label is: on the
// dependency itself, on the epic above it, or on an epic further up past an unlabelled one.
func TestTakeUpUndefersWhereTheLabelIs(t *testing.T) {
	withLabel := func(x *Ticket, parent string, labels ...string) *Ticket {
		x.Parent, x.Labels = parent, labels
		return x
	}
	cases := []struct {
		name string
		ts   []*Ticket
		at   string
	}{
		{"on the dependency", []*Ticket{tk("p", Open, 1, "d"), withLabel(tk("d", Open, 3), "", "icebox")}, "d"},
		{"on its epic", []*Ticket{tk("p", Open, 1, "d"), withLabel(tk("d", Open, 3), "ep"), withLabel(tk("ep", Open, 3), "", "x-later")}, "ep"},
		{"on an epic further up", []*Ticket{tk("p", Open, 1, "d"), withLabel(tk("d", Open, 3), "mid"),
			withLabel(tk("mid", Open, 3), "top", "ui"), withLabel(tk("top", Open, 3), "", "someday")}, "top"},
		{"the nearest of two", []*Ticket{tk("p", Open, 1, "d"), withLabel(tk("d", Open, 3), "mid"),
			withLabel(tk("mid", Open, 3), "top", "parked"), withLabel(tk("top", Open, 3), "", "someday")}, "mid"},
	}
	for _, c := range cases {
		is := waitsOnLater(t, c.ts)
		want := "gtix.dev undefer " + c.at + ` -r "<why it is wanted now>"`
		if len(is.Fixes) != 2 || is.Fixes[0] != want || is.Fixes[1] != "gtix.dev dep rm p d" {
			t.Errorf("%s: fixes %q, want %q first", c.name, is.Fixes, want)
		}
		if len(is.Tickets) != 2 || is.Tickets[0] != "p" || is.Tickets[1] != "d" {
			t.Errorf("%s: tickets %v", c.name, is.Tickets)
		}
	}
}

// Ready lists put-off work after the wanted work, whether the label is on the ticket or on
// an epic above it, whatever the priority.
func TestReadyPutsDeferredWorkLast(t *testing.T) {
	ep := tk("ep", Open, 0)
	ep.Type, ep.Labels = "epic", []string{"wontfix"}
	under := tk("under", Open, 0)
	under.Parent = "ep"
	own := tk("own", Open, 0)
	own.Labels = []string{"deferred"}
	ts := []*Ticket{ep, under, own, tk("want3", Open, 3), tk("want4", Open, 4)}
	a := Analyze(ts, nil, 0, t0)
	got := ids(a.Ready)
	if len(a.Ready) < 4 || ids(a.Ready[:2]) != "want3,want4" {
		t.Fatalf("ready = %s: wanted work first", got)
	}
	for _, id := range []string{"under", "own"} {
		if !a.Later[id] || a.Wanted(a.ByID[id]) {
			t.Errorf("%s is not put off", id)
		}
	}
}
