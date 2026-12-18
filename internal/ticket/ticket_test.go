package ticket

import (
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func tk(id string, st Status, prio int, deps ...string) *Ticket {
	return &Ticket{ID: id, Title: "t " + id, Status: st, Type: "task", Priority: prio, Deps: deps, Created: t0, Updated: t0}
}

func ids(ts []*Ticket) string {
	var s []string
	for _, t := range ts {
		s = append(s, t.ID)
	}
	return strings.Join(s, ",")
}

func TestRoundTripKeepsHeadingsAndFields(t *testing.T) {
	in := tk("rp-1", InReview, 0, "rp-2")
	in.Labels = []string{"a", "b"}
	in.Acceptance = "- one\n- two\n"
	in.Description = "## Notes\n\nnot a section\n\n---\n\n# also text"
	data, err := in.Render()
	if err != nil {
		t.Fatal(err)
	}
	out, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if out.Description != in.Description || out.Acceptance != in.Acceptance || out.Priority != 0 ||
		out.Status != InReview || ids([]*Ticket{out}) != "rp-1" || len(out.Deps) != 1 || len(out.Labels) != 2 {
		t.Fatalf("round trip changed the ticket:\n%+v\n%s", out, data)
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	for _, in := range []string{"", "no frontmatter", "---\nid: x\n", "---\ntitle: x\n---\n"} {
		if _, err := Parse([]byte(in)); err == nil {
			t.Errorf("Parse(%q) succeeded", in)
		}
	}
}

func TestReadyBlockedAndNext(t *testing.T) {
	ts := []*Ticket{
		tk("a", Open, 2),
		tk("b", Open, 1, "a"),       // blocked by a
		tk("c", Open, 2, "done"),    // dep closed: ready
		tk("done", Closed, 0),       //
		tk("d", Open, 1),            // ready, top priority
		tk("e", InProgress, 1, "a"), // in progress and blocked
		tk("f", Open, 3, "missing"), // missing dep does not block
		{ID: "ep", Status: Open, Type: "epic", Priority: 0, Created: t0},
	}
	a := Analyze(ts, nil, 0, t0)
	if got := ids(a.Ready); got != "d,a,c,f" {
		t.Errorf("ready = %s", got) // a before c: same priority, a unblocks b and e
	}
	if a.Next().ID != "d" {
		t.Errorf("next = %s", a.Next().ID)
	}
	var blocked []*Ticket
	for _, b := range a.Blocked {
		blocked = append(blocked, b.T)
	}
	if got := ids(blocked); got != "b,e" {
		t.Errorf("blocked = %s", got)
	}
	if a.Unblocks["a"] != 2 {
		t.Errorf("unblocks[a] = %d", a.Unblocks["a"])
	}
	if len(a.Warnings) != 1 || !strings.Contains(a.Warnings[0], "missing") {
		t.Errorf("warnings = %v", a.Warnings)
	}
}

func TestCriticalPathIsLongestUnresolvedChain(t *testing.T) {
	ts := []*Ticket{
		tk("a", Open, 2),
		tk("b", Open, 2, "a"),
		tk("c", Open, 2, "b", "x"),
		tk("x", Open, 2),
		tk("old", Closed, 2),
		tk("y", Open, 0, "old"), // closed deps do not count
	}
	a := Analyze(ts, nil, 0, t0)
	if got := ids(a.Critical); got != "a,b,c" {
		t.Errorf("critical = %s", got)
	}
	if got := ids(Analyze([]*Ticket{tk("solo", Open, 0)}, nil, 0, t0).Critical); got != "" {
		t.Errorf("single ticket must not form a path, got %s", got)
	}
}

func TestCycleIsWarnedNotFatal(t *testing.T) {
	a := Analyze([]*Ticket{tk("a", Open, 1, "b"), tk("b", Open, 1, "a")}, nil, 0, t0)
	if len(a.Warnings) == 0 || !strings.Contains(strings.Join(a.Warnings, ";"), "cycle") {
		t.Errorf("warnings = %v", a.Warnings)
	}
}

func TestEpicProgressCountsDescendants(t *testing.T) {
	ep := &Ticket{ID: "ep", Status: Open, Type: "epic", Created: t0}
	sub := tk("sub", Open, 2)
	sub.Parent = "ep"
	leaf1, leaf2 := tk("l1", Closed, 2), tk("l2", InProgress, 2)
	leaf1.Parent, leaf2.Parent = "sub", "sub"
	e := Analyze([]*Ticket{ep, sub, leaf1, leaf2}, nil, 0, t0).Epics
	if len(e) != 2 || e[0].T.ID != "ep" || e[0].Total != 3 || e[0].Closed != 1 || e[0].Active != 1 || e[0].Pct() != 33 {
		t.Fatalf("epics = %+v", e)
	}
}

func TestStaleInProgressIsWarned(t *testing.T) {
	a := Analyze([]*Ticket{tk("a", InProgress, 1)}, map[string]time.Time{"a": t0}, time.Hour, t0.Add(3*time.Hour))
	if len(a.Warnings) != 1 || !strings.Contains(a.Warnings[0], "3h") {
		t.Errorf("warnings = %v", a.Warnings)
	}
}
