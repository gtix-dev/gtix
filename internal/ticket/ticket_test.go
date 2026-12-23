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
	// a is P2, but P1 work (b, e) waits on it: it ranks as P1, and before d because it
	// unblocks two tickets; c before f by priority
	if got := ids(a.Ready); got != "a,d,c,f" {
		t.Errorf("ready = %s", got)
	}
	if a.Next().ID != "a" || a.Effective["a"] != 1 || a.InheritedFrom["a"] == "" {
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
	if w := strings.Join(a.Warnings, "\n"); len(a.Warnings) != 3 || !strings.Contains(w, "missing") ||
		!strings.Contains(w, "b (P1) waits on a (P2)") {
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

// The epics list has epics only (a task's children show under it in the other panels), each
// counting all its descendants.
func TestEpicProgressCountsDescendants(t *testing.T) {
	ep := &Ticket{ID: "ep", Status: Open, Type: "epic", Created: t0}
	sub := tk("sub", Open, 2)
	sub.Parent = "ep"
	leaf1, leaf2 := tk("l1", Closed, 2), tk("l2", InProgress, 2)
	leaf1.Parent, leaf2.Parent = "sub", "sub"
	e := Analyze([]*Ticket{ep, sub, leaf1, leaf2}, nil, 0, t0).Epics
	if len(e) != 1 || e[0].T.ID != "ep" || e[0].Total != 3 || e[0].Closed != 1 || e[0].Active != 1 || e[0].Pct() != 33 {
		t.Fatalf("epics = %+v", e)
	}
}

func TestStaleInProgressIsWarned(t *testing.T) {
	a := Analyze([]*Ticket{tk("a", InProgress, 1)}, map[string]time.Time{"a": t0}, time.Hour, t0.Add(3*time.Hour))
	if len(a.Warnings) != 1 || !strings.Contains(a.Warnings[0], "3h") {
		t.Errorf("warnings = %v", a.Warnings)
	}
}

// The selection for a real backlog: put-off work last, priority inherited from what waits,
// work of an epic in progress before new work, the earlier milestone first.
func TestReadyRanksWantedWorkFirst(t *testing.T) {
	mk := func(id string, st Status, prio int, parent string, labels ...string) *Ticket {
		x := tk(id, st, prio)
		x.Parent, x.Labels = parent, labels
		return x
	}
	ts := []*Ticket{
		mk("optional-epic", Open, 2, "", "optional"),
		mk("deferred", Open, 2, "", "review-finding", "deferred"),
		mk("under-optional", Open, 1, "optional-epic"),
		mk("running", InProgress, 2, ""),
		mk("in-running", Open, 2, "running", "proj-m1"),
		mk("fresh", Open, 2, "", "proj-m1"),
		mk("m0", Open, 2, "", "proj-m0"),
		mk("later-blocker", Open, 4, "", "proj-later"),
		mk("p1", Open, 1, "", "proj-m1"),
	}
	ts[len(ts)-1].Deps = []string{"later-blocker"}
	a := Analyze(ts, nil, 0, t0)
	if got := ids(a.Ready); got != "in-running,m0,fresh,later-blocker,under-optional,deferred,optional-epic" {
		t.Errorf("ready = %s", got)
	}
	if a.Effective["later-blocker"] != 1 || a.InheritedFrom["later-blocker"] != "p1" {
		t.Errorf("the blocker of a P1 ranks as P1: %d from %q", a.Effective["later-blocker"], a.InheritedFrom["later-blocker"])
	}
	if !strings.Contains(strings.Join(a.Warnings, "\n"), "p1 waits on later-blocker, which is put off") {
		t.Errorf("warnings = %v", a.Warnings)
	}
}

// A longer chain that ends in optional work does not take the critical path from the
// wanted work.
func TestCriticalPathIgnoresPutOffChains(t *testing.T) {
	opt := func(id string, deps ...string) *Ticket {
		x := tk(id, Open, 3, deps...)
		x.Labels = []string{"optional"}
		return x
	}
	ts := []*Ticket{
		tk("w1", Open, 2), tk("w2", Open, 2, "w1"),
		tk("o1", Open, 3), tk("o2", Open, 3, "o1"), opt("o3", "o2"), opt("o4", "o3"),
	}
	a := Analyze(ts, nil, 0, t0)
	if got := ids(a.Critical); got != "w1,w2" {
		t.Errorf("critical = %s, want the wanted chain w1,w2", got)
	}
}

// A field this version does not know (one a newer gtix added) survives a rewrite: an older
// binary on one machine must not strip what a newer one wrote.
func TestUnknownFrontmatterKeysSurviveARewrite(t *testing.T) {
	in := "---\nid: x-1\ntitle: T\nstatus: open\ntype: task\npriority: 2\nestimate: 3\nlinks:\n    - a\n    - b\ncreated: 2026-01-01T00:00:00Z\nupdated: 2026-01-01T00:00:00Z\n---\nbody\n"
	tk, err := Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	tk.Title = "estimate" // a value that reads like the unknown key must not hide it
	out, err := tk.Render()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "estimate: 3") {
		t.Fatalf("a title equal to an unknown key dropped it:\n%s", out)
	}
	tk.Title = "changed"
	out, err = tk.Render()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"title: changed", "estimate: 3", "links:\n    - a\n    - b", "\nbody\n"} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	again, err := Parse(out)
	if err != nil || again.Title != "changed" || len(again.extra) != 4 {
		t.Fatalf("reparsed: %+v %v", again, err)
	}
	plain, _ := (&Ticket{ID: "x-2", Title: "T", Status: Open, Type: "task"}).Render()
	if strings.Contains(string(plain), "estimate") {
		t.Fatal("extra keys leaked into another ticket")
	}
}

// An unknown key that refers to a known one with a YAML alias keeps its value, and the
// ticket written back still parses.
func TestUnknownKeyWithAnAliasSurvives(t *testing.T) {
	in := "---\nid: x-1\ntitle: &t Title\nstatus: open\ntype: task\npriority: 2\nheadline: *t\ncreated: 2026-01-01T00:00:00Z\nupdated: 2026-01-01T00:00:00Z\n---\n"
	tk, err := Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	tk.Title = "changed"
	out, err := tk.Render()
	if err != nil {
		t.Fatal(err)
	}
	again, err := Parse(out)
	if err != nil {
		t.Fatalf("written back unparsable: %v\n%s", err, out)
	}
	if again.Title != "changed" || !strings.Contains(string(out), "headline: Title") {
		t.Fatalf("%s", out)
	}
}

func TestParseSpan(t *testing.T) {
	for in, want := range map[string]time.Duration{"90d": 90 * 24 * time.Hour, "2w": 14 * 24 * time.Hour, "12h": 12 * time.Hour, "1h30m": 90 * time.Minute, " 1d ": 24 * time.Hour} {
		if got, err := ParseSpan(in); err != nil || got != want {
			t.Errorf("%q: %v %v", in, got, err)
		}
	}
	for _, in := range []string{"", "0", "-1d", "0d", "d", "1.5d", "soon", "-2h", "99999999d", "106752d", "200000w", "9999999999999h"} {
		if _, err := ParseSpan(in); err == nil {
			t.Errorf("%q parsed", in)
		}
	}
}
